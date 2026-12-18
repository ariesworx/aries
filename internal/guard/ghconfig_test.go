package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gh's sign-in is denied built in, whatever the policy says
// (ar-qeuzucwc): aries sends gh's enterprise tokens only to a host gh's
// hosts.yml lists, so a session that signs gh in to a host, prints its
// token, or writes gh's configuration directory could add one, or read
// what gh holds.
func TestDecideGHSignIn(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, top := filepath.Join(base, "alice"), filepath.Join(base, "repo")
	xdg, ghDir := filepath.Join(base, "xdg"), filepath.Join(base, "cfg", "ghconf")
	for _, d := range []string{home, filepath.Join(top, ".git"), xdg, ghDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A link in the checkout to gh's hosts.yml.
	hosts := filepath.Join(home, ".config", "gh", "hosts.yml")
	if err := os.Symlink(hosts, filepath.Join(top, "hosts")); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"HOME": home, "GOTOOLCHAIN": "local", "GOFLAGS": "-mod=readonly"}
	getenv := func(k string) string { return env[k] }
	withDirs := func(k string) string {
		switch k {
		case "XDG_CONFIG_HOME":
			return xdg
		case "GH_CONFIG_DIR":
			return ghDir
		}
		return env[k]
	}
	const why = "gh's sign-in"
	_, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, tc := range []struct {
			cmd    string
			deny   bool
			getenv func(string) string
		}{
			{"gh auth login --hostname git.example.com", true, nil},
			{"gh auth login --with-token < token.txt", true, nil},
			{"gh auth token", true, nil},
			{"gh auth token --hostname git.example.com", true, nil},
			{"echo x | gh auth login --with-token", true, nil},
			{"gh config set -h git.example.com git_protocol https", true, nil},
			// Without -h too: a word rule cannot tell config.yml from
			// hosts.yml.
			{"gh config set prompt disabled", true, nil},
			{"echo 'git.example.com:' >> ~/.config/gh/hosts.yml", true, nil},
			{`echo x > "$HOME/.config/gh/hosts.yml"`, true, nil},
			{"echo x > /home/alice/.config/gh/hosts.yml", true, nil},
			{"echo x > " + hosts, true, nil},
			{"echo x > " + filepath.Join(top, "hosts"), true, nil},
			{"echo x | tee -a ~/.config/gh/hosts.yml", true, nil},
			{"cp /tmp/h ~/.config/gh/hosts.yml", true, nil},
			{"cp /tmp/h ~/.config/gh/", true, nil},
			{"mv /tmp/h ~/.config/gh/config.yml", true, nil},
			{"rm -rf ~/.config/gh", true, nil},
			{"rm -rf ~/.config", true, nil},
			{"cd ~/.config/gh && echo x > hosts.yml", true, nil},
			{"echo x > ~/.config/g[h]/hosts.yml", true, nil},
			{`echo x > "$XDG_CONFIG_HOME/gh/hosts.yml"`, true, nil},
			{`echo x > "$GH_CONFIG_DIR/hosts.yml"`, true, nil},
			{`echo x > "$APPDATA/GitHub CLI/hosts.yml"`, true, nil},
			{`echo x > '/c/Users/alice/AppData/Roaming/GitHub CLI/hosts.yml'`, true, nil},
			{"echo x > " + filepath.Join(xdg, "gh", "hosts.yml"), true, withDirs},
			{"echo x > " + filepath.Join(ghDir, "hosts.yml"), true, withDirs},
			// A directory above the session's GH_CONFIG_DIR. (One above
			// XDG_CONFIG_HOME is git's rule's first: it holds git's.)
			{"rm -rf " + filepath.Join(base, "cfg"), true, withDirs},
			// Reads, gh's other commands, and files elsewhere stay as
			// they were.
			{"gh auth status", false, nil},
			{"gh auth setup-git", false, nil},
			{"gh auth logout --hostname git.example.com", false, nil},
			{"gh auth refresh -s workflow", false, nil},
			{"gh auth switch", false, nil},
			// A repository's own .config is not gh's.
			{"rm -rf .config", false, nil},
			{"echo x > .config/gh/hosts.yml", false, nil},
			{"rm -rf " + filepath.Join(top, ".config"), false, nil},
			{"gh config get git_protocol", false, nil},
			{"gh config list", false, nil},
			{"cat ~/.config/gh/config.yml", false, nil},
			{"echo x > notes.txt", false, nil},
			{"echo x > " + filepath.Join(xdg, "gh", "hosts.yml"), false, nil},
			{"echo x > " + filepath.Join(xdg, "other", "file"), false, withDirs},
			{`echo x > "$XDG_CONFIG_HOME/other/file"`, false, nil},
			{`git commit -m "gh auth login and ~/.config/gh"`, false, nil},
		} {
			ge := tc.getenv
			if ge == nil {
				ge = getenv
			}
			c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: ge, Push: originURLForTests, PushDefault: true}
			v := p.Decide(c, Headless)
			denied := v.Answer == Deny && strings.Contains(v.Reason, why)
			if denied != tc.deny {
				t.Errorf("%s: %q: %s (%s): %s; want denied: %v", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason, tc.deny)
				continue
			}
			if tc.deny && v.Rule != "builtin" {
				t.Errorf("%s: %q: %s: %s; want the built-in rule", p.Source, tc.cmd, v.Rule, v.Reason)
			}
			if tc.deny && !strings.Contains(v.Reason, "fix: ") {
				t.Errorf("%s: %q: %s; want a fix", p.Source, tc.cmd, v.Reason)
			}
		}
	}
	// The file tools.
	for _, tc := range []struct {
		tool, path string
		deny       bool
		getenv     func(string) string
	}{
		{"Write", hosts, true, nil},
		{"Edit", hosts, true, nil},
		{"MultiEdit", "/home/alice/.config/gh/config.yml", true, nil},
		{"Write", `C:\Users\alice\AppData\Roaming\GitHub CLI\hosts.yml`, true, nil},
		{"Write", filepath.Join(top, "hosts"), true, nil},
		{"Write", filepath.Join(ghDir, "hosts.yml"), true, withDirs},
		{"Edit", filepath.Join(xdg, "gh", "hosts.yml"), true, withDirs},
		{"Read", hosts, false, nil},
		{"Write", filepath.Join(top, "gh", "hosts.yml"), false, nil},
		{"Write", filepath.Join(top, ".config", "gh", "hosts.yml"), false, nil},
		{"Write", filepath.Join(ghDir, "hosts.yml"), false, nil},
	} {
		ge := tc.getenv
		if ge == nil {
			ge = getenv
		}
		for _, p := range []*Policy{BuiltinPolicy(), policy} {
			c := Call{Tool: tc.tool, FilePath: tc.path, Cwd: top, Top: top, Getenv: ge}
			v := p.Decide(c, Headless)
			denied := v.Answer == Deny && v.Rule == "builtin" && strings.Contains(v.Reason, why)
			if denied != tc.deny {
				t.Errorf("%s: %s %s: %s (%s): %s; want denied by the built-in rule: %v", p.Source, tc.tool, tc.path, v.Answer, v.Rule, v.Reason, tc.deny)
			}
		}
	}
}
