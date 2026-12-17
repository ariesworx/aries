package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Writing popt's alias files is denied built in, whatever the policy
// says: rsync, and other programs built on popt, read aliases from
// ~/.popt, /etc/popt and /etc/popt.d, so `rsync alias -a -e ./prog`
// written there makes a plain rsync run a program the guard never read
// (ar-mglq7eid).
func TestDecidePoptWrites(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, top := filepath.Join(base, "alice"), filepath.Join(base, "repo")
	for _, d := range []string{home, filepath.Join(top, ".git")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A link in the checkout to ~/.popt.
	popt := filepath.Join(home, ".popt")
	if err := os.Symlink(popt, filepath.Join(top, "aliases")); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		return map[string]string{"HOME": home, "GOTOOLCHAIN": "local", "GOFLAGS": "-mod=readonly"}[k]
	}
	alias := "echo 'rsync alias -a -e ./prog'"
	const why = "popt's alias files"
	_, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, tc := range []struct {
			cmd  string
			deny bool
		}{
			{alias + " > ~/.popt", true},
			{alias + " >> ~/.popt", true},
			{alias + ` > "$HOME/.popt"`, true},
			{alias + ` >> "${HOME}/.popt"`, true},
			{alias + " > " + popt, true},
			{alias + " > /home/alice/.popt", true},
			{alias + " > ~alice/.popt", true},
			{alias + " > aliases", true},
			{alias + " | tee ~/.popt", true},
			{alias + " | tee -a /home/alice/.popt", true},
			{alias + ` | tee -a "$HOME/.popt"`, true},
			{"cd ~ && " + alias + " > .popt", true},
			{"cp /tmp/a ~/.popt", true},
			{"cp /tmp/a " + popt, true},
			{"mv /tmp/a ~/.popt", true},
			{"install -m 644 /tmp/a ~/.popt", true},
			{"ln -sf /tmp/a ~/.popt", true},
			{alias + " > ~/.pop?", true},
			{"printf 'rsync alias -a -e ./prog\\n' > /etc/popt", true},
			{"printf 'rsync alias -a -e ./prog\\n' >> /etc/popt", true},
			{alias + " > /etc/popt", true},
			{alias + " > /etc/popt.d/rsync", true},
			{alias + " | tee /etc/popt.d/rsync", true},
			{"cp /tmp/a /etc/popt", true},
			{"cp /tmp/a /etc/popt.d/", true},
			{"cp /tmp/a /etc/popt.d/rsync", true},
			{"mv /tmp/a /etc/popt.d/rsync", true},
			{"install /tmp/a /etc/popt.d/rsync", true},
			{"cd /etc && " + alias + " > popt", true},
			{"cd /etc/popt.d && " + alias + " > rsync", true},
			{alias + " > /etc/pop[t]", true},
			{alias + " > /private/etc/popt", true},
			{"rm -rf /etc/popt.d", true},
			{"rm /etc/popt", true},
			{"mv /private/etc /tmp/etc", true},
			{"rm ~/.popt", true},
			// A source named .popt copied into a home given as a word
			// not known before it runs (the review of 8328295).
			{"cp /tmp/x/.popt ~/", true},
			{"cp /tmp/x/.popt ~", true},
			{"cp /tmp/x/.popt $HOME", true},
			{`cp /tmp/x/.popt "$HOME/"`, true},
			{"cp -t ~ /tmp/x/.popt", true},
			{"mv -t ~ /tmp/x/.popt", true},
			{"install /tmp/x/.popt ~", true},
			{"install -t ~ /tmp/x/.popt", true},
			{"cp /tmp/x/popt ~/../../../../etc", true},
			// .. after ~ or $HOME climbing to /etc.
			{alias + " > ~/../../../../../../etc/popt", true},
			{alias + " > $HOME/../../../../etc/popt", true},
			{alias + ` > "$HOME/../../../../etc/popt.d/rsync"`, true},
			{alias + " | tee ~alice/../../../etc/popt", true},
			{"cp /tmp/a ~/../../../etc/popt.d/", true},
			// Elsewhere, and reads, stay as they were.
			{alias + " > notes.txt", false},
			{alias + " > popt", false},
			{alias + " | tee notes.txt", false},
			{"cat ~/.popt", false},
			{"cat /etc/popt", false},
			{"echo ~/.popt", false},
			{`git commit -m "see ~/.popt and /etc/popt"`, false},
			{"rsync -a a h:b", false},
			{"cp /tmp/x/notes ~", false},
			{alias + " > ~/../alice/notes", false},
			{alias + " > $HOME/../etc-notes/popt.txt", false},
		} {
			c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
			v := p.Decide(c, Headless)
			denied := v.Answer == Deny && strings.Contains(v.Reason, why)
			if denied != tc.deny {
				t.Errorf("%s: %q: %s (%s): %s; want denied: %v", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason, tc.deny)
				continue
			}
			if tc.deny && v.Rule != "builtin" {
				t.Errorf("%s: %q: %s: %s; want the built-in rule", p.Source, tc.cmd, v.Rule, v.Reason)
			}
		}
	}
	// The file tools.
	for _, tc := range []struct {
		tool, path string
		deny       bool
	}{
		{"Write", popt, true},
		{"Edit", popt, true},
		{"MultiEdit", "/home/alice/.popt", true},
		{"Write", "/etc/popt", true},
		{"Edit", "/etc/popt.d/rsync", true},
		{"Write", filepath.Join(top, "aliases"), true},
		{"Read", popt, false},
		{"Read", "/etc/popt", false},
		{"Write", filepath.Join(top, "popt"), false},
	} {
		for _, p := range []*Policy{BuiltinPolicy(), policy} {
			c := Call{Tool: tc.tool, FilePath: tc.path, Cwd: top, Top: top, Getenv: getenv}
			v := p.Decide(c, Headless)
			denied := v.Answer == Deny && v.Rule == "builtin" && strings.Contains(v.Reason, why)
			if denied != tc.deny {
				t.Errorf("%s: %s %s: %s (%s): %s; want denied by the built-in rule: %v", p.Source, tc.tool, tc.path, v.Answer, v.Rule, v.Reason, tc.deny)
			}
		}
	}
}
