package phases

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/tts"
)

type fakeSynthesizer struct {
	audio tts.Audio
}

func (f fakeSynthesizer) Synthesize(_ context.Context, _ string) (tts.Audio, error) {
	return f.audio, nil
}

func (f fakeSynthesizer) Close() error { return nil }

type fakeWAVServer struct {
	path string
}

func (f *fakeWAVServer) ServeWAV(filePath string) (string, func(), error) {
	f.path = filePath

	return "http://example.test/reply.wav", func() {}, nil
}

func TestSpeakReply_UsesSynthesizerSampleRate(t *testing.T) {
	synthesizer := fakeSynthesizer{audio: tts.Audio{
		PCM:        make([]byte, 4800),
		SampleRate: 24000,
		BitDepth:   16,
		Channels:   1,
	}}
	server := &fakeWAVServer{}
	commands := make(chan esphome.Command, 4)
	cleanup, duration, err := SpeakReply(context.Background(), synthesizer, server, commands, t.TempDir(), "hello", "hello")
	if err != nil {
		t.Fatalf("SpeakReply() error = %v", err)
	}
	defer cleanup()

	wav, err := os.ReadFile(server.path)
	if err != nil {
		t.Fatalf("read served WAV: %v", err)
	}

	if want := 100 * time.Millisecond; duration != want {
		t.Errorf("duration = %v, want %v", duration, want)
	}

	if len(wav) != 44+4800 {
		t.Errorf("WAV size = %d, want %d: the PCM is written as synthesized", len(wav), 44+4800)
	}

	if rate := binary.LittleEndian.Uint32(wav[24:28]); rate != 24000 {
		t.Errorf("WAV sample rate = %d, want the synthesizer's 24000", rate)
	}
}

type failingSynthesizer struct{ err error }

func (f failingSynthesizer) Synthesize(_ context.Context, _ string) (tts.Audio, error) {
	return tts.Audio{}, f.err
}

func (f failingSynthesizer) Close() error { return nil }

type failingWAVServer struct{ err error }

func (f failingWAVServer) ServeWAV(string) (string, func(), error) { return "", nil, f.err }

func TestSynthesizeToURL(t *testing.T) {
	audio := tts.Audio{PCM: make([]byte, 64), SampleRate: 22050, BitDepth: 16, Channels: 1}
	boom := errors.New("boom")

	tests := []struct {
		name        string
		synthesizer tts.Synthesizer
		server      WAVServer
		wantURL     string
		wantErr     error
	}{
		{"served", fakeSynthesizer{audio: audio}, &fakeWAVServer{}, "http://example.test/reply.wav", nil},
		{"synthesis_fails", failingSynthesizer{err: boom}, &fakeWAVServer{}, "", boom},
		{"serving_fails", fakeSynthesizer{audio: audio}, failingWAVServer{err: boom}, "", boom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, cleanup, duration, err := SynthesizeToURL(context.Background(), tt.synthesizer, tt.server, t.TempDir(), "hello")

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("SynthesizeToURL() error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if cleanup != nil {
					t.Error("cleanup is set on error")
				}

				return
			}
			defer cleanup()

			if url != tt.wantURL {
				t.Errorf("url = %q, want %q", url, tt.wantURL)
			}

			if duration != audio.Duration() || duration == 0 {
				t.Errorf("duration = %v, want %v", duration, audio.Duration())
			}
		})
	}
}

func TestSynthesizeToURL_RemovesWAVWhenServingFails(t *testing.T) {
	audio := tts.Audio{PCM: make([]byte, 64), SampleRate: 22050, BitDepth: 16, Channels: 1}
	storage := t.TempDir()

	_, _, _, err := SynthesizeToURL(context.Background(), fakeSynthesizer{audio: audio},
		failingWAVServer{err: errors.New("boom")}, storage, "hello")
	if err == nil {
		t.Fatal("SynthesizeToURL() error = nil, want an error")
	}

	entries, err := os.ReadDir(storage)
	if err != nil {
		t.Fatalf("reading storage dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("storage dir has %d files left, want 0", len(entries))
	}
}
