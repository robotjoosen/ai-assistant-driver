package phases

import (
	"context"
	"log/slog"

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

func (p *ReplyPhase) Run(ctx context.Context, response string) (func(), error) {
	slog.Info("reply phase: synthesizing text", "text_length", len(response))

	p.commands <- esphome.Command{Type: esphome.CommandTTSStart, Payload: esphome.TTSEndPayload{Text: response}}

	audio, err := p.synthesizer.Synthesize(ctx, response)
	if err != nil {
		slog.Error("reply phase: failed to synthesize", "error", err)
		p.commands <- esphome.Command{Type: esphome.CommandTTSEnd, Payload: esphome.TTSEndPayload{Text: response}}
		return nil, err
	}

	slog.Info("reply phase: synthesized audio", "pcm_size", len(audio.PCM), "sample_rate", audio.SampleRate)

	wavPath, err := tts.SaveWAVFile(audio.PCM, audio.SampleRate, audio.BitDepth, audio.Channels, p.storagePath)
	if err != nil {
		slog.Error("reply phase: failed to save WAV", "error", err)
		p.commands <- esphome.Command{Type: esphome.CommandTTSEnd, Payload: esphome.TTSEndPayload{Text: response}}
		return nil, err
	}

	slog.Info("reply phase: saved WAV file", "path", wavPath)

	audioURL, cleanup, err := p.server.ServeWAV(wavPath)
	if err != nil {
		slog.Error("reply phase: failed to serve WAV", "error", err)
		p.commands <- esphome.Command{Type: esphome.CommandTTSEnd, Payload: esphome.TTSEndPayload{Text: response}}
		return nil, err
	}

	slog.Info("reply phase: audio URL", "url", audioURL)

	p.commands <- esphome.Command{
		Type:    esphome.CommandTTSEnd,
		Payload: esphome.TTSEndPayload{Text: response, AudioURL: audioURL},
	}

	return cleanup, nil
}
