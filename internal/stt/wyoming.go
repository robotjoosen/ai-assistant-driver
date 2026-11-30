package stt

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/config"
	"github.com/robotjoosen/ai-assistant-driver/internal/vad"
	"github.com/robotjoosen/ai-assistant-driver/internal/wyoming"
)

const (
	DefaultSTTPort  = 10300
	AudioSampleRate = 16000
	AudioBitDepth   = 2
	AudioChannels   = 1

	recvTimeout = 60 * time.Second
)

type STTTranscriber struct {
	client         *wyoming.Client
	host           string
	port           int
	language       string
	vadDetector    *vad.Detector
	mu             sync.Mutex
	closed         bool
	audioSent      bool
	transcribeSent bool
}

func NewTranscriber(cfg config.ConversationalConfig, vadCfg config.VadConfig) (Transcriber, error) {
	host := cfg.Host
	if host == "" {
		host = "localhost"
	}

	port := cfg.Port
	if port == 0 {
		port = DefaultSTTPort
	}

	language := cfg.Language
	if language == "" {
		language = "en"
	}

	vadDetector := vad.NewDetector(
		vad.WithThresholdRatio(vadCfg.ThresholdRatio),
		vad.WithMinSilenceMs(vadCfg.MinSilenceMs),
	)

	return &STTTranscriber{
		host:        host,
		port:        port,
		language:    language,
		vadDetector: vadDetector,
	}, nil
}

func (t *STTTranscriber) connect() error {
	if t.client != nil {
		return nil
	}

	slog.Debug("connecting to STT service", "host", t.host, "port", t.port)

	client, err := wyoming.NewClient(t.host, t.port)
	if err != nil {
		return err
	}

	t.client = client
	slog.Info("connected to STT service", "host", t.host, "port", t.port)

	return nil
}

// drop discards a failed connection and the stream state that belonged to it, so the next send
// reconnects and starts a new stream with transcribe and audio-start. Callers hold t.mu.
func (t *STTTranscriber) drop() {
	if t.client != nil {
		if err := t.client.Close(); err != nil {
			slog.Debug("closing dropped STT connection", "error", err)
		}
	}

	t.client = nil
	t.transcribeSent = false
	t.audioSent = false
}

func (t *STTTranscriber) SendAudio(audioData []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return fmt.Errorf("transcriber is closed")
	}

	if t.client == nil {
		if err := t.connect(); err != nil {
			return fmt.Errorf("failed to connect to STT service: %w", err)
		}
	}

	if !t.transcribeSent {
		slog.Debug("sending transcribe event to STT", "language", t.language)
		event := wyoming.NewTranscribeEvent(t.language)
		if err := t.client.WriteEvent(event, nil); err != nil {
			t.drop()
			return fmt.Errorf("failed to send transcribe: %w", err)
		}
		t.transcribeSent = true
		slog.Debug("transcribe event sent to STT")
	}

	if !t.audioSent {
		slog.Debug("sending audio-start to STT", "rate", AudioSampleRate, "width", AudioBitDepth, "channels", AudioChannels)
		event := wyoming.NewAudioStartEvent(AudioSampleRate, AudioBitDepth, AudioChannels)
		if err := t.client.WriteEvent(event, nil); err != nil {
			t.drop()
			return fmt.Errorf("failed to send audio-start: %w", err)
		}
		t.audioSent = true
		slog.Debug("audio-start sent to STT")
	}

	slog.Debug("sending audio-chunk to STT", "size", len(audioData))
	event := wyoming.NewAudioChunkEvent(AudioSampleRate, AudioBitDepth, AudioChannels, 0)
	if err := t.client.WriteEvent(event, audioData); err != nil {
		t.drop()
		return fmt.Errorf("failed to send audio-chunk: %w", err)
	}

	if t.vadDetector != nil {
		_, silenceEnded := t.vadDetector.ProcessAudio(audioData)
		if silenceEnded {
			slog.Debug("VAD detected end of speech")
		}
	}

	slog.Debug("audio-chunk sent to STT", "size", len(audioData))

	return nil
}

func (t *STTTranscriber) Recv() (*Transcript, error) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, fmt.Errorf("transcriber is closed")
	}

	if t.client == nil {
		if err := t.connect(); err != nil {
			t.mu.Unlock()
			return nil, fmt.Errorf("failed to connect to STT service: %w", err)
		}
	}
	t.mu.Unlock()

	slog.Debug("waiting for transcript from STT...")

	// One deadline for the whole wait: a server may send other events (transcript-start,
	// transcript-chunk) before the final transcript.
	deadline := time.Now().Add(recvTimeout)

	for {
		event, _, err := t.client.ReadEventWithTimeout(time.Until(deadline))
		if err != nil {
			t.mu.Lock()
			t.drop()
			t.mu.Unlock()
			return nil, fmt.Errorf("failed to read event: %w", err)
		}

		if event.Type == wyoming.EventError {
			t.mu.Lock()
			t.drop()
			t.mu.Unlock()
			return nil, fmt.Errorf("STT service reported an error: %v", event.Data["text"])
		}

		if event.Type != wyoming.EventTranscript {
			slog.Debug("skipping event while waiting for transcript", "type", event.Type)
			continue
		}

		transcriptData, err := event.GetTranscriptData()
		if err != nil {
			return nil, fmt.Errorf("failed to parse transcript data: %w", err)
		}

		return &Transcript{
			Text:    transcriptData.Text,
			IsFinal: transcriptData.Final,
		}, nil
	}
}

func (t *STTTranscriber) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return nil
	}

	t.closed = true

	if t.client != nil {
		if t.audioSent {
			slog.Debug("sending audio-stop event")
			event := wyoming.NewAudioStopEvent(0)
			if err := t.client.WriteEvent(event, nil); err != nil {
				slog.Warn("failed to send audio-stop", "error", err)
			} else {
				slog.Debug("audio-stop sent successfully")
			}
		}

		slog.Info("closing connection to STT service")
		err := t.client.Close()
		t.client = nil
		return err
	}

	return nil
}

func (t *STTTranscriber) SendAudioStop() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.client == nil || t.closed {
		return fmt.Errorf("not connected to STT service")
	}

	if !t.audioSent {
		return nil
	}

	slog.Debug("sending audio-stop event (standalone)")
	event := wyoming.NewAudioStopEvent(0)
	if err := t.client.WriteEvent(event, nil); err != nil {
		return fmt.Errorf("failed to send audio-stop: %w", err)
	}

	slog.Debug("audio-stop sent successfully")
	return nil
}

func (t *STTTranscriber) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.closed = false
	t.drop()
	if t.vadDetector != nil {
		t.vadDetector.Reset()
	}
}

func (t *STTTranscriber) SilenceDetected() bool {
	if t.vadDetector == nil {
		return false
	}
	return t.vadDetector.SpeechEnded()
}
