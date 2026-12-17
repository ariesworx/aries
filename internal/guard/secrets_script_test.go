package guard

import (
	"strings"
	"testing"
)

// A shell run on a file prints its lines in "command not found" errors,
// and source and . run it in the shell: both read the file. Their
// script operand under ~/.ssh, by path or after a cd into it, is the
// secret rule's denial, with or without a policy file, in either mode.
func TestDecideDeniesSecretScriptOperand(t *testing.T) {
	t.Parallel()
	top, file := repo(t)
	cmds := []string{
		"source ~/.ssh/config",
		". ~/.ssh/config",
		"source -- ~/.ssh/config",
		`source "$HOME/.ssh/config"`,
		"source /home/alice/.ssh/config",
		"source ~/.ssh/config arg",
		"command source ~/.ssh/config",
		"bash ~/.ssh/id_ed25519",
		"sh ~/.ssh/id_ed25519",
		"zsh ~/.ssh/id_ed25519",
		"dash ~/.ssh/id_ed25519",
		"ksh ~/.ssh/id_ed25519",
		"ash ~/.ssh/id_ed25519",
		"/bin/bash ~/.ssh/id_ed25519",
		`bash "$HOME/.ssh/id_ed25519"`,
		"bash ~/.ssh/id_ed25519 arg",
		"bash -x ~/.ssh/id_ed25519",
		"bash --norc ~/.ssh/id_ed25519",
		"bash --noprofile --norc ~/.ssh/id_ed25519",
		"sh -e ~/.ssh/id_ed25519",
		"sh -eu ~/.ssh/id_ed25519",
		"bash -o posix ~/.ssh/id_ed25519",
		"bash +o posix ~/.ssh/id_ed25519",
		"bash -- ~/.ssh/id_ed25519",
		// -i with an operand runs the operand as a script.
		"bash -i ~/.ssh/id_ed25519",
		"dash -i ~/.ssh/id_ed25519",
		"bash - ~/.ssh/id_ed25519",
		"bash --rcfile ~/.ssh/config -i",
		"bash --init-file ~/.ssh/config",
		"env bash ~/.ssh/id_ed25519",
		"env -i sh -e ~/.ssh/id_ed25519",
		"timeout 5 bash ~/.ssh/id_ed25519",
		"nohup sh ~/.ssh/id_ed25519",
		// After cd ~/.ssh: a relative path, and one made from the
		// working directory.
		"cd ~/.ssh && source config",
		"cd ~/.ssh && . config",
		"cd ~/.ssh && . ./config",
		"cd ~/.ssh && bash config",
		"cd ~/.ssh && sh -e id_ed25519",
		"cd ~/.ssh && bash -o posix id_ed25519",
		"cd ~/.ssh && bash -i id_ed25519",
		"cd ~/.ssh && env bash id_ed25519",
		"cd ~/.ssh && timeout 5 sh id_ed25519",
		`cd ~/.ssh && source "$PWD/x"`,
		`cd ~/.ssh && bash "$PWD/id_ed25519"`,
		"cd ~/.ssh && bash ~+/id_ed25519",
		"cd ~/.ssh && . ~+/config",
		"pushd ~/.ssh && source config",
	}
	// xargs into a shell was denied before, as a read of ~/.ssh that
	// cannot be ruled out; it still is.
	cmds = append(cmds,
		"echo x | xargs bash ~/.ssh/id_ed25519",
		"xargs -0 sh -e ~/.ssh/id_ed25519 < /dev/null",
		"cd ~/.ssh && echo x | xargs bash config",
		"cd ~/.ssh && xargs -0 sh -e id_ed25519 < /dev/null",
	)
	for _, cmd := range cmds {
		for _, p := range []*Policy{BuiltinPolicy(), file} {
			for _, m := range []Mode{Desktop, Headless} {
				v := p.Decide(bash(top, cmd), m)
				if v.Answer != Deny || v.Rule != "builtin" {
					t.Errorf("%s, %s: %q: %s (%s): %s; want deny (builtin)", p.Source, m, cmd, v.Answer, v.Rule, v.Reason)
					continue
				}
				if !strings.Contains(v.Reason, "the session's key stays in the environment") {
					t.Errorf("%s, %s: %q: not the secret rule: %q", p.Source, m, cmd, v.Reason)
				}
				checkReason(t, cmd, v.Reason)
			}
		}
	}
}

// A shell's -c string, standard input, and a script elsewhere are not
// reads of ~/.ssh: they keep the decision they had, which is never the
// secret rule's.
func TestDecideAllowsScriptOperandElsewhere(t *testing.T) {
	t.Parallel()
	top, file := repo(t)
	for _, cmd := range []string{
		"bash -c 'echo hi'",
		"sh -c 'echo hi' ~/.ssh/id_ed25519",
		"bash -s ~/.ssh/id_ed25519",
		"bash script.sh",
		"sh scripts/gate.sh --quick",
		"bash -x script.sh",
		"source .venv/bin/activate",
		". ./env.sh",
		"cd /tmp && bash config",
		"cd /tmp && source config",
		`cd /tmp && source "$PWD/x"`,
		"echo ~/.ssh/config",
	} {
		for _, p := range []*Policy{BuiltinPolicy(), file} {
			for _, m := range []Mode{Desktop, Headless} {
				// source and . stay unreadable, which headless denies:
				// only the secret rule's denial is wrong here.
				if v := p.Decide(bash(top, cmd), m); v.Answer == Deny && strings.Contains(v.Reason, "the session's key stays in the environment") {
					t.Errorf("%s, %s: %q: %s (%s): %s; want no denial by the secret rule", p.Source, m, cmd, v.Answer, v.Rule, v.Reason)
				}
			}
		}
	}
}
