package phases

import (
	"slices"
	"testing"
)

func TestSplitSentences(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		minLen int
		want   []string
	}{
		{"blank", "  \n ", 10, nil},
		{"one_sentence", "Hello there.", 5, []string{"Hello there."}},
		{"two_sentences", "It is sunny. Take a hat!", 5, []string{"It is sunny.", "Take a hat!"}},
		{"keeps_decimal_whole", "It is 3.5 degrees. Cold.", 5, []string{"It is 3.5 degrees.", "Cold."}},
		{"short_piece_merges_forward", "Yes. It is sunny today.", 10, []string{"Yes. It is sunny today."}},
		{"short_tail_joins_previous", "The weather is nice today. Yes.", 10, []string{"The weather is nice today. Yes."}},
		{"no_punctuation", "no punctuation at all", 5, []string{"no punctuation at all"}},
		{"newline_splits", "First line\nSecond line", 5, []string{"First line", "Second line"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SplitSentences(tt.text, tt.minLen)
			if !slices.Equal(got, tt.want) {
				t.Errorf("SplitSentences(%q, %d) = %q, want %q", tt.text, tt.minLen, got, tt.want)
			}
		})
	}
}
