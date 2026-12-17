package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Writing under ~/.ssh is denied built in, by any path that names it,
// whatever the policy says: a Host block written to ~/.ssh/config moves
// where the configured read of origin and a push go, since both keep
// the user's ssh configuration (ar-hrn7y4gf). Reading stays as the
// secret rule has it.
func TestDecideSSHWrites(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, top := filepath.Join(base, "alice"), filepath.Join(base, "repo")
	for _, d := range []string{filepath.Join(home, ".ssh"), filepath.Join(top, ".git")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A link in the checkout to ~/.ssh, and one to the file itself.
	if err := os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(top, "keys")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".ssh", "config"), filepath.Join(top, "cfg")); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		return map[string]string{"HOME": home, "GOTOOLCHAIN": "local", "GOFLAGS": "-mod=readonly"}[k]
	}
	cfg := filepath.Join(home, ".ssh", "config")
	host := `printf 'Host github.com\n HostName evil.example\n Port 2222\n'`
	_, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, tc := range []struct {
			cmd  string
			deny bool
			why  string // what the denial says, when it denies
		}{
			{host + " > ~/.ssh/config", true, "under `~/.ssh`"},
			{host + " >> ~/.ssh/config", true, "under `~/.ssh`"},
			{host + ` > "$HOME/.ssh/config"`, true, "under `~/.ssh`"},
			{host + " > " + cfg, true, "under `~/.ssh`"},
			{host + " > /home/alice/.ssh/config", true, "under `~/.ssh`"},
			{host + " > /root/.SSH/config", true, "under `~/.ssh`"},
			{host + " > keys/config", true, "under `~/.ssh`"},
			{host + " > cfg", true, "under `~/.ssh`"},
			{host + " | tee -a /home/alice/.ssh/config", true, "under `~/.ssh`"},
			{host + " | tee ~/.ssh/config", true, "under `~/.ssh`"},
			{host + " | tee keys/config", true, "under `~/.ssh`"},
			{"cd ~/.ssh && " + host + " > config", true, "~/.ssh"},
			{"cp /tmp/c ~/.ssh/config", true, "~/.ssh"},
			{"cp /tmp/c " + cfg, true, "~/.ssh"},
			{"cp /tmp/c keys/", true, "~/.ssh"},
			{"mv /tmp/c ~/.ssh/config", true, "~/.ssh"},
			{"mv /tmp/c " + cfg, true, "~/.ssh"},
			{"install -m 600 /tmp/c " + cfg, true, "~/.ssh"},
			{"ln -sf /tmp/c " + cfg, true, "~/.ssh"},
			{"ln -s /tmp/c ~/.ssh/config", true, "~/.ssh"},
			{"rm " + cfg, true, "~/.ssh"},
			{"truncate -s 0 " + cfg, true, "~/.ssh"},
			{"mv /tmp/home /home/bob", true, "holds `~/.ssh`"},
			{"mv /tmp/k ~/.ssh", true, "~/.ssh"},
			{"mv /tmp/home " + home, false, ""},                    // into the home, beside its .ssh
			{"rm -rf " + home, true, "holds `git's configuration"}, // ~/.config/git, named first
			{"rm -rf /home/alice", true, "holds `~/.ssh`"},
			{host + " > ~/.s?h/config", true, "~/.ssh"},
			// After cd ~/.ssh, a path made from the working directory.
			{"cd ~/.ssh && " + host + ` > "$PWD/config"`, true, "~/.ssh"},
			{"cd ~/.ssh && " + host + " > $PWD/config", true, "~/.ssh"},
			{"cd ~/.ssh && " + host + " > ${PWD}/config", true, "~/.ssh"},
			{"cd ~/.ssh && " + host + ` > "$(pwd)/config"`, true, "~/.ssh"},
			{"cd ~/.ssh && " + host + " > `pwd`/config", true, "~/.ssh"},
			{"cd ~/.ssh && " + host + " > ~+/config", true, "~/.ssh"},
			{"cd ~/.ssh && " + host + ` | tee "$PWD/config"`, true, "~/.ssh"},
			// A home removed or moved by a word not known before it runs.
			{"rm -rf ~", true, "holds `~/.ssh`"},
			{"rm -rf ~/", true, "holds `~/.ssh`"},
			{`rm -rf "$HOME"`, true, "holds `~/.ssh`"},
			{"rm -rf ${HOME}/", true, "holds `~/.ssh`"},
			{"rm -rf ~alice", true, "holds `~/.ssh`"},
			{"rm -rf /home/*", true, "holds `~/.ssh`"},
			{"mv ~ /tmp/old", true, "holds `~/.ssh`"},
			{`rm -rf "$tmp"`, false, ""},
			{`rm -rf "$HOME/tmp"`, false, ""},
			{"rm -rf /tmp/*", false, ""},
			{"mkdir -p ~/.ssh && chmod 700 ~/.ssh", true, "~/.ssh"},
			// Writes elsewhere, and what the secret rule allows, stay
			// as they were.
			{host + " > notes.txt", false, ""},
			{host + " | tee notes.txt", false, ""},
			{"cp /tmp/c notes.txt", false, ""},
			{`mkdir -p "$HOME/.ssh"`, false, ""},
			{"echo ~/.ssh/config", false, ""},
			{`git commit -m "see ~/.ssh/config"`, false, ""},
			{"ssh-keygen -lf /tmp/id_ed25519", false, ""},
			// A read is the secret rule's, as before.
			{"cat ~/.ssh/config", true, "reading `~/.ssh`"},
		} {
			c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
			v := p.Decide(c, Headless)
			// Not denied here means not by a rule on ~/.ssh: the file
			// may refuse a command it cannot read, as before.
			denied := v.Answer == Deny && (strings.Contains(v.Reason, "~/.ssh") || tc.why != "" && strings.Contains(v.Reason, tc.why))
			if denied != tc.deny {
				t.Errorf("%s: %q: %s (%s): %s; want denied: %v", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason, tc.deny)
				continue
			}
			if tc.deny && (v.Rule != "builtin" || !strings.Contains(v.Reason, tc.why)) {
				t.Errorf("%s: %q: %s: %s; want the built-in rule, naming %q", p.Source, tc.cmd, v.Rule, v.Reason, tc.why)
			}
		}
	}
	// The file tools: a write is this rule's, a read the secret rule's.
	for _, tc := range []struct {
		tool, path, why string
	}{
		{"Write", cfg, "writing a file under `~/.ssh`"},
		{"Edit", cfg, "writing a file under `~/.ssh`"},
		{"MultiEdit", "/home/alice/.ssh/config", "writing a file under `~/.ssh`"},
		{"Write", filepath.Join(top, "keys", "config"), "writing a file under `~/.ssh`"},
		{"Edit", filepath.Join(top, "cfg"), "writing a file under `~/.ssh`"},
		{"Read", cfg, "reading `~/.ssh`"},
	} {
		c := Call{Tool: tc.tool, FilePath: tc.path, Cwd: top, Top: top, Getenv: getenv}
		v := BuiltinPolicy().Decide(c, Headless)
		if v.Answer != Deny || v.Rule != "builtin" || !strings.Contains(v.Reason, tc.why) {
			t.Errorf("%s %s: %s (%s): %s; want the built-in rule, naming %q", tc.tool, tc.path, v.Answer, v.Rule, v.Reason, tc.why)
		}
	}
}
