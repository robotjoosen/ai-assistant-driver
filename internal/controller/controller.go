package controller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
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
	ErrNoMediaPlayer    = errors.New("the device's media player is not known yet")
	ErrNoLight          = errors.New("the device's light is not known yet")
	ErrInvalidLight     = errors.New("invalid light setting")
	ErrCommandQueueFull = errors.New("the device command queue is full")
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
	// LightKey returns the key of the device's light, or 0 while it is unknown.
	LightKey func() uint32
	// ChunkedTTS speaks a voice reply sentence by sentence (experimental).
	ChunkedTTS     bool
	Conversational ConversationalConfig
}

type ConversationalConfig struct {
	StoragePath string
}

// status is what other goroutines may read of the controller.
type status struct {
	phase       Phase
	transcript  string
	llmResponse string
	volume      float32
	muted       bool
	playerKnown bool
}

type Controller struct {
	// published is the status after the last event; only Run writes the fields it copies.
	published    atomic.Pointer[status]
	config       Config
	phase        Phase
	transcript   string
	llmResponse  string
	ttsCleanup   func()
	announcing   bool
	playbackSeen bool
	volume       float32
	muted        bool
	playerKnown  bool
	playerBusy   bool

	lightMu  sync.Mutex
	light    LightSettings
	lightSet bool

	pendingID     string
	thinkingTimer *time.Timer
	playbackTimer *time.Timer

	chunkCancel          context.CancelFunc
	chunkResults         chan chunkResult
	chunkToken           uint64
	chunksDone           bool
	playerIdle           bool
	replies              chan agent.Reply
	announceRequests     chan string
	pendingAnnouncements []announcement
	announceTimer        *time.Timer

	voiceAssistantEvents <-chan esphome.VoiceAssistantEvent
	audioEvents          <-chan esphome.AudioEvent
	mediaPlayerEvents    <-chan esphome.MediaPlayerEvent
	commands             chan<- esphome.Command
	errors               chan ErrorEvent

	getMediaPlayerKey func() uint32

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
		c.published.Store(&status{
			phase:       c.phase,
			transcript:  c.transcript,
			llmResponse: c.llmResponse,
			volume:      c.volume,
			muted:       c.muted,
			playerKnown: c.playerKnown,
		})
	}
}

func (c *Controller) snapshot() status {
	if s := c.published.Load(); s != nil {
		return *s
	}

	return status{}
}

const mediaPlayerStateIdle = "MEDIA_PLAYER_STATE_IDLE"

func (c *Controller) handleMediaPlayerEvent(event esphome.MediaPlayerEvent) {
	c.volume, c.muted, c.playerKnown = event.Volume, event.Muted, true

	wasBusy := c.playerBusy
	c.playerBusy = event.State != mediaPlayerStateIdle

	defer func() {
		if wasBusy && !c.playerBusy && c.phase == PhaseIdle && !c.announcing {
			c.restoreLight()
		}
	}()

	if c.ttsCleanup == nil {
		return
	}

	if event.State != mediaPlayerStateIdle {
		c.playbackSeen = true
		c.playerIdle = false

		return
	}

	c.playerIdle = true

	if !c.playbackSeen {
		slog.Debug("ignoring media player idle before playback started")

		return
	}

	if c.chunking() && !c.chunksDone {
		slog.Info("media player idle while more of the reply is coming")
		c.playbackSeen = false

		return
	}

	c.finishPlayback()
}

func (c *Controller) finishPlayback() {
	slog.Info("media player idle, cleaning up TTS file")
	c.stopPlaybackTimer()
	c.ttsCleanup()
	c.ttsCleanup = nil
	c.playbackSeen = false
	c.endChunks()

	if c.announcing {
		c.announcing = false

		return
	}

	slog.Info("sending voice assistant end event")
	c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantEnd}
}

// CurrentPhase, CurrentTranscript and CurrentLLMResponse are safe to call from any goroutine.
// They report the state after the last event Run handled.
func (c *Controller) CurrentPhase() Phase {
	return c.snapshot().phase
}

func (c *Controller) CurrentTranscript() string {
	return c.snapshot().transcript
}

func (c *Controller) CurrentLLMResponse() string {
	return c.snapshot().llmResponse
}

// Volume reports the speaker volume (0 to 1) and mute state the device last sent. known is false
// until the device has sent its media player state.
func (c *Controller) Volume() (level float32, muted, known bool) {
	s := c.snapshot()

	return s.volume, s.muted, s.playerKnown
}

func (c *Controller) TriggerListening() error {
	if phase := c.snapshot().phase; phase != PhaseIdle {
		return fmt.Errorf("%w: current phase is %s, expected %s", ErrNotIdle, phase, PhaseIdle)
	}
	slog.Info("triggering listening mode")
	c.commands <- esphome.Command{Type: esphome.CommandVoiceAssistantStart}
	return nil
}

