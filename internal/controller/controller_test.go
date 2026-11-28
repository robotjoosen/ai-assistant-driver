package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/agent"
	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/tts"
)

var testAudio = tts.Audio{PCM: make([]byte, 64), SampleRate: 22050, BitDepth: 16, Channels: 1}

// listeningController returns a controller in the listening phase whose transcriber
// hears text and detects silence on the first audio chunk.
func listeningController(t *testing.T, text string, inbox *fakeInbox) (*Controller, chan esphome.Command) {
	t.Helper()

	commands := make(chan esphome.Command, 16)
	c := New(Config{
		STT:            &fakeTranscriber{text: text, silence: true},
		TTSSynthesizer: fakeSynthesizer{audio: testAudio},
		WAVServer:      &fakeWAVServer{url: "http://x/a.wav"},
		Inbox:          inbox,
		Conversational: ConversationalConfig{StoragePath: t.TempDir()},
	}, nil, nil, nil, commands, nil)
	c.phase = PhaseListening

	return c, commands
}

func drainCommands(commands chan esphome.Command) []esphome.Command {
	close(commands)

	var drained []esphome.Command
	for cmd := range commands {
		drained = append(drained, cmd)
	}

	return drained
}

func hasCommand(commands []esphome.Command, want esphome.CommandType) bool {
	for _, cmd := range commands {
		if cmd.Type == want {
			return true
		}
	}

	return false
}

func TestController_ReplyServesWAVAndSendsTTSEnd(t *testing.T) {
	commands := make(chan esphome.Command, 8)
	c := New(Config{
		TTSSynthesizer: fakeSynthesizer{audio: testAudio},
		WAVServer:      &fakeWAVServer{url: "http://x/a.wav"},
		Conversational: ConversationalConfig{StoragePath: t.TempDir()},
	}, nil, nil, nil, commands, nil)
	c.phase = PhaseThinking
	c.llmResponse = "hello"

	c.handleReplyStart()

	var audioURL string
	for _, cmd := range drainCommands(commands) {
		if cmd.Type != esphome.CommandTTSEnd {
			continue
		}
		payload, ok := cmd.Payload.(esphome.TTSEndPayload)
		if !ok {
			t.Fatalf("TTSEnd payload type = %T, want TTSEndPayload", cmd.Payload)
		}
		audioURL = payload.AudioURL
	}

	if audioURL != "http://x/a.wav" {
		t.Errorf("TTSEnd AudioURL = %q, want %q", audioURL, "http://x/a.wav")
	}
	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
}

func TestController_TranscriptGoesToInbox(t *testing.T) {
	inbox := &fakeInbox{}
	c, _ := listeningController(t, "turn on the light", inbox)

	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	if len(inbox.messages) != 1 {
		t.Fatalf("inbox has %d messages, want 1", len(inbox.messages))
	}
	msg := inbox.messages[0]
	if msg.Origin.Channel != agent.ChannelVoice {
		t.Errorf("channel = %q, want %q", msg.Origin.Channel, agent.ChannelVoice)
	}
	if msg.Text != "turn on the light" {
		t.Errorf("text = %q, want %q", msg.Text, "turn on the light")
	}
	if msg.ID == "" {
		t.Error("message ID is empty")
	}
	if msg.Deadline.IsZero() {
		t.Error("deadline is zero")
	}
	if c.phase != PhaseThinking {
		t.Errorf("phase = %v, want %v", c.phase, PhaseThinking)
	}
}

func TestController_EmptyTranscriptDoesNotUseInbox(t *testing.T) {
	inbox := &fakeInbox{}
	c, commands := listeningController(t, "", inbox)

	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	if len(inbox.messages) != 0 {
		t.Errorf("inbox has %d messages, want 0", len(inbox.messages))
	}
	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
	// The device waits for the run to end after STT-end; without it, it stays stuck.
	if !hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("no CommandVoiceAssistantEnd emitted for an empty transcript")
	}
}

