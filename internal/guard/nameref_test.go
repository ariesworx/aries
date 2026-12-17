package guard

import (
	"strings"
	"testing"
)

// paramDefault reads ${…} as a default assignment only for := and =.
func TestParamDefault(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		inner, name, value string
		ok, known          bool
	}{
		{"X:=v", "X", "v", true, true},
		{"X=v", "X", "v", true, true},
		{"X:=", "X", "", true, true},
		{"X[0]:=v", "X", "v", true, true},
		{"X:=~/v", "X", "~/v", true, false},
		{"X:-v", "", "", false, false},
		{"X-v", "", "", false, false},
		{"X:+v", "", "", false, false},
		{"X", "", "", false, false},
		{"#X", "", "", false, false},
		{"!X:=v", "", "", false, false},
		{"X[0:=v", "", "", false, false},
	} {
		a, ok := paramDefault(tc.inner)
		if ok != tc.ok || ok && (a.Name != tc.name || a.Value.Text != tc.value || a.Value.Known != tc.known) {
			t.Errorf("paramDefault(%q) = %+v, %v; want %s=%q (known %v), %v", tc.inner, a, ok, tc.name, tc.value, tc.known, tc.ok)
		}
	}
}

// A default-assignment expansion, ${NAME:=word} or ${NAME=word}, sets
// NAME, which set -a exports; and a nameref (declare, typeset or local
// -n) sets the variable it names (ar-pqrdkmvz). Both are held to the
// rule of the variable they set, under both policies; a nameref whose
// variable is not known is denied as uncertain. (A here-document that
// holds ${…} is not read at all.)
func TestDecideDefaultsAndNamerefs(t *testing.T) {
	t.Parallel()
	top, policy := repo(t)
	const (
		rsync    = "rsync runs"
		gitProg  = "names a program git runs"
		identity = "the git identity is the session's"
		nameref  = "a nameref (declare, typeset or local -n)"
	)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, tc := range []struct {
			cmd       string
			rule      string // a part of the denial's fix; "" when allowed
			uncertain bool
		}{
			// The issue's two.
			{`set -a; : ${RSYNC_RSH:=sh}; rsync a h:b`, rsync, false},
			{`declare -n r=RSYNC_RSH; export r=sh; rsync a h:b`, rsync, false},
			// Default assignments, wherever the expansion stands.
			{`: ${RSYNC_RSH=sh}; rsync a h:b`, rsync, false},
			{`: "${RSYNC_RSH:=sh}"; rsync a h:b`, rsync, false},
			{`x=${RSYNC_RSH:=sh} rsync a h:b`, rsync, false},
			{`echo "a${RSYNC_RSH:=sh}b"`, rsync, false},
			{`: ${RSYNC_CONNECT_PROG:=x}`, rsync, false},
			{`set -o allexport; : ${GIT_SSH_COMMAND:=sh}; git fetch`, gitProg, false},
			{`: ${GIT_SSH:=/tmp/x}`, gitProg, false},
			{`: ${GIT_COMMITTER_NAME:=bob}`, identity, false},
			{`: ${GIT_COMMITTER_EMAIL=bob@example.com}`, identity, false},
			{`: ${GIT_CONFIG_COUNT:=1}`, "git configuration in a variable", false},
			{`: ${GIT_SSH_COMMAND[0]:=sh}`, gitProg, false},
			// A value not known before it runs.
			{`: ${RSYNC_RSH:=~/bin/sh}`, rsync, true},
			// Namerefs, by each builtin and each way of setting.
			{`typeset -n r=GIT_SSH_COMMAND; r=sh git fetch`, gitProg, false},
			{`local -n r=RSYNC_CONNECT_PROG; r=x`, rsync, false},
			{`declare -n r=GIT_COMMITTER_EMAIL; r=bob@example.com`, identity, false},
			{`declare -n r=GIT_AUTHOR_EMAIL; r=bob@example.com`, "", false},
			{`declare -rn r=RSYNC_RSH; declare r=sh`, rsync, false},
			{`declare -n r=RSYNC_RSH; read r`, rsync, true},
			{`declare -n r=RSYNC_RSH; printf -v r sh`, rsync, true},
			{`declare -n r=RSYNC_RSH; for r in sh; do rsync a h:b; done`, rsync, true},
			{`declare -n r=RSYNC_RSH; export r+=x`, rsync, true},
			{`declare -n r=RSYNC_RSH; : ${r:=sh}`, rsync, false},
			{`declare -n a=b b=RSYNC_RSH; a=sh`, rsync, false},
			{`declare -n r='GIT_SSH_COMMAND'; export r='sh -c x'`, gitProg, false},
			{`builtin declare -n r=GIT_PAGER; r=less`, gitProg, false},
			// A nameref's variable not known; an indirect default is a
			// variable another names, which the secrets rule denies.
			{`declare -n r="$1"; r=sh`, nameref, true},
			{`declare -n r; r=RSYNC_RSH; r=sh`, nameref, true},
			{`declare -n "$x"=y`, nameref, true},
			// A flag word not known may be -n, or -p, which prints the
			// environment: the secrets rule denies it first.
			{`declare "$o" r=RSYNC_RSH; r=sh`, "the session's key stays", true},
			{`: ${!x:=sh}`, "a variable another names", true},
			// What sets no guarded variable.
			{`: ${FOO:=bar}; rsync -a a h:b`, "", false},
			{`: ${RSYNC_RSH:-sh}; rsync -a a h:b`, "", false},
			{`: ${RSYNC_RSH:=ssh}; rsync -a a h:b`, "", false},
			{`: ${GIT_PAGER:=cat}`, "", false},
			{`declare -n r=FOO; r=x`, "", false},
			{`declare -n r=RSYNC_RSH; echo "$r"`, "", false},
			{`declare -n r=GIT_PAGER; r=cat`, "", false},
			{`declare -n r=RSYNC_RSH; export r='ssh -p 2222'; rsync a h:b`, "", false},
			// An assignment word not known is no flag (the review of #604),
			// and +n takes the attribute away.
			{`declare x="$y"; x=1`, "", false},
			{`typeset v=$PWD; v=a`, "", false},
			{`declare -i n=$1; n=n+1`, "", false},
			{`declare +n r=RSYNC_RSH; r=sh`, "", false},
		} {
			t.Run(p.Source+"/"+tc.cmd, func(t *testing.T) {
				t.Parallel()
				c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Push: originURLForTests, PushDefault: true}
				v := p.Decide(c, Headless)
				if tc.rule == "" {
					if v.Answer == Deny {
						t.Errorf("%s (%s): %s; want not denied", v.Answer, v.Rule, v.Reason)
					}
					return
				}
				if v.Answer != Deny || v.Rule != "builtin" || !strings.Contains(v.Reason, tc.rule) {
					t.Fatalf("%s (%s): %s; want denied by the built-in rule saying %q", v.Answer, v.Rule, v.Reason, tc.rule)
				}
				if got := strings.Contains(v.Reason, "cannot be ruled out"); got != tc.uncertain {
					t.Errorf("%s; want uncertain: %v", v.Reason, tc.uncertain)
				}
			})
		}
	}
}
