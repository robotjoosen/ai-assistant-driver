package controller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/agent"
	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/phases"
)

func (c *Controller) handleVoiceAssistantEvent(event esphome.VoiceAssistantEvent) {
	slog.Info("voice assistant event", "phase", event.Phase.String(), "error", event.Error)

	switch event.Phase {
	case esphome.VoiceAssistantPhaseListening:
		if c.phase != PhaseIdle {
			slog.Warn("unexpected VoiceAssistantPhaseListening event",
				"current_phase", c.phase.String())
			return
		}
		c.handleListeningStart()
	case esphome.VoiceAssistantPhaseIdle:
		// The agent answers asynchronously: an idle event (the client maps unrecognised
		// device events to it) must not discard the pending reply.
		if c.phase == PhaseThinking {
			slog.Debug("ignoring idle event while a reply is pending", "phase", c.phase.String())
			return
		}
		c.handleIdleOrError()
	case esphome.VoiceAssistantPhaseError:
		c.handleIdleOrError()
	case esphome.VoiceAssistantPhaseStopped:
		c.handleStopRequest()
	}
}

// handleStopRequest handles the device asking to stop the run. The device then waits for the
// run to end, so a listening session is closed and ended explicitly; without that the device
// stays stuck until it is rebooted. A reply in flight is still spoken, as for an idle event.
func (c *Controller) handleStopRequest() {
	switch c.phase {
	case PhaseListening:
		slog.Info("device asked to stop while listening, ending the voice session")

		if err := c.config.STT.Close(); err != nil {
			slog.Error("failed to close STT connection", "error", err)
		}

		c.reset()
		c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantEnd}
	case PhaseThinking:
		slog.Debug("ignoring stop request while a reply is pending")
	default:
		c.handleIdleOrError()
	}
}

func (c *Controller) handleAudioEvent(audio esphome.AudioEvent) {
	slog.Debug("received audio", "size", len(audio.Data), "end", audio.End)

	if c.phase != PhaseListening {
		return
	}

	if len(audio.Data) == 0 {
		return
	}

	transcriber := c.config.STT

	if err := transcriber.SendAudio(audio.Data); err != nil {
		slog.Error("failed to send audio to transcriber", "error", err)
		c.sendError(ErrorEvent{
			Phase:       PhaseListening,
			Message:     err.Error(),
			Recoverable: true,
		})
		return
	}

	if transcriber.SilenceDetected() && c.phase == PhaseListening {
		slog.Debug("VAD detected end of speech")
		c.commands <- esphome.Command{Type: esphome.CommandVADEnd}
		c.handleListeningEnd()
		return
	}

	if audio.End {
		slog.Debug("audio stream ended")
	}
}

func (c *Controller) handleListeningStart() {
	if c.phase != PhaseIdle {
		return
	}

	transcriber := c.config.STT
	transcriber.Reset()
	transcriber.ResetVAD()

	// A new listening phase means the previous reply's playback is over.
	c.stopPlaybackTimer()
	c.endChunks()
	if c.ttsCleanup != nil {
		c.ttsCleanup()
		c.ttsCleanup = nil
		c.announcing = false
		c.playbackSeen = false
	}

	c.phase = PhaseListening
	slog.Info("listening phase started")

	c.commands <- esphome.Command{Type: esphome.CommandSTTStart}
}

func (c *Controller) handleListeningEnd() {
	if c.phase != PhaseListening {
		return
	}

	c.speechEndedAt = time.Now()

	transcriber := c.config.STT

	if err := transcriber.SendAudioStop(); err != nil {
		slog.Error("failed to send audio-stop", "error", err)
	}

	// Audio is streamed while the user speaks, so this wait is the transcription time.
	sttStarted := time.Now()
	transcript, err := transcriber.Recv()
	c.sttMs = time.Since(sttStarted)
	if err != nil {
		slog.Error("error receiving transcript", "error", err)
		transcriber.Close()
		c.sendError(ErrorEvent{
			Phase:       PhaseListening,
			Message:     err.Error(),
			Recoverable: true,
		})
		c.reset()
		c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantEnd}
		return
	}

	if err := transcriber.Close(); err != nil {
		slog.Error("failed to close STT connection", "error", err)
	}

	if transcript != nil && transcript.Text != "" {
		slog.Info("transcription received", "text", transcript.Text, "final", transcript.IsFinal)
		c.transcript = transcript.Text
	} else {
		c.transcript = ""
	}

	c.commands <- esphome.Command{
		Type:    esphome.CommandSTTEnd,
		Payload: esphome.STTEndPayload{Text: c.transcript},
	}

	if c.transcript == "" {
		slog.Info("no transcript received, ending the voice session")
		c.reset()
		c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantEnd}
		return
	}

	c.handleThinkingStart()
}

func (c *Controller) handleThinkingStart() {
	if c.phase == PhaseThinking {
		slog.Info("thinking phase already started")

		return
	}

	now := time.Now()
	msg := agent.Message{
		ID:       agent.NewMessageID(),
		Origin:   agent.Origin{Channel: agent.ChannelVoice},
		Text:     c.transcript,
		At:       now,
		Deadline: now.Add(c.config.ReplyTimeout),
	}

	if err := c.config.Inbox.Put(msg); err != nil {
		slog.Error("failed to queue voice message", "error", err)
		c.abortThinking(fmt.Errorf("queueing voice message: %w", err))

		return
	}

	c.inboxPutAt = time.Now()
	c.phase = PhaseThinking
	c.pendingID = msg.ID
	c.thinkingTimer = time.NewTimer(c.config.ReplyTimeout)
	slog.Info("thinking phase started", "id", msg.ID, "transcript", c.transcript)
}

