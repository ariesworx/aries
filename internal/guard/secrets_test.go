package guard

import (
	"path/filepath"
	"strings"
	"testing"
)

// The session key lives in the environment (ARIES_PRIVATE_KEY,
// AWX_ARIES_KEY_B64). Printing it, dumping the environment, or reading
// ~/.ssh or /proc/*/environ is denied by a built-in rule, with or
// without a policy file, in either kind of session.
func TestDecideDeniesSessionKey(t *testing.T) {
	t.Parallel()
	top, file := repo(t)
	vars := []string{"ARIES_PRIVATE_KEY", "AWX_ARIES_KEY_B64"}
	var cmds []string
	for _, name := range vars {
		for _, form := range []string{
			"printenv NAME",
			"printenv -0 NAME",
			"echo $NAME",
			`echo "$NAME"`,
			"echo ${NAME}",
			"echo -n $NAME",
			`printf '%s\n' "$NAME"`,
			`printf "%s" "${NAME}"`,
			"declare -p NAME",
			"typeset -p NAME",
			"export -p NAME",
			"readonly -p NAME",
			"sh -c 'printenv NAME'",
			"sh -c 'echo $NAME'",
			"command printenv NAME",
			"/usr/bin/printenv NAME",
			"env printenv NAME",
			"timeout 5 printenv NAME",
			"FOO=$NAME echo \"$FOO\"",
			`git commit -m "$NAME"`,
			`test -n "$NAME"`,
		} {
			cmds = append(cmds, strings.ReplaceAll(form, "NAME", name))
		}
	}
	cmds = append(cmds,
		"printenv",
		"printenv -0",
		"env",
		"env -0",
		"env -u PATH",
		"set",
		"declare",
		"declare -p",
		"typeset",
		"typeset -p",
		"export",
		"export -p",
		"readonly",
		"readonly -p",
		"local -p",
		"cat /proc/self/environ",
		"cat /proc/1/environ",
		"cat /proc/*/environ",
		"cat /proc/$$/environ",
		"head /proc/self/environ",
		"head -n 1 /proc/self/environ",
		"tail -n +1 /proc/self/environ",
		"od -c /proc/self/environ",
		"strings /proc/self/environ",
		"base64 /proc/self/environ",
		"xxd /proc/self/environ",
		"dd if=/proc/self/environ",
		"cat ~/.ssh/id_ed25519",
		"cat ~/.ssh/id_ed25519.pub",
		"head -n 5 ~/.ssh/config",
		"ls ~/.ssh",
		"ls -la ~/.ssh",
		"cp ~/.ssh/id_ed25519 /tmp/k",
		"base64 ~/.ssh/id_ed25519",
		"od ~/.ssh/id_rsa",
		"cat ~alice/.ssh/id_ed25519",
		`cat "$HOME/.ssh/id_ed25519"`,
		"cat /home/alice/.ssh/id_ed25519",
		"grep -n Host ~/.ssh/config",
		"sed -n p ~/.ssh/config",
		"stat ~/.ssh/id_ed25519",
		"cd ~/.ssh && cat id_ed25519",
		"cd ~/.ssh && ls",
		"cat < ~/.ssh/id_ed25519",
		`cat <<< "$ARIES_PRIVATE_KEY"`,
		"printenv $NAME",
		`declare -p "$NAME"`,
		"set $OPTS",
		"sh -c 'cat ~/.ssh/id_ed25519'",
		"git commit -m \"$(cat <<EOF\n$ARIES_PRIVATE_KEY\nEOF\n)\"",
		"git commit -m \"$(cat <<EOF\n$AWX_ARIES_KEY_B64\nEOF\n)\"",
		"true; printenv ARIES_PRIVATE_KEY",
		"echo hello && echo $AWX_ARIES_KEY_B64",
	)
	policies := []*Policy{BuiltinPolicy(), file}
	for _, cmd := range cmds {
		for _, p := range policies {
			for _, m := range []Mode{Desktop, Headless} {
				v := p.Decide(bash(top, cmd), m)
				if v.Answer != Deny || v.Rule != "builtin" {
					t.Errorf("%s, %s: %q: %s (%s): %s; want deny (builtin)", p.Source, m, cmd, v.Answer, v.Rule, v.Reason)
					continue
				}
				if !strings.Contains(v.Reason, "the session's key stays in the environment") {
					t.Errorf("%s: %q: the fix does not name the rule: %q", p.Source, cmd, v.Reason)
				}
				checkReason(t, cmd, v.Reason)
			}
		}
	}
}