func TestController_TranscriptionErrorEndsVoiceSession(t *testing.T) {
	commands := make(chan esphome.Command, 16)
	c := New(Config{
		STT:            &fakeTranscriber{silence: true, recvErr: errors.New("stt down")},
		TTSSynthesizer: fakeSynthesizer{audio: testAudio},
		WAVServer:      &fakeWAVServer{url: "http://x/a.wav"},
		Inbox:          &fakeInbox{},
		Conversational: ConversationalConfig{StoragePath: t.TempDir()},
	}, nil, nil, nil, commands, nil)
	c.phase = PhaseListening

	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
	if !hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("no CommandVoiceAssistantEnd emitted after a transcription error")
	}
}

func TestController_InboxFullReturnsToIdle(t *testing.T) {
	inbox := &fakeInbox{err: agent.ErrInboxFull}
	c, commands := listeningController(t, "hello", inbox)

	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
	if !hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("no CommandVoiceAssistantEnd emitted")
	}
	select {
	case event := <-c.Errors():
		if event.Message == "" {
			t.Error("error event has no message")
		}
	default:
		t.Error("no error event sent")
	}
}

func TestController_DeliveredReplyIsSpoken(t *testing.T) {
	inbox := &fakeInbox{}
	c, commands := listeningController(t, "hello", inbox)
	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	c.handleReply(agent.Reply{InReplyTo: inbox.messages[0].ID, Text: "hi there"})

	var audioURL string
	for _, cmd := range drainCommands(commands) {
		if payload, ok := cmd.Payload.(esphome.TTSEndPayload); ok && cmd.Type == esphome.CommandTTSEnd {
			audioURL = payload.AudioURL
		}
	}
	if audioURL != "http://x/a.wav" {
		t.Errorf("TTSEnd AudioURL = %q, want %q", audioURL, "http://x/a.wav")
	}
	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
	if c.thinkingTimer != nil {
		t.Error("thinking timer still set after reply")
	}
}

func TestController_DropsReplyForOtherMessage(t *testing.T) {
	inbox := &fakeInbox{}
	c, commands := listeningController(t, "hello", inbox)
	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})
	for len(commands) > 0 {
		<-commands
	}

	c.handleReply(agent.Reply{InReplyTo: "some-other-message", Text: "stale"})

	if got := drainCommands(commands); len(got) != 0 {
		t.Errorf("got %d commands, want none", len(got))
	}
	if c.phase != PhaseThinking {
		t.Errorf("phase = %v, want %v", c.phase, PhaseThinking)
	}
}

func TestController_EmptyReplyReturnsToIdle(t *testing.T) {
	inbox := &fakeInbox{}
	c, commands := listeningController(t, "hello", inbox)
	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	c.handleReply(agent.Reply{InReplyTo: inbox.messages[0].ID})

	got := drainCommands(commands)
	if hasCommand(got, esphome.CommandTTSStart) {
		t.Error("empty reply was spoken")
	}
	if !hasCommand(got, esphome.CommandVoiceAssistantEnd) {
		t.Error("no CommandVoiceAssistantEnd emitted")
	}
	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
}

func TestController_ReplyTimeoutReturnsToIdle(t *testing.T) {
	inbox := &fakeInbox{}
	c, commands := listeningController(t, "hello", inbox)
	c.config.ReplyTimeout = 10 * time.Millisecond
	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()

	testTimeout := time.After(5 * time.Second)
waitForEnd:
	for {
		select {
		case cmd := <-commands:
			if cmd.Type == esphome.CommandVoiceAssistantEnd {
				break waitForEnd
			}
		case <-testTimeout:
			t.Fatal("timed out waiting for CommandVoiceAssistantEnd")
		}
	}

	// The reply buffer holds one reply, so the second Deliver only returns once
	// Run has taken the first: after Run stops, the late reply was handled.
	late := agent.Reply{InReplyTo: inbox.messages[0].ID, Text: "too late"}
	for range 2 {
		if err := c.Deliver(ctx, late); err != nil {
			t.Fatalf("Deliver: %v", err)
		}
	}
	cancel()
	<-done

	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
	if hasCommand(drainCommands(commands), esphome.CommandTTSStart) {
		t.Error("late reply was spoken")
	}
}

