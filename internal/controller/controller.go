package controller

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/agent"
	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/phases"
	"github.com/robotjoosen/ai-assistant-driver/internal/stt"
	"github.com/robotjoosen/ai-assistant-driver/internal/tts"
)

type Phase int

const (
	PhaseIdle Phase = iota
	PhaseListening
	PhaseThinking
	PhaseReply
)

func (p Phase) String() string {
	switch p {
	case PhaseIdle:
		return "idle"
	case PhaseListening:
		return "listening"
	case PhaseThinking:
		return "thinking"
	case PhaseReply:
		return "reply"
	default:
		return "unknown"
	}
}

type ErrorEvent struct {
	Phase       Phase
	Message     string
	Recoverable bool
}

var (
	ErrNotIdle          = fmt.Errorf("controller not in idle state")
	ErrInvalidPhase     = fmt.Errorf("invalid phase for operation")
	ErrControllerNotSet = fmt.Errorf("controller not configured")
)

type RGB struct {
	R int
	G int
	B int
}

// DefaultReplyTimeout is how long the controller waits for the agent's reply
// when Config.ReplyTimeout is not set.
const DefaultReplyTimeout = 3 * time.Minute

// DefaultPlaybackTimeout is how long the controller waits for the media player to report
// idle after the reply is handed over, when Config.PlaybackTimeout is not set.
const DefaultPlaybackTimeout = 30 * time.Second

// Config wires a Controller. ReplyTimeout <= 0 means DefaultReplyTimeout and
// PlaybackTimeout <= 0 means DefaultPlaybackTimeout.
type Config struct {
	STT             stt.Transcriber
	TTSSynthesizer  tts.Synthesizer
	WAVServer       phases.WAVServer
	Inbox           agent.Inbox
	ReplyTimeout    time.Duration
	PlaybackTimeout time.Duration
	// AnnounceQueueTimeout <= 0 means DefaultAnnounceQueueTimeout.
	AnnounceQueueTimeout time.Duration
	// ChunkedTTS speaks a voice reply sentence by sentence (experimental).
	ChunkedTTS     bool
	Conversational ConversationalConfig
}

type ConversationalConfig struct {
	StoragePath string
}

type Controller struct {
	config      Config
	phase       Phase
	transcript  string
	llmResponse string
	ttsCleanup  func()
	// announcing is true while ttsCleanup belongs to an announcement, not to a voice reply.
	announcing bool
	// playbackSeen is true once the media player reported a non-idle state for the pending
	// playback; an idle report before that is a leading one (volume or mute) and is ignored.
	playbackSeen bool

	// pendingID is the id of the voice message awaiting its reply, set while thinking.
	pendingID     string
	thinkingTimer *time.Timer
	// playbackTimer ends the voice session if the media player never reports idle.
	playbackTimer *time.Timer

	// Chunked reply state (see chunks.go). chunkCancel is non-nil while the rest of a
	// chunked reply is being synthesized or still has to be played; chunkToken tells a
	// stale result from a current one; chunksDone is set once the last piece was queued;
	// playerIdle is whether the media player last reported idle.
	chunkCancel  context.CancelFunc
	chunkResults chan chunkResult
	chunkToken   uint64
	chunksDone   bool
	playerIdle   bool
	// replies carries Deliver's replies to Run, keeping all state on one goroutine.
	replies chan agent.Reply
	// announceRequests carries Speak's texts to Run; pendingAnnouncements and announceTimer
	// (for the oldest one) are owned by Run.
	announceRequests     chan string
	pendingAnnouncements []announcement
	announceTimer        *time.Timer

	voiceAssistantEvents <-chan esphome.VoiceAssistantEvent
	audioEvents          <-chan esphome.AudioEvent
	mediaPlayerEvents    <-chan esphome.MediaPlayerEvent
	commands             chan<- esphome.Command
	errors               chan ErrorEvent

	getMediaPlayerKey func() uint32

	// Timestamps of the turn in flight, logged as "voice timing" once the reply is spoken.
	speechEndedAt   time.Time
	sttMs           time.Duration
	inboxPutAt      time.Time
	replyReceivedAt time.Time
}

func New(
	cfg Config,
	voiceAssistantEvents <-chan esphome.VoiceAssistantEvent,
	audioEvents <-chan esphome.AudioEvent,
	mediaPlayerEvents <-chan esphome.MediaPlayerEvent,
	commands chan<- esphome.Command,
	getMediaPlayerKey func() uint32,
) *Controller {
	if cfg.ReplyTimeout <= 0 {
		cfg.ReplyTimeout = DefaultReplyTimeout
	}
	if cfg.PlaybackTimeout <= 0 {
		cfg.PlaybackTimeout = DefaultPlaybackTimeout
	}

	if cfg.AnnounceQueueTimeout <= 0 {
		cfg.AnnounceQueueTimeout = DefaultAnnounceQueueTimeout
	}

	return &Controller{
		config:               cfg,
		replies:              make(chan agent.Reply, 1),
		chunkResults:         make(chan chunkResult, 8),
		announceRequests:     make(chan string, announceRequestBuffer),
		phase:                PhaseIdle,
		voiceAssistantEvents: voiceAssistantEvents,
		getMediaPlayerKey:    getMediaPlayerKey,
		audioEvents:          audioEvents,
		mediaPlayerEvents:    mediaPlayerEvents,
		commands:             commands,
		errors:               make(chan ErrorEvent, 10),
	}
}

