package guard

import "testing"

// A wrapper's option value not known before it runs and unquoted may be
// split by the shell into several words, the later ones read by the
// wrapper as more options or as the command it runs (ar-2dyvn6zd): with
// X='A GIT_SSH_COMMAND=cmd', `env -u $X git push` runs git with a
// GIT_SSH_COMMAND the guard never saw. Such a command is unreadable:
// denied as such under a policy file, never allowed built in, and denied
// still by any rule that denied it before. A quoted value, or a known
// one, is one word and keeps its decision.
func TestDecideWrapperSplitValue(t *testing.T) {
	t.Parallel()
	top, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, cmd := range []string{
			`env -u $X git push`,
			`env -u $X rsync a h:b`,
			`env -u $X ls`,
			`env --unset $X git push`,
			`env -u ${X} git push`,
			`env -u $(cat f) git push`,
			`env -u a* git push`,
			`env -i -u $X git push`,
			`exec -a $X git push`,
			`time -o $X git push`,
			`time -f $X git push`,
			`timeout -s $X 5 git push`,
			`timeout -k $X 5 git push`,
			`timeout --signal $X 5 git push`,
			`nice -n $X git push`,
			`nice -n $X ls`,
			`nice --adjustment $X git push`,
			`stdbuf -o $X git push`,
			`stdbuf -i $X git push`,
			`ionice -c $X git push`,
			`ionice -n $X git push`,
			`flock -w $X f git push`,
			`flock -E $X f git push`,
			`watch -n $X git push`,
			`watch -q $X git push`,
			`nohup nice -n $X git push`,
			`timeout 5 env -u $X git push`,
			`xargs -P $X echo hi`,
			`xargs -n $X echo hi`,
			`xargs -I{} -P $X echo hi`,
			`xargs -P $X -I{} echo hi`,
			`xargs -a $X -I{} echo hi`,
			`xargs --max-procs $X echo hi`,
			`xargs -d $X echo hi`,
		} {
			v := p.Decide(bash(top, cmd), Headless)
			switch {
			case v.Answer == Allow:
				t.Errorf("%s: %q: allowed; an unquoted value not known may split into more words", p.Source, cmd)
			case p.Source != Builtin && (v.Answer != Deny || v.Rule != "unreadable"):
				t.Errorf("%s: %q: %s (%s): %s; want unreadable", p.Source, cmd, v.Answer, v.Rule, v.Reason)
			}
		}
		// Denied by a rule before, and still.
		for _, cmd := range []string{
			`env -C $X git push`,
			`xargs -n $X git push`,
		} {
			if v := p.Decide(bash(top, cmd), Headless); v.Answer != Deny {
				t.Errorf("%s: %q: %s (%s): %s; want denied", p.Source, cmd, v.Answer, v.Rule, v.Reason)
			}
		}
		// A quoted value, or a known one, is one word: allowed under the
		// policy file, as before.
		for _, cmd := range []string{
			`env -u "$X" git push`,
			`env -u "${X}" ls`,
			`env -u A git push`,
			`nice -n "$N" git push`,
			`nice -n 5 git push`,
			`nice -5 git push`,
			`timeout -s "$S" 5 git push`,
			`timeout 5 git push`,
			`stdbuf -o "$M" git push`,
			`watch -n "$N" git push`,
			`flock -w "$W" f git push`,
			`xargs -P "$X" echo hi`,
			`xargs -P 2 echo hi`,
		} {
			v := p.Decide(bash(top, cmd), Headless)
			switch {
			case p.Source == Builtin && v.Answer == Deny:
				t.Errorf("%s: %q: %s (%s): %s; want no denial", p.Source, cmd, v.Answer, v.Rule, v.Reason)
			case p.Source != Builtin && v.Answer != Allow:
				t.Errorf("%s: %q: %s (%s): %s; want allowed", p.Source, cmd, v.Answer, v.Rule, v.Reason)
			}
		}
	}
}
