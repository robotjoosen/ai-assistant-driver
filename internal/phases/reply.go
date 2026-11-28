package phases

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/tts"
)

type WAVServer interface {
	ServeWAV(filePath string) (string, func(), error)
}

type ReplyPhase struct {
	synthesizer tts.Synthesizer
	server      WAVServer
	commands    chan<- esphome.Command
	storagePath string
}

func NewReplyPhase(synthesizer tts.Synthesizer, server WAVServer, commands chan<- esphome.Command, storagePath string) *ReplyPhase {
	return &ReplyPhase{
		synthesizer: synthesizer,
		server:      server,
		commands:    commands,
		storagePath: storagePath,
	}
}

// SynthesizeToURL synthesizes text, saves it as a WAV file under storagePath and serves it,
// returning the URL the device can fetch and a cleanup func that removes the served file.
func SynthesizeToURL(
	ctx context.Context,
	synthesizer tts.Synthesizer,
	server WAVServer,
	storagePath, text string,
) (string, func(), error) {
	audio, err := synthesizer.Synthesize(ctx, text)
	if err != nil {
		return "", nil, fmt.Errorf("synthesizing text: %w", err)
	}

	slog.Info("synthesized audio", "pcm_size", len(audio.PCM), "sample_rate", audio.SampleRate)

	wavPath, err := tts.SaveWAVFile(audio.PCM, audio.SampleRate, audio.BitDepth, audio.Channels, storagePath)
	if err != nil {
		return "", nil, fmt.Errorf("saving WAV file: %w", err)
	}

	slog.Info("saved WAV file", "path", wavPath)

	audioURL, cleanup, err := server.ServeWAV(wavPath)
	if err != nil {
		if removeErr := os.Remove(wavPath); removeErr != nil {
			slog.Warn("failed to remove WAV file after serving failed", "path", wavPath, "error", removeErr)
		}

		return "", nil, fmt.Errorf("serving WAV file: %w", err)
	}

	slog.Info("serving audio", "url", audioURL)

	return audioURL, cleanup, nil
}

func (p *ReplyPhase) Run(ctx context.Context, response string) (func(), error) {
	return p.RunSpoken(ctx, response, response)
}

// RunSpoken is Run for a reply of which only a part, spoken, is synthesized now. The
// device shows the whole response.
func (p *ReplyPhase) RunSpoken(ctx context.Context, response, spoken string) (func(), error) {
	slog.Info("reply phase: synthesizing text", "text_length", len(spoken))

	p.commands <- esphome.Command{Type: esphome.CommandTTSStart, Payload: esphome.TTSEndPayload{Text: response}}

	audioURL, cleanup, err := SynthesizeToURL(ctx, p.synthesizer, p.server, p.storagePath, spoken)
	if err != nil {
		slog.Error("reply phase: failed to synthesize", "error", err)
		p.commands <- esphome.Command{Type: esphome.CommandTTSEnd, Payload: esphome.TTSEndPayload{Text: response}}
		return nil, err
	}

	p.commands <- esphome.Command{
		Type:    esphome.CommandTTSEnd,
		Payload: esphome.TTSEndPayload{Text: response, AudioURL: audioURL},
	}

	return cleanup, nil
}
