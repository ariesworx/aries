package doctor

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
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

// fit cuts any finding and fix, whatever the server or a proxy sent, to
// a line of at most MaxNote bytes, and leaves valid UTF-8 valid.
func FuzzFit(f *testing.F) {
	f.Add("alice is not a member", "ask an admin")
	f.Add(string(make([]byte, 600)), "one")
	f.Add("aVeryLongWordWithNoSpaceAtAllThatGoesOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOnAndOn", "")
	f.Add("cannot reach (an aside (nested) never closed", "check (the network")
	f.Add("ends cut already …", "… …")
	f.Add(", …", ") (")
	f.Add("\x1b[2K\nfix: run it", "\xff\xfe (x) y")
	f.Fuzz(func(t *testing.T, found, fix string) {
		build := func(found, fix string) string {
			return notConnected + "access: the server refused: " + strconv.Quote(found) +
				". The user must act on its fix, quoted: " + strconv.Quote(fix) + "." + tail(Stop)
		}
		got := fit(found, fix, build)
		if len(got) > MaxNote {
			t.Errorf("fit(%q, %q) = %q, %d bytes, want at most %d", found, fix, got, len(got), MaxNote)
		}
		if utf8.ValidString(found) && utf8.ValidString(fix) && !utf8.ValidString(got) {
			t.Errorf("fit(%q, %q) = %q, not valid UTF-8", found, fix, got)
		}
	})
}
