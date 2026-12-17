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
			// ssh's options that write a file: a control socket, a log,
			// and the known hosts it adds to.
			{"ssh -S ~/.ssh/cm-github -M -N git@github.com", true, "under `~/.ssh`"},
			{"ssh -o ControlPath=~/.ssh/cm git@github.com", true, "under `~/.ssh`"},
			{"ssh -oControlPath=~/.ssh/cm git@github.com", true, "under `~/.ssh`"},
			{`ssh -o "ControlPath ~/.ssh/cm" git@github.com`, true, "under `~/.ssh`"},
			{"ssh -o ControlPath ~/.ssh/cm git@github.com", true, "under `~/.ssh`"},
			{"ssh -o controlpath=%d/.ssh/cm git@github.com", true, "under `~/.ssh`"},
			{"ssh -o UserKnownHostsFile=/home/alice/.ssh/kh -o StrictHostKeyChecking=accept-new git@github.com", true, "under `~/.ssh`"},
			{"ssh -o 'UserKnownHostsFile /tmp/a ~/.ssh/kh' git@github.com", true, "under `~/.ssh`"},
			{"ssh -E ~/.ssh/config git@github.com", true, "under `~/.ssh`"},
			{"ssh -vE " + cfg + " git@github.com", true, "under `~/.ssh`"},
			{"ssh git@github.com -E ~/.ssh/config", true, "under `~/.ssh`"},
			{"scp -o ControlPath=~/.ssh/cm a git@github.com:b", true, "~/.ssh"}, // scp reads files: the secret rule's first
			{"sftp -oUserKnownHostsFile=~/.ssh/known_hosts git@github.com", true, "under `~/.ssh`"},
			{"ssh -o ControlPath=/tmp/cm git@github.com", false, ""},
			{"ssh -E /tmp/log git@github.com", false, ""},
			{"ssh -i ~/.ssh/id_x git@github.com", false, ""},
			{"ssh -o IdentityFile=~/.ssh/id_x git@github.com", false, ""},
			{"ssh -o GlobalKnownHostsFile=~/.ssh/kh git@github.com", false, ""},
			{"scp -S /usr/bin/ssh a git@github.com:b", false, ""},
			// ssh-keygen: -f under ~/.ssh, a file beside a key it signs,
			// and with no -f the modes that write its default files.
			{"ssh-keygen -t ed25519 -N '' -f ~/.ssh/id_new", true, "under `~/.ssh`"},
			{"ssh-keygen -N '' -f" + filepath.Join(home, ".ssh", "id_new"), true, "under `~/.ssh`"},
			{"ssh-keygen -R github.com -f ~/.ssh/known_hosts", true, "under `~/.ssh`"},
			{"ssh-keygen -s /tmp/ca -I id ~/.ssh/id_ed25519.pub", true, "under `~/.ssh`"},
			{"ssh-keygen -R github.com", true, "under `~/.ssh`"},
			{"ssh-keygen -H", true, "under `~/.ssh`"},
			{"ssh-keygen -p -N x", true, "under `~/.ssh`"},
			{"ssh-keygen -c -C x", true, "under `~/.ssh`"},
			{"ssh-keygen -t ed25519 -N ''", true, "under `~/.ssh`"},
			{"ssh-keygen", true, "under `~/.ssh`"},
			{"ssh-keygen -lf /tmp/id_ed25519", false, ""},
			{"ssh-keygen -l -f /tmp/id_ed25519.pub", false, ""},
			{"ssh-keygen -y -f /tmp/k", false, ""},
			{"ssh-keygen -R github.com -f /tmp/kh", false, ""},
			{"ssh-keygen -t ed25519 -N '' -f /tmp/k", false, ""},
			{"ssh-keygen -F github.com", false, ""},
			{"ssh-keygen -L -f /tmp/k-cert.pub", false, ""},
			{"ssh-keygen -Y verify -f /tmp/allowed -I alice -n file -s /tmp/x.sig", false, ""},
			{"ssh-add -l", false, ""},
			// The second review: scp's -O is a flag and -M takes a value;
			// a remote command's words are not ssh's options; -H with -F
			// only prints; ssh-keygen has no long options.
			{"scp -O -oUserKnownHostsFile=/home/alice/.ssh/kh a git@github.com:b", true, "under `~/.ssh`"},
			{"scp -3O -oControlPath=/home/alice/.ssh/cm a b", true, "under `~/.ssh`"},
			{"scp -M sftp -oControlPath=/home/alice/.ssh/cm a b", true, "under `~/.ssh`"},
			{"ssh git@github.com echo -S /home/alice/.ssh/x", false, ""},
			{"ssh -v git@github.com -E /home/alice/.ssh/log true", true, "under `~/.ssh`"},
			{"ssh-keygen -H -F github.com", false, ""},
			{"ssh-keygen --help", false, ""},
			// ar-2f3xnlr5: ssh-keygen's FIDO attestation, resident keys
			// written to the working directory, unix sockets of a
			// forward (the destination may be this machine), and a home
			// reached through $HOME/..
			{"ssh-keygen -t ed25519-sk -O write-attestation=/home/alice/.ssh/att -f /tmp/k", true, "under `~/.ssh`"},
			{"ssh-keygen -t ed25519-sk -Owrite-attestation=~/.ssh/att -f /tmp/k", true, "under `~/.ssh`"},
			{"ssh-keygen -t ed25519-sk -O WRITE-ATTESTATION=" + filepath.Join(home, ".ssh", "att") + " -f /tmp/k", true, "under `~/.ssh`"},
			{"ssh-keygen -t ed25519-sk -O write-attestation=keys/att -f /tmp/k", true, "under `~/.ssh`"},
			{"ssh-keygen -t ed25519-sk -O write-attestation=/tmp/att -f /tmp/k", false, ""},
			{"ssh-keygen -t ed25519-sk -O resident -O application=ssh:x -f /tmp/k", false, ""},
			{"cd ~/.ssh && ssh-keygen -K", true, "under `~/.ssh`"},
			{"cd " + filepath.Join(home, ".ssh") + " && ssh-keygen -K", true, "under `~/.ssh`"},
			{"ssh-keygen -K", false, ""},
			{"ssh -L /home/alice/.ssh/s:localhost:22 host", true, "under `~/.ssh`"},
			{"ssh -L ~/.ssh/s:/tmp/r host", true, "under `~/.ssh`"},
			{"ssh -NL" + filepath.Join(home, ".ssh", "s") + ":x:1 host", true, "under `~/.ssh`"},
			{"ssh -o LocalForward='/home/alice/.ssh/s localhost:22' host", true, "under `~/.ssh`"},
			{"ssh -oLocalForward='/home/alice/.ssh/s x:1' host", true, "under `~/.ssh`"},
			{`ssh -o 'Local"Forward"=/home/alice/.ssh/s x:1' host`, true, "under `~/.ssh`"},
			{`ssh -o 'Control"Path"=/home/alice/.ssh/cm' host`, true, "under `~/.ssh`"},
			{`ssh -o '"UserKnownHostsFile" /home/alice/.ssh/kh' host`, true, "under `~/.ssh`"},
			{`ssh -o "\"ControlPath\"=/home/alice/.ssh/cm" host`, true, "under `~/.ssh`"},
			// Keywords as ssh's strdelim splits them.
			{`ssh -o '=ControlPath ~/.ssh/cm' host`, true, "under `~/.ssh`"},
			{`ssh -o '"ControlPath"/home/alice/.ssh/cm' host`, true, "under `~/.ssh`"},
			{`ssh -o $'UserKnownHostsFile\n/home/alice/.ssh/kh' host`, true, "under `~/.ssh`"},
			{`ssh -o '=LocalForward /home/alice/.ssh/s h:1' host`, true, "under `~/.ssh`"},
			// The target of -L, and both sides of -R, are connected to,
			// not made here.
			{"ssh -L8080:/home/alice/.ssh/agent host", false, ""},
			{"ssh -R /home/alice/.ssh/s:localhost:22 localhost", false, ""},
			{"ssh -o 'RemoteForward /tmp/r ~/.ssh/s' host", false, ""},
			{"ssh -L 8080:localhost:80 host", false, ""},
			{"ssh -R 2222:localhost:22 host", false, ""},
			{"ssh -L /tmp/s:localhost:22 host", false, ""},
			{"ssh -L [::1]:8080:localhost:80 host", false, ""},
			{"ssh -o 'LocalForward 8080 localhost:80' host", false, ""},
			// ar-z3bkbpvg: ssh expands %-tokens, ${VAR} and, in an -o
			// value, quotes inside a word before it uses a path.
			{"ssh -l ssh -o 'ControlPath=%d/.%r/cm' -o ControlMaster=yes host", true, "under `~/.ssh`"},
			{"ssh -l ssh -S '%d/.%r/cm' -M host", true, "under `~/.ssh`"},
			{"ssh -l ssh -o 'UserKnownHostsFile=%d/.%r/authorized_keys' -o StrictHostKeyChecking=accept-new host", true, "under `~/.ssh`"},
			{"X=.ssh ssh -o 'UserKnownHostsFile=~/${X}/authorized_keys' host", true, "under `~/.ssh`"},
			{`ssh -o 'UserKnownHostsFile=~/.s"s"h/kh' host`, true, "under `~/.ssh`"},
			{`ssh -o 'ControlPath="~/.s"sh/cm' host`, true, "under `~/.ssh`"},
			{"ssh -l ssh -L '%d/.%r/s:h:1' host", true, "under `~/.ssh`"},
			{`ssh -o 'LocalForward ~/.s"s"h/s h:1' host`, true, "under `~/.ssh`"},
			// argv_split keeps a backslash before another letter, and
			// a forward's parse_fwd_field then removes every one.
			{`ssh -o 'UserKnownHostsFile ~/.s\sh/kh' host`, false, ""},
			{`ssh -o 'LocalForward ~/.s\sh/s h:1' host`, true, "under `~/.ssh`"},
			{`ssh -L '~/.s\sh/s:h:1' host`, true, "under `~/.ssh`"},
			{`ssh -L '/tmp/a\:b/.ssh/s:h:1' host`, true, "under `~/.ssh`"},
			{"ssh -l ssh -L '[%d/.%r/s]:h:1' host", true, "under `~/.ssh`"},
			{"ssh -L '[/tmp/s]:h:1' host", false, ""},
			// dollar_expand runs over a forward's whole spec.
			{"ssh -L '${X}:h:1' host", true, "under `~/.ssh`"},
			{"ssh -o 'LocalForward ${X}/s h:1' host", true, "under `~/.ssh`"},
			{"ssh -L '8080:${X}:80' host", false, ""},
			// -O talks to a running master and makes no socket.
			{"ssh -O exit -o ControlPath=~/.ssh/cm-%C host", false, ""},
			{"ssh -S ~/.ssh/cm-%C -O check host", false, ""},
			{"ssh -o ControlPath=~/.ssh/cm-%C -o ControlMaster=yes host", true, "under `~/.ssh`"},
			{`ssh -o 'UserKnownHostsFile /tmp/kh ~/.s\"s\"h/kh' host`, false, ""},
			{"ssh -o User=.ssh -o 'ControlPath=%d/%r/cm' host", true, "under `~/.ssh`"},
			{"ssh -o 'ControlPath=%d/%r/cm' .ssh@host", true, "under `~/.ssh`"},
			{"ssh -o 'ControlPath=%d/%r/cm' host", true, "under `~/.ssh`"}, // %r from the configuration
			{"ssh -o 'ControlPath=/tmp/x/.%h' host", true, "under `~/.ssh`"},
			{"ssh -o 'ControlPath=%d/.%u/cm' host", true, "under `~/.ssh`"},
			{"ssh -o ControlPath=keys/cm-%C host", true, "under `~/.ssh`"},
			{`ssh -o "ControlPath=%d/.%r/$X" host`, true, "under `~/.ssh`"},
			{"ssh -o 'ControlPath=${XDG_RUNTIME_DIR}/cm-%C' host", true, "under `~/.ssh`"},
			{"ssh -o ControlPath=/tmp/cm-%C host", false, ""},
			{"ssh -S /tmp/ssh-%r@%h:%p host", false, ""},
			{"ssh -o 'ControlPath=~/.cache/cm-%C' host", false, ""},
			{"ssh -o 'ControlPath=/tmp/%r/%h/cm' host", false, ""},
			{"ssh -l cm -o 'ControlPath=%d/.%r/cm' host", false, ""},
			{"ssh -o ControlPath=/tmp/100%%-%C host", false, ""},
			{"ssh -o UserKnownHostsFile=/tmp/kh-%h host", false, ""},
			{"ssh -L '/tmp/s-%C:h:1' host", false, ""},
			{`rm -rf "$HOME/../alice"`, true, "holds `~/.ssh`"},
			{`rm -rf "$HOME/../.."`, true, "holds `~/.ssh`"},
			{`rm -rf "$HOME/tmp/.."`, true, "holds `~/.ssh`"},
			{"rm -rf ${HOME}/../bob/", true, "holds `~/.ssh`"},
			{`mv "$HOME/../bob" /tmp/b`, true, "holds `~/.ssh`"},
			{`rm -rf "$HOME/../alice/tmp"`, false, ""},
			{`rm -rf "$HOME/tmp/../build"`, false, ""},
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
			denied := v.Answer == Deny && (strings.Contains(v.Reason, "under `~/.ssh`") ||
				strings.Contains(v.Reason, "holds `~/.ssh`") || tc.why != "" && strings.Contains(v.Reason, tc.why))
			if denied != tc.deny {
				t.Errorf("%s: %q: %s (%s): %s; want denied: %v", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason, tc.deny)
				continue
			}
			if tc.deny && (v.Rule != "builtin" || !strings.Contains(v.Reason, tc.why)) {
				t.Errorf("%s: %q: %s: %s; want the built-in rule, naming %q", p.Source, tc.cmd, v.Rule, v.Reason, tc.why)
			}
		}
	}
	// The reason a path ssh expands is denied with, in full.
	for _, tc := range []struct{ cmd, reason string }{
		{"ssh -o 'ControlPath=/tmp/x/.%h' host", "aries guard: a path whose %-tokens ssh expands, which may name a file under `~/.ssh`, is not allowed here (built in)."},
		{"ssh -o 'ControlPath=${XDG_RUNTIME_DIR}/cm' host", "aries guard: a path ssh expands from its environment (${…}), which may name a file under `~/.ssh`, is not allowed here (built in)."},
		{"ssh -o 'ControlPath=~/.ssh/cm-%r@%h:%p' host", "aries guard: writing a file under `~/.ssh` is not allowed here (built in)."},
	} {
		c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
		v := BuiltinPolicy().Decide(c, Headless)
		if v.Answer != Deny || !strings.HasPrefix(v.Reason, tc.reason+"\n") {
			t.Errorf("%q: %s: %q; want the reason %q", tc.cmd, v.Answer, v.Reason, tc.reason)
		}
	}
	// A file ssh or ssh-keygen writes that is not known before it runs
	// is unreadable under a policy file, as any other write is; a file
	// ssh-keygen only reads is not.
	for _, tc := range []struct {
		cmd        string
		unreadable bool
	}{
		{"ssh -o ControlPath=$CP git@github.com", true},
		{`ssh -E "$LOG" git@github.com`, true},
		{`ssh-keygen -f "$K" -t ed25519 -N ''`, true},
		{`ssh-keygen -lf "$pub"`, false},
		{`ssh-keygen -y -P '' -f "$tmp"`, false},
	} {
		c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
		v := policy.Decide(c, Headless)
		if got := v.Answer == Deny && v.Rule == "unreadable"; got != tc.unreadable {
			t.Errorf("%q: %s (%s): %s; want unreadable: %v", tc.cmd, v.Answer, v.Rule, v.Reason, tc.unreadable)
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