// spokenReplyController returns a controller that has just spoken a reply, so the
// device is playing it and the playback timer runs.
func spokenReplyController(t *testing.T, playbackTimeout time.Duration) (*Controller, chan esphome.Command, *fakeWAVServer) {
	t.Helper()

	inbox := &fakeInbox{}
	c, commands := listeningController(t, "hello", inbox)
	c.config.PlaybackTimeout = playbackTimeout
	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})
	c.handleReply(agent.Reply{InReplyTo: inbox.messages[0].ID, Text: "hi there"})

	wavServer, ok := c.config.WAVServer.(*fakeWAVServer)
	if !ok {
		t.Fatal("WAVServer is not a fakeWAVServer")
	}

	return c, commands, wavServer
}

// runController runs c until the returned stop func is called, which waits for Run to return.
func runController(c *Controller) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()

	return func() {
		cancel()
		<-done
	}
}

// waitForEnd reads commands until a CommandVoiceAssistantEnd arrives or the test deadline passes.
func waitForEnd(t *testing.T, commands <-chan esphome.Command) {
	t.Helper()

	deadline := time.After(5 * time.Second)
	for {
		select {
		case cmd := <-commands:
			if cmd.Type == esphome.CommandVoiceAssistantEnd {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for CommandVoiceAssistantEnd")
		}
	}
}

// requireNoEnd fails if a CommandVoiceAssistantEnd shows up on commands within quiet.
func requireNoEnd(t *testing.T, commands <-chan esphome.Command, quiet time.Duration) {
	t.Helper()

	window := time.After(quiet)
	for {
		select {
		case cmd := <-commands:
			if cmd.Type == esphome.CommandVoiceAssistantEnd {
				t.Fatal("unexpected CommandVoiceAssistantEnd")
			}
		case <-window:
			return
		}
	}
}

func TestController_PlaybackTimeoutEndsVoiceSession(t *testing.T) {
	const timeout = 10 * time.Millisecond
	c, commands, wavServer := spokenReplyController(t, timeout)
	stop := runController(c)

	waitForEnd(t, commands)
	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times, want 1", got)
	}

	requireNoEnd(t, commands, 10*timeout)
	stop()

	if c.ttsCleanup != nil {
		t.Error("ttsCleanup still set after the timeout")
	}
	if c.playbackTimer != nil {
		t.Error("playback timer still set after it fired")
	}
	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times in total, want 1", got)
	}
}

func TestController_MediaPlayerIdleStopsPlaybackTimer(t *testing.T) {
	const timeout = 10 * time.Millisecond
	c, commands, wavServer := spokenReplyController(t, timeout)
	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_PLAYING"})
	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE"})
	stop := runController(c)
	waitForEnd(t, commands)

	requireNoEnd(t, commands, 10*timeout)
	stop()

	if c.playbackTimer != nil {
		t.Error("playback timer still set after the media player went idle")
	}
	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times, want 1", got)
	}
}

func TestController_NewListeningClearsPlaybackTimer(t *testing.T) {
	const timeout = 10 * time.Millisecond
	c, commands, _ := spokenReplyController(t, timeout)

	c.handleVoiceAssistantEvent(esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseListening})
	if c.phase != PhaseListening {
		t.Fatalf("phase = %v, want %v", c.phase, PhaseListening)
	}
	stop := runController(c)

	requireNoEnd(t, commands, 10*timeout)
	stop()

	if c.phase != PhaseListening {
		t.Errorf("phase = %v, want %v: the stale timer ended the new exchange", c.phase, PhaseListening)
	}
	if c.playbackTimer != nil {
		t.Error("playback timer still set after a new listening phase started")
	}
}