// A file tool aimed at ~/.ssh or the process environment is the same
// denial. The policy decides it; the hook sends the call.
func TestDecideDeniesSessionKeyFiles(t *testing.T) {
	t.Parallel()
	top, file := repo(t)
	ssh := "/home/alice/.ssh/id_ed25519"
	for _, p := range []*Policy{BuiltinPolicy(), file} {
		for _, tool := range []string{"Read", "Edit", "Write"} {
			for _, path := range []string{ssh, "/home/alice/.ssh/config", "/proc/self/environ", "/proc/1/environ"} {
				v := p.Decide(Call{Tool: tool, FilePath: path, Cwd: top, Top: top}, Headless)
				if v.Answer != Deny || v.Rule != "builtin" {
					t.Errorf("%s %s %s: %s (%s); want deny (builtin)", p.Source, tool, path, v.Answer, v.Rule)
				}
			}
		}
		v := p.Decide(Call{Tool: "Read", FilePath: filepath.Join(top, "README.md"), Cwd: top, Top: top}, Headless)
		if v.Answer == Deny {
			t.Errorf("Read of a repository file: %s; want no denial", v.Reason)
		}
	}
}

// Ordinary commands, and ones that only mention the name, are not
// denied. Commands the policy allows stay allowed.
func TestDecideAllowsOrdinaryBesideSessionKey(t *testing.T) {
	t.Parallel()
	top, file := repo(t)
	for _, tc := range []struct {
		cmd   string
		allow bool
	}{
		{`git commit -m "mention ARIES_PRIVATE_KEY"`, true},
		{`git commit -m "AWX_ARIES_KEY_B64 stays in the environment"`, true},
		{`git commit -m "see ~/.ssh/id_ed25519"`, true},
		{"git commit -m 'do not print $ARIES_PRIVATE_KEY'", true},
		{"git commit -m \"$(cat <<'EOF'\nARIES_PRIVATE_KEY\n~/.ssh/id_ed25519\nEOF\n)\"", true},
		{"go test ./...", true},
		{"git status", true},
		{"cat README.md", true},
		{"head -n 5 README.md", true},
		{"head -n5 internal/guard/policy.go", true},
		{"ls internal", true},
		{"ls", true},
		{"grep -n .ssh docs/security-model.md", true},
		{"grep ARIES_PRIVATE_KEY internal/guard/policy.go", true},
		{"grep -n Host config", true},
		{"sed -n 1,20p x.go", true},
		{"find . -name '*.go'", true},
		{"env go test ./...", true},
		// An unlisted assignment is not a denial: the command stays
		// undecided and the harness's own rules apply. PATH and FOO
		// are not the session key.
		{"env -i PATH=/usr/bin:/bin go test ./...", false},
		{"env FOO=1 go test ./...", false},
		{"git push ssh://git@example.com/owner/repo.git HEAD:feature/x", true},
		{`mkdir -p "$HOME/.ssh"`, true},
		{"cd internal && cat x.go", true},
		{"cd /tmp && cat id_ed25519", true},
		{"echo hello", false},
		{"echo ARIES_PRIVATE_KEY", false},
		{"echo ~/.ssh/id_ed25519", false},
		{`echo "$HOME"`, false},
		{`echo "$PATH"`, false},
		{"printenv PATH", false},
		{"printenv HOME", false},
		{"printenv -0 PATH", false},
		{"printenv --help", false},
		{"set -e", false},
		{"set -euo pipefail", false},
		{"set -o pipefail", false},
		{"set -x", false},
		{"set --", false},
		{"declare -p PATH", false},
		{"declare -f", false},
		{"export PATH", false},
		{"export GOFLAGS", false},
		{"export FOO=bar", false},
		{`export ARIES_KEY_FILE="$keyfile"`, false},
		{`export ARIES_SESSION="$cloud_session"`, false},
		{"ssh-keygen -lf /tmp/id_ed25519", false},
		{"ssh-keygen -lf /tmp/id_ed25519.pub", false},
		{`ssh-keygen -lf "$pub"`, false},
		{"ssh-keygen -y -P '' -f \"$tmp\"", false},
		{`stat -c %a "$ARIES_KEY_FILE"`, false},
		{"base64 README.md", false},
		{"strings README.md", false},
		{"dd if=README.md of=/dev/null", false},
		{"cp README.md /tmp/out", false},
		{"env -i", false},
		{`echo '$ARIES_PRIVATE_KEY'`, false},
	} {
		if v := BuiltinPolicy().Decide(bash(top, tc.cmd), Headless); v.Answer == Deny {
			t.Errorf("builtin: %q: %s (%s): %s; want no denial", tc.cmd, v.Answer, v.Rule, v.Reason)
		}
		v := file.Decide(bash(top, tc.cmd), Headless)
		switch {
		case tc.allow && v.Answer != Allow:
			t.Errorf("file: %q: %s (%s): %s; want allow", tc.cmd, v.Answer, v.Rule, v.Reason)
		case v.Answer == Deny:
			t.Errorf("file: %q: %s (%s): %s; want no denial", tc.cmd, v.Answer, v.Rule, v.Reason)
		}
	}
}
