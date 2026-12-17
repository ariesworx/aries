package guard

import (
	"strings"
	"testing"
)

// env's assignments are read by name even when a value is not known
// before it runs (ar-rwejvgwq): `env NAME="$X" cmd` is denied by NAME's
// rule as `NAME="$X" cmd` is, under both policies. A value not known is
// still not read, and an expansion in front of the assignments may be an
// option of env, so both stay unreadable where no rule denies.
func TestDecideEnvUnknownValue(t *testing.T) {
	t.Parallel()
	top, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		// Each is denied by the rule that denies the same assignment in
		// front of the command.
		for _, tc := range []struct{ cmd, bare string }{
			{`env RSYNC_RSH="$X" rsync a h:b`, `RSYNC_RSH="$X" rsync a h:b`},
			{`env GIT_SSH_COMMAND="$X" git push`, `GIT_SSH_COMMAND="$X" git push`},
			{`env RSYNC_RSH=$X rsync a h:b`, `RSYNC_RSH=$X rsync a h:b`},
			{`env "RSYNC_RSH=$X" rsync a h:b`, `RSYNC_RSH="$X" rsync a h:b`},
			{`env RSYNC_RSH=ssh"$X" rsync a h:b`, `RSYNC_RSH=ssh"$X" rsync a h:b`},
			{`env RSYNC_RSH=$(which sh) rsync a h:b`, `RSYNC_RSH=$(which sh) rsync a h:b`},
			{`env -i RSYNC_RSH="$X" rsync a h:b`, `RSYNC_RSH="$X" rsync a h:b`},
			{`env -u HOME GIT_SSH_COMMAND="$X" git fetch`, `GIT_SSH_COMMAND="$X" git fetch`},
			{`env FOO=x GIT_SSH_COMMAND="$X" git push`, `GIT_SSH_COMMAND="$X" git push`},
			{`env FOO="$X" GIT_SSH_COMMAND=x git push`, `GIT_SSH_COMMAND=x git push`},
			{`env FOO="$X" RSYNC_RSH="$Y" rsync a h:b`, `RSYNC_RSH="$Y" rsync a h:b`},
			{`timeout 5 env GIT_SSH_COMMAND="$X" git push`, `GIT_SSH_COMMAND="$X" git push`},
			{`env env RSYNC_RSH="$X" rsync a h:b`, `RSYNC_RSH="$X" rsync a h:b`},
		} {
			want := p.Decide(bash(top, tc.bare), Headless)
			if want.Answer != Deny || want.Rule == "unreadable" {
				t.Errorf("%s: %q: %s (%s); the bare form is not denied by a rule", p.Source, tc.bare, want.Answer, want.Rule)
				continue
			}
			if v := p.Decide(bash(top, tc.cmd), Headless); v != want {
				t.Errorf("%s: %q: %s (%s): %s\nwant as %q: %s (%s): %s", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason,
					tc.bare, want.Answer, want.Rule, want.Reason)
			}
		}
		// Through xargs, whose replace string puts a line it reads there.
		for _, tc := range []struct{ cmd, says string }{
			{`xargs -I{} env RSYNC_RSH={} rsync src h:dst`, "rsync runs"},
			{`xargs -I{} env RSYNC_RSH=ssh{} rsync src h:dst`, "rsync runs"},
			{`xargs -I{} env GIT_SSH_COMMAND={} git push`, "GIT_SSH_COMMAND"},
			{`xargs -I % env FOO=% GIT_SSH_COMMAND=% git push`, "GIT_SSH_COMMAND"},
		} {
			v := p.Decide(bash(top, tc.cmd), Headless)
			if v.Answer != Deny || v.Rule != "builtin" || !strings.Contains(v.Reason, tc.says) {
				t.Errorf("%s: %q: %s (%s): %s; want denied by the rule on %s", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason, tc.says)
			}
		}
		// No rule on the name: the decision it had, no decision built in
		// and unreadable under a policy file.
		for _, cmd := range []string{
			`env FOO="$X" ls`,
			`env FOO=$X ls`,
			`xargs -I{} env FOO={} ls`,
			// An expansion in front of the assignments may be an option of
			// env (-S, -u NAME), and one in front of a name makes it
			// another name.
			`env "$X" RSYNC_RSH=ssh rsync a h:b`,
			`env $X GIT_SSH_COMMAND=x git push`,
			`env "$V"RSYNC_RSH=sh rsync a h:b`,
			`env ${V}GIT_SSH_COMMAND=x git push`,
		} {
			v := p.Decide(bash(top, cmd), Headless)
			switch {
			case p.Source == Builtin && v != (Verdict{}):
				t.Errorf("%s: %q: %s (%s): %s; want no decision", p.Source, cmd, v.Answer, v.Rule, v.Reason)
			case p.Source != Builtin && (v.Answer != Deny || v.Rule != "unreadable"):
				t.Errorf("%s: %q: %s (%s): %s; want unreadable", p.Source, cmd, v.Answer, v.Rule, v.Reason)
			}
		}
		// A value known is read as before; env with no command prints
		// the environment, whatever it sets.
		for _, tc := range []struct {
			cmd  string
			deny bool
		}{
			{`env FOO="$X"`, true},
			{`env FOO=x`, true},
			{`env RSYNC_RSH=sh rsync a h:b`, true},
			{`env GIT_SSH_COMMAND=x git push`, true},
			{`env RSYNC_RSH=ssh rsync a h:b`, false},
			{`env FOO=x ls`, false},
		} {
			v := p.Decide(bash(top, tc.cmd), Headless)
			if (v.Answer == Deny) != tc.deny || v.Rule == "unreadable" {
				t.Errorf("%s: %q: %s (%s): %s; want denied: %v", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason, tc.deny)
			}
		}
	}
}
