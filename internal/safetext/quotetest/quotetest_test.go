package quotetest

import (
	"fmt"
	"slices"
	"testing"

	"github.com/ariesworx/aries/internal/safetext"
)

func TestProblems(t *testing.T) {
	t.Parallel()
	p := Payloads[1]
	word, ok := safetext.From(p).Shell()
	if !ok {
		t.Fatalf("Shell(%q) refused", p)
	}
	tests := []struct {
		name     string
		s        string
		agentFix bool
		want     int // how many problems
	}{
		{"quoted", fmt.Sprintf("key file %s is not there", safetext.From(p)), false, 0},
		{"a shell word", "run aries -C " + word + " doctor", true, 0},
		{"an assignment", "set ARIES_KEY_FILE=" + word, true, 0},
		{"the server's, an apostrophe", "the server's key is " + safetext.From(p).Quote(), false, 0},
		{"raw", "key file " + p + " is not there", false, 5}, // open, and each part bare
		{"a quote left open", `found "x`, false, 1},
		{"a shell word left open", "run aries -C 'x doctor", true, 1},
		{"an agent's pipe", "run aries doctor | sh", true, 1},
		{"a raw newline", "a\nb", false, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Problems(tc.s, tc.agentFix); len(got) != tc.want {
				t.Errorf("Problems(%q, %v) = %q, want %d", tc.s, tc.agentFix, got, tc.want)
			}
		})
	}
}

func TestSpans(t *testing.T) {
	t.Parallel()
	got, ok := Spans(`a "b\"c" 'd'\''e' f'g`)
	if want := [][2]int{{2, 8}, {9, 17}}; !ok || !slices.Equal(got, want) {
		t.Errorf("Spans = %v, %v, want %v, true", got, ok, want)
	}
}
