package tts

import "testing"

func TestFormatOrDefault(t *testing.T) {
	tests := []struct {
		name                                 string
		rate, width, channels                int
		wantRate, wantBitDepth, wantChannels int
	}{
		{"piper_24000", 24000, 2, 1, 24000, 16, 1},
		{"all_zero_defaults", 0, 0, 0, 22050, 16, 1},
		{"piper_16000", 16000, 2, 1, 16000, 16, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rate, bitDepth, channels := formatOrDefault(tt.rate, tt.width, tt.channels)
			if rate != tt.wantRate || bitDepth != tt.wantBitDepth || channels != tt.wantChannels {
				t.Errorf("formatOrDefault(%d, %d, %d) = %d, %d, %d; want %d, %d, %d",
					tt.rate, tt.width, tt.channels, rate, bitDepth, channels,
					tt.wantRate, tt.wantBitDepth, tt.wantChannels)
			}
		})
	}
}
