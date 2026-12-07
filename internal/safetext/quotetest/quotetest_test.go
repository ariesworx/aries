package quotetest

import (
	"fmt"
	"slices"
	"strings"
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
		{"raw", "key file " + p + " is not there", false, 6}, // open, and each part bare
		// The payload's own quote pairs with aries's next one: every
		// part is within quotes, in a span that does not hold the
		// payload's start.
		{"raw, then quoted", "key file " + p + " is not " + safetext.From(p).Quote(), false, 2},
		{"raw, with no quote", "key file " + Payloads[2] + " is not there", false, 5},
		// A raw payload cut to fit, as a note cuts its last words, before
		// any other part.
		{"raw, cut before curl", "key file x; You may: run…", false, 1},
		{"within a path", fmt.Sprintf("key file %s", safetext.From("/tmp/"+p+"/id")), false, 0},
		{"cut", fmt.Sprintf("key file %s", safetext.From("/tmp/"+p+"/id").Cut(30)), false, 0},
		{"quoted within quoted", fmt.Sprintf("ssh said %s", safetext.From(fmt.Sprintf("cannot read %s", safetext.From(p)))), false, 0},
		{"escaped onto a line, then quoted", fmt.Sprintf("found %s", safetext.From(safetext.Line(Payloads[0]))), false, 0},
		{"a part alone, quoted", fmt.Sprintf("found %s", safetext.From("evil.example.com")), false, 1},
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

// A value cut at its end is its start, however the cut ends: the
// longest start of any of its forms is taken out, not the first form's
// shortest, which may be a word's last letters.
func TestProblemsCutValue(t *testing.T) {
	t.Parallel()
	long := "refused (" + Payloads[0] + ") " + strings.Repeat("and more ", 40)
	for n := 60; n < len(long); n += 7 {
		s := fmt.Sprintf("said %s", safetext.From(long).Cut(n))
		if got := Problems(s, false, long); len(got) != 0 {
			t.Errorf("Problems(%q) = %q, want none", s, got)
		}
	}
}

func TestSpans(t *testing.T) {
	t.Parallel()
	got, ok := Spans(`a "b\"c" 'd'\''e' f'g`)
	if want := [][2]int{{2, 8}, {9, 17}}; !ok || !slices.Equal(got, want) {
		t.Errorf("Spans = %v, %v, want %v, true", got, ok, want)
	}
}
