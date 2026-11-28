package tts

import (
	"context"
	"time"
)

// Audio is synthesized PCM together with the format it was produced in.
type Audio struct {
	PCM        []byte
	SampleRate int
	BitDepth   int
	Channels   int
}

// Duration is how long the audio plays, or 0 when the format is incomplete.
func (a Audio) Duration() time.Duration {
	bytesPerSecond := a.SampleRate * a.BitDepth / 8 * a.Channels
	if bytesPerSecond <= 0 {
		return 0
	}

	return time.Duration(len(a.PCM)) * time.Second / time.Duration(bytesPerSecond)
}

type Synthesizer interface {
	Synthesize(ctx context.Context, text string) (Audio, error)
	Close() error
}
