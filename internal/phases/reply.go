package phases

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/tts"
)

type WAVServer interface {
	ServeWAV(filePath string) (string, func(), error)
}

// SynthesizeToURL synthesizes text, saves it as a WAV file under storagePath and serves it,
// returning the URL the device can fetch, a cleanup func that removes the served file, and how
// long the audio plays.
func SynthesizeToURL(
	ctx context.Context,
	synthesizer tts.Synthesizer,
	server WAVServer,
	storagePath, text string,
) (string, func(), time.Duration, error) {
	audio, err := synthesizer.Synthesize(ctx, text)
	if err != nil {
		return "", nil, 0, fmt.Errorf("synthesizing text: %w", err)
	}

	slog.Info("synthesized audio", "pcm_size", len(audio.PCM), "sample_rate", audio.SampleRate)

	wavPath, err := tts.SaveWAVFile(audio.PCM, audio.SampleRate, audio.BitDepth, audio.Channels, storagePath)
	if err != nil {
		return "", nil, 0, fmt.Errorf("saving WAV file: %w", err)
	}

	slog.Info("saved WAV file", "path", wavPath)

	audioURL, cleanup, err := server.ServeWAV(wavPath)
	if err != nil {
		if removeErr := os.Remove(wavPath); removeErr != nil {
			slog.Warn("failed to remove WAV file after serving failed", "path", wavPath, "error", removeErr)
		}

		return "", nil, 0, fmt.Errorf("serving WAV file: %w", err)
	}

	slog.Info("serving audio", "url", audioURL)

	return audioURL, cleanup, audio.Duration(), nil
}

// SpeakReply synthesizes spoken, which is response or its first part, and hands it to the
// device between the TTS-start and TTS-end commands. The device shows the whole response. It
// returns the cleanup for the served file and how long the spoken part plays.
func SpeakReply(
	ctx context.Context,
	synthesizer tts.Synthesizer,
	server WAVServer,
	commands chan<- esphome.Command,
	storagePath, response, spoken string,
) (func(), time.Duration, error) {
	slog.Info("reply phase: synthesizing text", "text_length", len(spoken))

	commands <- esphome.Command{Type: esphome.CommandTTSStart, Payload: esphome.TTSEndPayload{Text: response}}

	audioURL, cleanup, duration, err := SynthesizeToURL(ctx, synthesizer, server, storagePath, spoken)
	if err != nil {
		slog.Error("reply phase: failed to synthesize", "error", err)
		commands <- esphome.Command{Type: esphome.CommandTTSEnd, Payload: esphome.TTSEndPayload{Text: response}}
		return nil, 0, err
	}

	commands <- esphome.Command{
		Type:    esphome.CommandTTSEnd,
		Payload: esphome.TTSEndPayload{Text: response, AudioURL: audioURL},
	}

	return cleanup, duration, nil
}
