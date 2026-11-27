package tts

import (
	"context"
)

// Audio is synthesized PCM together with the format it was produced in.
type Audio struct {
	PCM        []byte
	SampleRate int
	BitDepth   int
	Channels   int
}

type Synthesizer interface {
	Synthesize(ctx context.Context, text string) (Audio, error)
	Close() error
}