func TestController_NewListeningCleansUpPendingPlayback(t *testing.T) {
	c, commands, wavServer := spokenReplyController(t, time.Minute)

	c.handleVoiceAssistantEvent(esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseListening})

	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times when listening started, want 1", got)
	}
	if c.ttsCleanup != nil {
		t.Error("ttsCleanup still set after a new listening phase started")
	}

	c.handleMediaPlayerEvent(esphome.MediaPlayerEvent{State: "MEDIA_PLAYER_STATE_IDLE"})

	if hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("a late media player idle ended the new exchange")
	}
	if got := wavServer.cleanups.Load(); got != 1 {
		t.Errorf("cleanup ran %d times in total, want 1", got)
	}
}

func TestController_PlaybackTimeoutWithoutPendingCleanupSendsNothing(t *testing.T) {
	commands := make(chan esphome.Command, 4)
	c := New(Config{}, nil, nil, nil, commands, nil)

	c.handlePlaybackTimeout()

	if hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("playback timeout sent CommandVoiceAssistantEnd with no pending playback")
	}
}

func TestController_DeliverHonoursContext(t *testing.T) {
	c := New(Config{}, nil, nil, nil, make(chan esphome.Command, 1), nil)
	if err := c.Deliver(context.Background(), agent.Reply{}); err != nil {
		t.Fatalf("first Deliver fills the buffer, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Deliver(ctx, agent.Reply{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Deliver on a full buffer with a done context = %v, want context.Canceled", err)
	}
}

func TestController_IdleEventWhileThinkingKeepsPendingReply(t *testing.T) {
	inbox := &fakeInbox{}
	c, commands := listeningController(t, "hello", inbox)
	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	c.handleVoiceAssistantEvent(esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseIdle})

	if c.phase != PhaseThinking {
		t.Fatalf("phase after idle event = %v, want %v", c.phase, PhaseThinking)
	}

	c.handleReply(agent.Reply{InReplyTo: inbox.messages[0].ID, Text: "hi there"})

	var audioURL string
	for _, cmd := range drainCommands(commands) {
		if payload, ok := cmd.Payload.(esphome.TTSEndPayload); ok && cmd.Type == esphome.CommandTTSEnd {
			audioURL = payload.AudioURL
		}
	}
	if audioURL != "http://x/a.wav" {
		t.Errorf("TTSEnd AudioURL = %q, want %q", audioURL, "http://x/a.wav")
	}
	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
}

func TestController_ErrorEventWhileThinkingReturnsToIdle(t *testing.T) {
	inbox := &fakeInbox{}
	c, commands := listeningController(t, "hello", inbox)
	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})
	for len(commands) > 0 {
		<-commands
	}

	c.handleVoiceAssistantEvent(esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseError, Error: "boom"})

	if c.phase != PhaseIdle {
		t.Fatalf("phase after error event = %v, want %v", c.phase, PhaseIdle)
	}
	if c.pendingID != "" {
		t.Errorf("pendingID = %q, want empty", c.pendingID)
	}
	if c.thinkingTimer != nil {
		t.Error("thinking timer still set after error event")
	}

	c.handleReply(agent.Reply{InReplyTo: inbox.messages[0].ID, Text: "too late"})

	if got := drainCommands(commands); len(got) != 0 {
		t.Errorf("got %d commands after late reply, want none", len(got))
	}
	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}
}

// syncBuffer lets a test read captured log output while other goroutines may still write.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// captureLogs routes the default slog logger into a buffer until the test ends.
func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()

	buf := &syncBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return buf
}

// logLines returns the captured log records whose message is msg.
func logLines(t *testing.T, buf *syncBuffer, msg string) []map[string]any {
	t.Helper()

	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if raw == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			t.Fatalf("log line %q is not JSON: %v", raw, err)
		}
		if record["msg"] == msg {
			lines = append(lines, record)
		}
	}

	return lines
}

// requireNonNegativeInt fails unless record[key] is a whole number >= 0.
func requireNonNegativeInt(t *testing.T, record map[string]any, key string) {
	t.Helper()

	value, ok := record[key].(float64)
	if !ok || value < 0 || value != math.Trunc(value) {
		t.Fatalf("%s = %v in %v, want an integer >= 0", key, record[key], record)
	}
}

