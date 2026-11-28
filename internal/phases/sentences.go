package phases

import (
	"strings"
	"unicode"
)

// SplitSentences splits text after a '.', '!', '?' or newline that is followed by
// whitespace or the end of the text, so "3.5" stays whole. Pieces shorter than minLen
// runes are merged with the next one, and a short tail joins the previous piece, so the
// device is not fed many tiny files. The first piece only has to reach firstMin runes, which
// lets speech start sooner. It returns nil for blank text.
func SplitSentences(text string, firstMin, minLen int) []string {
	runes := []rune(text)

	var pieces []string
	start := 0

	for i, r := range runes {
		isStop := r == '.' || r == '!' || r == '?'
		if r == '\n' || (isStop && (i+1 == len(runes) || unicode.IsSpace(runes[i+1]))) {
			pieces = append(pieces, string(runes[start:i+1]))
			start = i + 1
		}
	}

	if start < len(runes) {
		pieces = append(pieces, string(runes[start:]))
	}

	var chunks []string
	var pending string

	for _, piece := range pieces {
		piece = strings.TrimSpace(piece)
		if piece == "" {
			continue
		}

		if pending == "" {
			pending = piece
		} else {
			pending += " " + piece
		}

		threshold := minLen
		if len(chunks) == 0 {
			threshold = firstMin
		}

		if len([]rune(pending)) >= threshold {
			chunks = append(chunks, pending)
			pending = ""
		}
	}

	switch {
	case pending == "":
	case len(chunks) > 0:
		chunks[len(chunks)-1] += " " + pending
	default:
		chunks = append(chunks, pending)
	}

	return chunks
}
