package phases

import (
	"context"
	"os"
	"testing"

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

func TestReplyPhase_UsesSynthesizerSampleRate(t *testing.T) {
	// 2400 samples at 24 kHz is 100 ms; EncodeWAV resamples to 16 kHz, giving 1600
	// samples. Assuming 22050 Hz would give about 1742 samples instead.
	synthesizer := fakeSynthesizer{audio: tts.Audio{
		PCM:        make([]byte, 4800),
		SampleRate: 24000,
		BitDepth:   16,
		Channels:   1,
	}}
	server := &fakeWAVServer{}
	commands := make(chan esphome.Command, 4)
	phase := NewReplyPhase(synthesizer, server, commands, t.TempDir())

	cleanup, err := phase.Run(context.Background(), "hello")
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	defer cleanup()

	info, err := os.Stat(server.path)
	if err != nil {
		t.Fatalf("stat served WAV: %v", err)
	}

	const wantSize = 44 + 1600*2
	if diff := info.Size() - wantSize; diff < -4 || diff > 4 {
		t.Errorf("WAV size = %d, want %d +/- 4", info.Size(), wantSize)
	}
}