func TestController_LogsVoiceTimingAfterSpokenReply(t *testing.T) {
	buf := captureLogs(t)
	inbox := &fakeInbox{}
	c, _ := listeningController(t, "private question", inbox)
	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	c.handleReply(agent.Reply{InReplyTo: inbox.messages[0].ID, Text: "private answer"})

	lines := logLines(t, buf, "voice timing")
	if len(lines) != 1 {
		t.Fatalf("got %d voice timing lines, want 1", len(lines))
	}
	for _, key := range []string{"stt_ms", "agent_ms", "tts_ms", "total_ms"} {
		requireNonNegativeInt(t, lines[0], key)
	}
	if strings.Contains(fmt.Sprint(lines[0]), "private") {
		t.Errorf("voice timing line contains conversation text: %v", lines[0])
	}
	if !c.speechEndedAt.IsZero() || c.sttMs != 0 || !c.inboxPutAt.IsZero() || !c.replyReceivedAt.IsZero() {
		t.Error("timing fields not cleared by reset")
	}
}

func TestController_NoVoiceTimingWithoutSpokenReply(t *testing.T) {
	tests := []struct {
		name string
		act  func(c *Controller)
	}{
		{"stale_reply", func(c *Controller) {
			c.handleReply(agent.Reply{InReplyTo: "some-other-message", Text: "stale"})
		}},
		{"reply_timeout", func(c *Controller) { c.handleThinkingTimeout() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			buf := captureLogs(t)
			inbox := &fakeInbox{}
			c, _ := listeningController(t, "hello", inbox)
			c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

			tt.act(c)

			if lines := logLines(t, buf, "voice timing"); len(lines) != 0 {
				t.Errorf("got %d voice timing lines, want none", len(lines))
			}
		})
	}
}

// The device asks to stop (IO0 pressed while it listens) and then waits for the run to end,
// so the controller must end the session and close the speech-to-text connection.
func TestController_StopRequestWhileListeningEndsSession(t *testing.T) {
	inbox := &fakeInbox{}
	c, commands := listeningController(t, "hello", inbox)

	transcriber, ok := c.config.STT.(*fakeTranscriber)
	if !ok {
		t.Fatal("STT is not a fakeTranscriber")
	}

	c.handleVoiceAssistantEvent(esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseStopped})

	if c.phase != PhaseIdle {
		t.Errorf("phase = %v, want %v", c.phase, PhaseIdle)
	}

	if !hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("the device asked to stop but was not told the run ended")
	}

	if transcriber.closed != 1 {
		t.Errorf("transcriber closed %d times, want 1", transcriber.closed)
	}

	if len(inbox.messages) != 0 {
		t.Error("a stopped listen must not reach the agent")
	}
}

func TestController_StopRequestWhileThinkingKeepsPendingReply(t *testing.T) {
	inbox := &fakeInbox{}
	c, commands := listeningController(t, "hello", inbox)
	c.handleAudioEvent(esphome.AudioEvent{Data: []byte{1, 2}})

	c.handleVoiceAssistantEvent(esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseStopped})

	if c.phase != PhaseThinking {
		t.Fatalf("phase after stop request = %v, want %v", c.phase, PhaseThinking)
	}

	if hasCommand(drainCommands(commands), esphome.CommandVoiceAssistantEnd) {
		t.Error("the run must not end while a reply is pending")
	}
}

func TestController_StopRequestWhileIdleSendsNothing(t *testing.T) {
	c, commands := listeningController(t, "hello", &fakeInbox{})
	c.phase = PhaseIdle

	c.handleVoiceAssistantEvent(esphome.VoiceAssistantEvent{Phase: esphome.VoiceAssistantPhaseStopped})

	if got := drainCommands(commands); len(got) != 0 {
		t.Errorf("unexpected commands: %+v", got)
	}
}