func (c *Controller) TriggerTTS(text string) error {
	if phase := c.snapshot().phase; phase != PhaseIdle && phase != PhaseReply {
		return fmt.Errorf("%w: cannot trigger TTS in %s phase", ErrInvalidPhase, phase)
	}
	slog.Info("triggering TTS", "text", text)

	audio, err := c.config.TTSSynthesizer.Synthesize(context.Background(), text)
	if err != nil {
		return fmt.Errorf("TTS synthesis failed: %w", err)
	}

	slog.Info("TTS synthesized successfully", "pcm_size", len(audio.PCM), "sample_rate", audio.SampleRate)
	return nil
}

func (c *Controller) SetVolume(level float32) error {
	slog.Info("setting volume", "level", level)

	return c.sendMediaPlayerCommand(func(key uint32) esphome.Command {
		return esphome.Command{Type: esphome.CommandVolumeSet, Payload: esphome.VolumeSetPayload{Key: key, Level: level}}
	})
}

func (c *Controller) IncreaseVolume() error {
	slog.Info("increasing volume")

	return c.sendMediaPlayerCommand(func(key uint32) esphome.Command {
		return esphome.Command{Type: esphome.CommandVolumeUp, Payload: esphome.MediaPlayerCommandPayload{Key: key}}
	})
}

func (c *Controller) DecreaseVolume() error {
	slog.Info("decreasing volume")

	return c.sendMediaPlayerCommand(func(key uint32) esphome.Command {
		return esphome.Command{Type: esphome.CommandVolumeDown, Payload: esphome.MediaPlayerCommandPayload{Key: key}}
	})
}

func (c *Controller) sendMediaPlayerCommand(build func(key uint32) esphome.Command) error {
	return c.sendCommand(c.getMediaPlayerKey(), ErrNoMediaPlayer, build)
}

// LightSettings describes a change to the device's light.
type LightSettings struct {
	// On turns the light on; false turns it off and ignores the rest.
	On bool
	// Brightness is 0 to 1; nil leaves it unchanged.
	Brightness *float32
	// Color has each channel 0 to 255; nil leaves it unchanged.
	Color *RGB
}

const maxColorChannel = 255

// SetLight changes the device's light and remembers the setting. The firmware resets the light to
// its idle colour whenever a conversation or playback ends, so the controller sets it again then.
func (c *Controller) SetLight(settings LightSettings) error {
	if err := c.sendLight(settings); err != nil {
		return err
	}

	c.rememberLight(settings)

	return nil
}

// rememberLight keeps the colour and brightness of earlier settings the new one leaves open, so
// "10 percent" after "red" restores to dim red.
func (c *Controller) rememberLight(settings LightSettings) {
	c.lightMu.Lock()
	defer c.lightMu.Unlock()

	if settings.Brightness == nil {
		settings.Brightness = c.light.Brightness
	}

	if settings.Color == nil {
		settings.Color = c.light.Color
	}

	c.light, c.lightSet = settings, true
}

// restoreLight sets the light again to what was last asked for. It runs when the device reports
// it is idle, which it does only after the firmware has reset the light.
func (c *Controller) restoreLight() {
	c.lightMu.Lock()
	settings, set := c.light, c.lightSet
	c.lightMu.Unlock()

	if !set {
		return
	}

	if err := c.sendLight(settings); err != nil {
		slog.Warn("restoring the light failed", "error", err)
	}
}

func (c *Controller) sendLight(settings LightSettings) error {
	payload := esphome.LightPayload{On: settings.On}

	if settings.On {
		if b := settings.Brightness; b != nil {
			if *b < 0 || *b > 1 {
				return fmt.Errorf("%w: brightness %v is outside 0 to 1", ErrInvalidLight, *b)
			}

			payload.HasBrightness, payload.Brightness = true, *b
		}

		if rgb := settings.Color; rgb != nil {
			for _, channel := range []int{rgb.R, rgb.G, rgb.B} {
				if channel < 0 || channel > maxColorChannel {
					return fmt.Errorf("%w: colour channel %d is outside 0 to %d", ErrInvalidLight, channel, maxColorChannel)
				}
			}

			payload.HasColor = true
			payload.Red = float32(rgb.R) / maxColorChannel
			payload.Green = float32(rgb.G) / maxColorChannel
			payload.Blue = float32(rgb.B) / maxColorChannel
		}
	}

	var key uint32
	if c.config.LightKey != nil {
		key = c.config.LightKey()
	}

	slog.Info("sending light setting", "on", settings.On)

	return c.sendCommand(key, ErrNoLight, func(key uint32) esphome.Command {
		payload.Key = key

		return esphome.Command{Type: esphome.CommandLightSet, Payload: payload}
	})
}

// sendCommand queues the command for the device entity with the given key. It fails instead of
// blocking, so a caller such as a model tool learns the command was not sent.
func (c *Controller) sendCommand(key uint32, missing error, build func(key uint32) esphome.Command) error {
	if key == 0 {
		return missing
	}

	select {
	case c.commands <- build(key):
		return nil
	default:
		return ErrCommandQueueFull
	}
}
