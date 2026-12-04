package tts

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/config"
	"github.com/robotjoosen/ai-assistant-driver/internal/wyoming"
)

type WyomingSynthesizer struct {
	host     string
	port     int
	language string
}

func NewSynthesizer(cfg config.ConversationalConfig) (Synthesizer, error) {
	host := cfg.SynthesizerHost
	if host == "" {
		host = cfg.Host
		if host == "" {
			host = "localhost"
		}
	}

	port := cfg.SynthesizerPort
	if port == 0 {
		port = 10200
	}

	language := cfg.SynthesizerLanguage
	if language == "" {
		language = cfg.Language
		if language == "" {
			language = "en"
		}
	}

	return &WyomingSynthesizer{
		host:     host,
		port:     port,
		language: language,
	}, nil
}

func (s *WyomingSynthesizer) Synthesize(ctx context.Context, text string) (Audio, error) {
	slog.Debug("connecting to Piper for synthesis", "host", s.host, "port", s.port)

	client, err := wyoming.NewClient(s.host, s.port)
	if err != nil {
		return Audio{}, fmt.Errorf("failed to connect to Piper: %w", err)
	}
	defer func() {
		// Also closed by the cancel callback, so an already-closed error is expected then.
		if err := client.Close(); err != nil {
			slog.Debug("closing Piper connection", "error", err)
		}
	}()

	// Closing the connection unblocks a pending read, so a cancelled reply stops waiting for Piper.
	stop := context.AfterFunc(ctx, func() {
		if err := client.Close(); err != nil {
			slog.Warn("failed to close Piper connection on cancel", "error", err)
		}
	})
	defer stop()

	slog.Debug("sending synthesize event to Piper", "text", text, "text_length", len(text))
	event := wyoming.NewSynthesizeEvent(text)
	if err := client.WriteEvent(event, nil); err != nil {
		if ctx.Err() != nil {
			return Audio{}, fmt.Errorf("synthesis cancelled: %w", ctx.Err())
		}

		return Audio{}, fmt.Errorf("failed to send synthesize event: %w", err)
	}

	slog.Debug("synthesize event sent, waiting for audio response from Piper")

	var audioData []byte
	var sampleRate int
	var sampleWidth int
	var channels int

	for {
		evt, payload, err := client.ReadEventWithTimeout(120 * time.Second)
		if err != nil {
			if ctx.Err() != nil {
				return Audio{}, fmt.Errorf("synthesis cancelled: %w", ctx.Err())
			}

			return Audio{}, fmt.Errorf("failed to read event from Piper: %w", err)
		}

		slog.Debug("received event from Piper", "type", evt.Type)

		switch evt.Type {
		case wyoming.EventAudioStart:
			audioStartData, err := evt.GetAudioStartData()
			if err != nil {
				return Audio{}, fmt.Errorf("failed to parse audio-start data: %w", err)
			}
			sampleRate = audioStartData.Rate
			sampleWidth = audioStartData.Width
			channels = audioStartData.Channels
			slog.Info("received audio-start from Piper", "rate", sampleRate, "width", sampleWidth, "channels", channels)

		case wyoming.EventAudioChunk:
			if payload != nil {
				audioData = append(audioData, payload...)
				slog.Debug("received audio chunk from Piper", "chunk_size", len(payload), "total_size", len(audioData))
			}

		case wyoming.EventAudioStop:
			slog.Info("received audio-stop from Piper", "total_size", len(audioData))
			return s.audio(audioData, sampleRate, sampleWidth, channels), nil

		case wyoming.EventSynthesizeStopped:
			slog.Info("received synthesize-stopped from Piper", "total_size", len(audioData))
			return s.audio(audioData, sampleRate, sampleWidth, channels), nil

		default:
			slog.Debug("unhandled event from Piper", "type", evt.Type)
		}
	}
}

func (s *WyomingSynthesizer) audio(pcm []byte, rate, widthBytes, channels int) Audio {
	sampleRate, bitDepth, channelCount := formatOrDefault(rate, widthBytes, channels)

	return Audio{PCM: pcm, SampleRate: sampleRate, BitDepth: bitDepth, Channels: channelCount}
}

func formatOrDefault(rate, widthBytes, channels int) (sampleRate, bitDepth, channelCount int) {
	sampleRate, bitDepth, channelCount = rate, widthBytes*8, channels
	if sampleRate == 0 {
		sampleRate = 22050
	}
	if bitDepth == 0 {
		bitDepth = 16
	}
	if channelCount == 0 {
		channelCount = 1
	}

	return sampleRate, bitDepth, channelCount
}