var _ agent.Sink = (*Controller)(nil)

// Deliver hands the agent's reply to Run, which speaks it. It never touches
// controller state, so it is safe to call from the agent goroutine.
func (c *Controller) Deliver(ctx context.Context, reply agent.Reply) error {
	select {
	case c.replies <- reply:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("delivering reply to the controller: %w", ctx.Err())
	}
}

func (c *Controller) Errors() <-chan ErrorEvent {
	return c.errors
}

func (c *Controller) Run(ctx context.Context) {
	slog.Info("phase controller started")

	for {
		select {
		case <-ctx.Done():
			c.endChunks()
			c.stopPlaybackTimer()
			if c.announceTimer != nil {
				c.announceTimer.Stop()
			}
			if c.ttsCleanup != nil {
				c.ttsCleanup()
			}
			slog.Info("phase controller stopped")
			return
		case event := <-c.voiceAssistantEvents:
			c.handleVoiceAssistantEvent(event)
		case audio := <-c.audioEvents:
			c.handleAudioEvent(audio)
		case mediaPlayer := <-c.mediaPlayerEvents:
			c.handleMediaPlayerEvent(mediaPlayer)
		case reply := <-c.replies:
			c.handleReply(reply)
		case res := <-c.chunkResults:
			c.handleChunk(res)
		case <-c.thinkingTimeout():
			c.handleThinkingTimeout()
		case <-c.playbackTimeout():
			c.handlePlaybackTimeout()
		case text := <-c.announceRequests:
			c.enqueueAnnouncement(text)
		case <-c.announceExpiry():
			c.handleAnnounceExpiry()
		}

		c.drainAnnouncements()
	}
}

func (c *Controller) handleMediaPlayerEvent(event esphome.MediaPlayerEvent) {
	if c.ttsCleanup == nil {
		return
	}

	if event.State != "MEDIA_PLAYER_STATE_IDLE" {
		c.playbackSeen = true
		c.playerIdle = false

		return
	}

	c.playerIdle = true

	if !c.playbackSeen {
		slog.Debug("ignoring media player idle before playback started")

		return
	}

	// The device ran dry before the rest of a chunked reply was ready: wait for it.
	if c.chunking() && !c.chunksDone {
		slog.Info("media player idle while more of the reply is coming")
		c.playbackSeen = false

		return
	}

	c.finishPlayback()
}

// finishPlayback ends the playback of the reply or announcement in flight: it removes the
// served files and, for a voice reply, tells the device the session is over.
func (c *Controller) finishPlayback() {
	slog.Info("media player idle, cleaning up TTS file")
	c.stopPlaybackTimer()
	c.ttsCleanup()
	c.ttsCleanup = nil
	c.playbackSeen = false
	c.endChunks()

	// An announcement never started a voice session, so there is none to end.
	if c.announcing {
		c.announcing = false

		return
	}

	slog.Info("sending voice assistant end event")
	c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantEnd}
}

func (c *Controller) CurrentPhase() Phase {
	return c.phase
}

func (c *Controller) CurrentTranscript() string {
	return c.transcript
}

func (c *Controller) CurrentLLMResponse() string {
	return c.llmResponse
}

func (c *Controller) TriggerListening() error {
	if c.phase != PhaseIdle {
		return fmt.Errorf("%w: current phase is %s, expected %s", ErrNotIdle, c.phase, PhaseIdle)
	}
	slog.Info("triggering listening mode")
	c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantStart}
	return nil
}

func (c *Controller) TriggerTTS(text string) error {
	if c.phase != PhaseIdle && c.phase != PhaseReply {
		return fmt.Errorf("%w: cannot trigger TTS in %s phase", ErrInvalidPhase, c.phase)
	}
	slog.Info("triggering TTS", "text", text)

	audio, err := c.config.TTSSynthesizer.Synthesize(context.Background(), text)
	if err != nil {
		return fmt.Errorf("TTS synthesis failed: %w", err)
	}

	slog.Info("TTS synthesized successfully", "pcm_size", len(audio.PCM), "sample_rate", audio.SampleRate)
	return nil
}

func (c *Controller) ControlLight(action, entityID string, brightness int, color RGB) error {
	slog.Info("controlling light", "action", action, "entity", entityID)
	return nil
}

func (c *Controller) SetVolume(level float32) error {
	slog.Info("setting volume", "level", level)
	key := c.getMediaPlayerKey()
	c.commands <- esphome.Command{Type: esphome.CommandVolumeSet, Payload: esphome.VolumeSetPayload{Key: key, Level: level}}
	return nil
}

func (c *Controller) IncreaseVolume() error {
	slog.Info("increasing volume")
	key := c.getMediaPlayerKey()
	c.commands <- esphome.Command{Type: esphome.CommandVolumeUp, Payload: esphome.MediaPlayerCommandPayload{Key: key}}
	return nil
}

func (c *Controller) DecreaseVolume() error {
	slog.Info("decreasing volume")
	key := c.getMediaPlayerKey()
	c.commands <- esphome.Command{Type: esphome.CommandVolumeDown, Payload: esphome.MediaPlayerCommandPayload{Key: key}}
	return nil
}
