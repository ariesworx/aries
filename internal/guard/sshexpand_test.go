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

// sshFwdField reads a forward's first field as parse_fwd_field does.
func TestSSHFwdField(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in, field, raw string
		ispath, ok     bool
	}{
		{"8080:h:80", "8080", "8080", false, true},
		{"/tmp/s:h:1", "/tmp/s", "/tmp/s", true, true},
		{`~/.s\sh/s:h:1`, "~/.ssh/s", `~/.s\sh/s`, true, true},
		{`/a\:b:h:1`, "/a:b", `/a\:b`, true, true},
		{`a\/b:h:1`, "a/b", `a\/b`, false, true},
		{"[::1]:8080:h:80", "::1", "[::1]", false, true},
		{"[/tmp/s]:h:1", "/tmp/s", "[/tmp/s]", true, true},
		{"[/tmp/s]x:h:1", "", "", false, false},
		{"[/tmp/s", "", "", false, false},
		{`a\`, "", "", false, false},
		{"/tmp/s", "/tmp/s", "/tmp/s", true, true},
	} {
		field, raw, ispath, ok := sshFwdField(tc.in)
		if field != tc.field || raw != tc.raw || ispath != tc.ispath || ok != tc.ok {
			t.Errorf("sshFwdField(%q) = %q, %q, %v, %v; want %q, %q, %v, %v", tc.in, field, raw, ispath, ok, tc.field, tc.raw, tc.ispath, tc.ok)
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
