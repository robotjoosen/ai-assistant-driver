package controller

import (
	"context"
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
	case esphome.VoiceAssistantPhaseStopped:
		c.handleStopRequest()
	}
}

// handleStopRequest handles a stop pressed on the device. The device waits for RUN_END after
// its stop request, so a listening session is closed and ended explicitly.
func (c *Controller) handleStopRequest() {
	switch c.phase {
	case PhaseListening:
		slog.Info("device asked to stop while listening, ending the voice session")
		c.abortListening()
	case PhaseThinking:
		slog.Debug("ignoring stop request while a reply is pending")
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
		slog.Error("failed to send audio to transcriber, ending the voice session", "error", err)
		c.abortListening()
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

	c.stopPlaybackTimer()
	c.endChunks()
	if c.ttsCleanup != nil {
		c.ttsCleanup()
		c.ttsCleanup = nil
		c.announcing = false
		c.playbackSeen = false
	}

	c.phase = PhaseListening
	// Without this bound a device that drops off mid-utterance would leave the phase stuck,
	// and every later wake word would be ignored.
	c.stopPhaseTimer()
	c.phaseTimer = time.NewTimer(c.config.ReplyTimeout)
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

	sttStarted := time.Now()
	transcript, err := transcriber.Recv()
	c.sttMs = time.Since(sttStarted)
	if err != nil {
		slog.Error("error receiving transcript", "error", err)
		c.abortListening()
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
		c.endSession()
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
		c.endSession()

		return
	}

	c.inboxPutAt = time.Now()
	c.phase = PhaseThinking
	c.pendingID = msg.ID
	c.stopPhaseTimer()
	c.phaseTimer = time.NewTimer(c.config.ReplyTimeout)
	slog.Info("thinking phase started", "id", msg.ID, "transcript", c.transcript)
}

func (c *Controller) handleReply(reply agent.Reply) {
	if c.phase != PhaseThinking || reply.InReplyTo != c.pendingID {
		slog.Info("dropping reply",
			"in_reply_to", reply.InReplyTo, "pending", c.pendingID, "phase", c.phase.String())

		return
	}

	c.replyReceivedAt = time.Now()
	c.stopPhaseTimer()

	if reply.Text == "" {
		slog.Error("no response from LLM")
		c.endSession()

		return
	}

	c.llmResponse = reply.Text
	slog.Info("LLM response received", slog.Int("response_length", len(reply.Text)))

	c.handleReplyStart()
}

func (c *Controller) handlePhaseTimeout() {
	c.phaseTimer = nil

	switch c.phase {
	case PhaseListening:
		slog.Warn("listening did not end in time, ending the voice session", "timeout", c.config.ReplyTimeout)
		c.abortListening()
	case PhaseThinking:
		slog.Warn("timed out waiting for the agent's reply", "id", c.pendingID)
		c.endSession()
	}
}

func (c *Controller) phaseTimeout() <-chan time.Time {
	if c.phaseTimer == nil {
		return nil
	}

	return c.phaseTimer.C
}

func (c *Controller) stopPhaseTimer() {
	if c.phaseTimer != nil {
		c.phaseTimer.Stop()
		c.phaseTimer = nil
	}
}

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

	c.playbackEndsAt = time.Time{}
}

// armPlaybackTimer starts the fallback that ends playback when the media player never reports
// idle. Audio is queued behind what is already playing, so the timer allows for all of it and a
// long chunked reply is not cut off mid-speech.
func (c *Controller) armPlaybackTimer(audio time.Duration) {
	start := time.Now()
	if c.playbackEndsAt.After(start) {
		start = c.playbackEndsAt
	}
	c.playbackEndsAt = start.Add(audio)

	if c.playbackTimer != nil {
		c.playbackTimer.Stop()
	}
	c.playbackTimer = time.NewTimer(time.Until(c.playbackEndsAt) + c.config.PlaybackTimeout)
}

func (c *Controller) handlePlaybackTimeout() {
	c.playbackTimer = nil

	if c.ttsCleanup == nil {
		return
	}

	slog.Warn("media player did not report idle, ending playback",
		"timeout", c.config.PlaybackTimeout, "announcement", c.announcing)
	c.finishPlayback()
}

func (c *Controller) reset() {
	c.stopPhaseTimer()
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

// abortListening closes the speech-to-text stream and ends the session.
func (c *Controller) abortListening() {
	if err := c.config.STT.Close(); err != nil {
		slog.Error("failed to close STT connection", "error", err)
	}

	c.endSession()
}

// endSession returns to idle and tells the device the run is over.
func (c *Controller) endSession() {
	c.reset()
	c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantEnd}
}

func (c *Controller) handleReplyStart() {
	if c.phase != PhaseThinking {
		return
	}

	c.stopPhaseTimer()
	c.pendingID = ""
	slog.Info("reply phase started")

	spoken := c.llmResponse
	chunks := c.speechChunks(c.llmResponse)
	if chunks != nil {
		spoken = chunks[0]
	}

	cleanup, duration, err := phases.SpeakReply(context.Background(), c.config.TTSSynthesizer,
		c.config.WAVServer, c.commands, c.config.StoragePath, c.llmResponse, spoken)
	if err != nil {
		slog.Error("reply phase failed", "error", err)
		c.endSession()
		return
	}

	c.logVoiceTiming(time.Now())
	c.reset()
	c.ttsCleanup = cleanup
	c.playbackSeen = false
	c.armPlaybackTimer(duration)

	if chunks != nil {
		c.startChunks(chunks[1:])
	}

	slog.Info("reply phase completed")
}

func (c *Controller) logVoiceTiming(ttsEndSentAt time.Time) {
	slog.Info("voice timing",
		slog.Int64("stt_ms", c.sttMs.Milliseconds()),
		slog.Int64("agent_ms", c.replyReceivedAt.Sub(c.inboxPutAt).Milliseconds()),
		slog.Int64("tts_ms", ttsEndSentAt.Sub(c.replyReceivedAt).Milliseconds()),
		slog.Int64("total_ms", ttsEndSentAt.Sub(c.speechEndedAt).Milliseconds()),
	)
}
