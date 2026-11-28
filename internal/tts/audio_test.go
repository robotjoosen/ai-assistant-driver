package tts

import (
	"testing"
	"time"
)

func TestAudio_Duration(t *testing.T) {
	tests := []struct {
		name  string
		audio Audio
		want  time.Duration
	}{
		{"mono_16bit", Audio{PCM: make([]byte, 44100), SampleRate: 22050, BitDepth: 16, Channels: 1}, time.Second},
		{"stereo_16bit", Audio{PCM: make([]byte, 96000), SampleRate: 48000, BitDepth: 16, Channels: 2}, 500 * time.Millisecond},
		{"story_length", Audio{PCM: make([]byte, 2400256), SampleRate: 22050, BitDepth: 16, Channels: 1}, 54*time.Second + 428*time.Millisecond},
		{"empty", Audio{SampleRate: 22050, BitDepth: 16, Channels: 1}, 0},
		{"no_format", Audio{PCM: make([]byte, 100)}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.audio.Duration()
			if diff := got - tt.want; diff < -time.Millisecond || diff > time.Millisecond {
				t.Errorf("Duration() = %v, want %v", got, tt.want)
			}
		})
	}
}