// handleReply speaks the agent's reply when it answers the pending message and
// drops it otherwise (late, stale or unsolicited).
func (c *Controller) handleReply(reply agent.Reply) {
	if c.phase != PhaseThinking || reply.InReplyTo != c.pendingID {
		slog.Info("dropping reply",
			"in_reply_to", reply.InReplyTo, "pending", c.pendingID, "phase", c.phase.String())

		return
	}

	c.replyReceivedAt = time.Now()
	c.stopThinkingTimer()

	if reply.Text == "" {
		slog.Error("no response from LLM")
		c.abortThinking(errors.New("no response from LLM"))

		return
	}

	c.llmResponse = reply.Text
	slog.Info("LLM response received", slog.Int("response_length", len(reply.Text)))

	c.handleReplyStart()
}

func (c *Controller) handleThinkingTimeout() {
	c.thinkingTimer = nil

	if c.phase != PhaseThinking {
		return
	}

	slog.Warn("timed out waiting for the agent's reply", "id", c.pendingID)
	c.abortThinking(errors.New("timed out waiting for reply"))
}

// abortThinking reports err, returns to idle and tells the device the run is over.
func (c *Controller) abortThinking(err error) {
	c.sendError(ErrorEvent{
		Phase:       PhaseThinking,
		Message:     err.Error(),
		Recoverable: true,
	})
	c.reset()
	c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantEnd}
}

// thinkingTimeout is the timer's channel, or nil (never ready) when no timer runs.
func (c *Controller) thinkingTimeout() <-chan time.Time {
	if c.thinkingTimer == nil {
		return nil
	}

	return c.thinkingTimer.C
}

func (c *Controller) stopThinkingTimer() {
	if c.thinkingTimer != nil {
		c.thinkingTimer.Stop()
		c.thinkingTimer = nil
	}
}

// playbackTimeout is the playback timer's channel, or nil (never ready) when no timer runs.
func (c *Controller) playbackTimeout() <-chan time.Time {
	if c.playbackTimer == nil {
		return nil
	}

	return c.playbackTimer.C
}

func (c *Controller) stopPlaybackTimer() {
	if c.playbackTimer != nil {
		c.playbackTimer.Stop()
		c.playbackTimer = nil
	}
}

// handlePlaybackTimeout ends the voice session when the media player never reported idle,
// so the device does not stay in its replying state and the temp WAV file is removed.
func (c *Controller) handlePlaybackTimeout() {
	c.playbackTimer = nil

	// No pending cleanup means playback already ended, so the session end was sent.
	if c.ttsCleanup == nil {
		return
	}

	slog.Warn("media player did not report idle, ending playback",
		"timeout", c.config.PlaybackTimeout, "announcement", c.announcing)

	c.ttsCleanup()
	c.ttsCleanup = nil
	c.playbackSeen = false
	c.endChunks()

	if c.announcing {
		c.announcing = false

		return
	}

	c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantEnd}
}

// reset returns to idle and forgets the conversation turn in flight.
func (c *Controller) reset() {
	c.stopThinkingTimer()
	c.stopPlaybackTimer()
	c.phase = PhaseIdle
	c.pendingID = ""
	c.transcript = ""
	c.llmResponse = ""
	c.speechEndedAt = time.Time{}
	c.sttMs = 0
	c.inboxPutAt = time.Time{}
	c.replyReceivedAt = time.Time{}
}

func (c *Controller) handleReplyStart() {
	if c.phase != PhaseThinking {
		return
	}

	c.stopThinkingTimer()
	c.pendingID = ""
	c.phase = PhaseReply
	slog.Info("reply phase started")

	replyPhase := phases.NewReplyPhase(c.config.TTSSynthesizer, c.config.WAVServer, c.commands, c.config.Conversational.StoragePath)

	// With chunking, only the first piece is synthesized before the device starts playing.
	spoken := c.llmResponse
	chunks := c.replyChunks()
	if chunks != nil {
		spoken = chunks[0]
	}

	cleanup, err := replyPhase.RunSpoken(context.Background(), c.llmResponse, spoken)
	if err != nil {
		slog.Error("reply phase failed", "error", err)
		c.sendError(ErrorEvent{
			Phase:       PhaseReply,
			Message:     err.Error(),
			Recoverable: false,
		})
		c.reset()
		slog.Info("reply phase completed")
		return
	}

	c.logVoiceTiming(time.Now())
	c.reset()
	c.ttsCleanup = cleanup
	c.playbackSeen = false
	c.playbackTimer = time.NewTimer(c.config.PlaybackTimeout)

	if chunks != nil {
		c.startChunks(chunks[1:])
	}

	slog.Info("reply phase completed")
}

// logVoiceTiming logs where the time of one voice exchange went. The total excludes the
// end-of-speech silence window (VAD_MIN_SILENCE_MS) that precedes speechEndedAt, and the
// device's own fetch and playback start that follow ttsEndSentAt.
func (c *Controller) logVoiceTiming(ttsEndSentAt time.Time) {
	slog.Info("voice timing",
		slog.Int64("stt_ms", c.sttMs.Milliseconds()),
		slog.Int64("agent_ms", c.replyReceivedAt.Sub(c.inboxPutAt).Milliseconds()),
		slog.Int64("tts_ms", ttsEndSentAt.Sub(c.replyReceivedAt).Milliseconds()),
		slog.Int64("total_ms", ttsEndSentAt.Sub(c.speechEndedAt).Milliseconds()),
	)
}

func (c *Controller) handleIdleOrError() {
	if c.phase == PhaseIdle {
		return
	}

	slog.Info("transitioning to idle", "previous_phase", c.phase.String())

	c.reset()
}

func (c *Controller) sendError(err ErrorEvent) {
	select {
	case c.errors <- err:
	default:
		slog.Warn("error channel full, dropping error")
	}
}
