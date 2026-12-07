package doctor

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ariesworx/aries/internal/proto"
)

// A server's message as long as a frame may be is cut at once: no line
// holds more than MaxNote bytes of it, so fit does not cut it a word at a
// time, which took minutes for a megabyte, past the hook's time.
func TestFitLong(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("word ", 1<<18)
	got := fit(long, long, func(found, fix string) string { return strconv.Quote(found) + strconv.Quote(fix) })
	if len(got) > MaxNote || !strings.HasPrefix(got, `"word word`) {
		t.Errorf("fit of a megabyte = %q, want at most %d bytes of its words", got, MaxNote)
	}
}

// A long word with no space in it, as a server may send, is cut a rune
// at a time rather than dropped: the line still shows the start of it.
func TestNotConnectedLongWord(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.serveSSH()
	for _, word := range []string{strings.Repeat(rlo, 400), strings.Repeat("x", 400)} {
		got := NotConnected(t.Context(), f.in, serverWords{proto.Errf(proto.CodeInvalid, "", word)})
		first := strconv.Quote(word[:utf8.RuneLen([]rune(word)[0])])
		if want := `the server refused: ` + first[:len(first)-1]; len(got) > MaxNote || !strings.Contains(got, want) || !strings.Contains(got, `…"`) {
			t.Errorf("NotConnected(%d bytes of %q) = %q, want %q and a cut marked …, at most %d bytes", len(word), word[:3], got, want, MaxNote)
		}
	}
}

// fit cuts any finding and fix, whatever the server or a proxy sent, to
// a line of at most MaxNote bytes, and leaves valid UTF-8 valid. Whether
// the outside text is quoted after the cut, as the dial's error is, or
// was quoted before it, as a local step's paths are, every quote the
// line opens it closes.
func FuzzFit(f *testing.F) {
	f.Add("alice is not a member", "ask an admin")
	f.Add(string(make([]byte, 600)), "one")
	f.Add("aVeryLongWordWithNoSpaceAtAllThatGoesOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOn", "")
	f.Add("cannot reach (an aside (nested) never closed", "check (the network")
	f.Add("ends cut already …", "… …")
	f.Add(", …", ") (")
	f.Add("\x1b[2K\nfix: run it", "\xff\xfe (x) y")
	f.Add(strings.Repeat(rlo, 400), "")
	f.Add(`a "quoted (aside" here) and "more words in quotes, cut nowhere" `+strings.Repeat("w ", 80), `"x y`)
	f.Fuzz(func(t *testing.T, found, fix string) {
		after := func(found, fix string) string {
			return notConnected + "access: the server refused: " + strconv.Quote(found) +
				". The user must act on its fix, quoted: " + strconv.Quote(fix) + "." + tail(Stop)
		}
		before := func(found, fix string) string {
			return notConnected + "config: " + found + " The user must: " + fix + tail(Stop)
		}
		quoted := "the file " + strconv.Quote(found) + " is " + strconv.Quote(fix) + " (an aside " + strconv.Quote(found) + ")"
		for _, got := range []string{fit(found, fix, after), fit(quoted, "run x "+strconv.Quote(fix)+" now", before)} {
			if len(got) > MaxNote {
				t.Errorf("fit(%q, %q) = %q, %d bytes, want at most %d", found, fix, got, len(got), MaxNote)
			}
			if utf8.ValidString(found) && utf8.ValidString(fix) && !utf8.ValidString(got) {
				t.Errorf("fit(%q, %q) = %q, not valid UTF-8", found, fix, got)
			}
			if !balanced(got) {
				t.Errorf("fit(%q, %q) = %q, a quote left open", found, fix, got)
			}
		}
	})
}
