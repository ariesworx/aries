package guard

import (
	"slices"
	"testing"
)

// sshArgvSplit splits as OpenSSH's argv_split does (ar-z3bkbpvg).
func TestSSHArgvSplit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in   string
		want []string
		ok   bool
	}{
		{"", nil, true},
		{"  a\tb  ", []string{"a", "b"}, true},
		{`~/.s"s"h/kh`, []string{"~/.ssh/kh"}, true},
		{`"~/.s"sh/cm`, []string{"~/.ssh/cm"}, true},
		{`'a b' c`, []string{"a b", "c"}, true},
		{`"a 'b' c"`, []string{"a 'b' c"}, true},
		{`a\ b`, []string{"a b"}, true},
		{`"a\ b"`, []string{`a\ b`}, true},
		{`a\"b \\ \x`, []string{`a"b`, `\`, `\x`}, true},
		{`a #b`, []string{"a"}, true},
		{`a#b`, []string{"a#b"}, true},
		{`"a`, nil, false},
		{`a 'b`, nil, false},
		{"a\nb", []string{"a\nb"}, true},
	} {
		got, ok := sshArgvSplit(tc.in)
		if ok != tc.ok || !slices.Equal(got, tc.want) {
			t.Errorf("sshArgvSplit(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// sshExpand reads ssh's %-tokens as the write rule does.
func TestSSHExpand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in, user, want string
		expanded       bool
	}{
		{"/tmp/cm", "", "/tmp/cm", false},
		{"/tmp/cm-%C", "", "/tmp/cm-0", false},
		{"/tmp/%i-%p", "", "/tmp/0-0", false},
		{"100%%", "", "100%", false},
		{"%d/.ssh/cm", "", "~/.ssh/cm", false},
		{"%d/.%r/cm", "ssh", "~/.ssh/cm", false},
		{"%d/.%r/cm", "", "~/.\x00/cm", true},
		{"/x%d", "", "/x\x00", true},
		{"/tmp/%h-%u", "git", "/tmp/\x00-\x00", true},
		{"/tmp/a%", "", "/tmp/a\x00", true},
	} {
		got, expanded := sshExpand(tc.in, tc.user)
		if got != tc.want || expanded != tc.expanded {
			t.Errorf("sshExpand(%q, %q) = %q, %v; want %q, %v", tc.in, tc.user, got, expanded, tc.want, tc.expanded)
		}
	}
}
