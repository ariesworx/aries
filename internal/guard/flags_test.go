package guard

import "testing"

// A rule's flags are found however the program reads them: a short flag
// in a cluster before the letter that takes a value (-nm MSG holds -n),
// but not in that value (-mn), and a long flag by any abbreviation git
// and getopt accept (--no-ver, --mirr, --delet).
func TestDecideFlagSpellings(t *testing.T) {
	t.Parallel()
	top, _ := repo(t)
	p, err := Load([]byte(`version: 1
deny:
  - run: git commit
    flags: [--no-verify, -n]
    fix: "keep the hooks"
`))
	if err != nil {
		t.Fatal(err)
	}
	// sed's in-place flags as the starting file's deny 7 is to name them,
	// BSD's -I beside GNU's -i (ar-uj6dllra).
	sed, err := Load([]byte(`version: 1
deny:
  - run: sed
    flags: [-i, -I, --in-place]
    fix: "change files with the Edit tool, not sed -i"
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		policy *Policy
		cmd    string
		deny   string // the rule, or "" for no denial
	}{
		{p, "git commit -nm x", "deny 1"},
		{p, "git commit -anm x", "deny 1"},
		{p, "git commit -n -m x", "deny 1"},
		{p, "git commit -m x -n", "deny 1"},
		{p, "git commit -m \"$(cat msg.txt)\" -n", "deny 1"},
		{p, "git commit --no-verify -m x", "deny 1"},
		{p, "git commit --no-ver -m x", "deny 1"},
		{p, "git commit --no-v -m x", "deny 1"},
		{p, "git commit -m x", ""},
		{p, "git commit -mn", ""},
		{p, "git commit -am x", ""},
		{p, "git commit -m -n", ""},
		{p, "git commit --no-edit -m x", ""},
		// -u and -S take the rest of the cluster as their value, and
		// never the next word (ar-5fm3nf6a).
		{p, "git commit -uno -m x", ""},
		// Not the file's rule on -n: n is -S's key, and the built-in
		// rule denies -S (ar-gthsd7hs).
		{p, "git commit -Sn -m x", "builtin"},
		{p, "git commit -u -m x", ""},
		{p, "git commit -nu -m x", "deny 1"},
		{p, "git commit -nS -m x", "deny 1"},
		{p, "git commit -u -n -m x", "deny 1"},
		{p, "git commit -S -n -m x", "deny 1"},
		{BuiltinPolicy(), "git push --mirr origin", "builtin"},
		{BuiltinPolicy(), "git push --m origin", "builtin"},
		{BuiltinPolicy(), "git push origin --delet fix/x", "builtin"},
		{BuiltinPolicy(), "git push --forc origin HEAD", "builtin"},
		{BuiltinPolicy(), "git push --force-w=fix/x origin HEAD", "builtin"},
		{BuiltinPolicy(), "git push --dry-run origin HEAD", ""},
		// git's options end at --; a program not known to honor it is
		// read to the end (ar-gthsd7hs).
		{p, "git commit -m x -- -n", ""},
		{p, "git commit -m x -- --no-verify", ""},
		{p, "git commit -n -m x -- f", "deny 1"},
		{p, "git commit -m -- -n", "deny 1"},
		{BuiltinPolicy(), "git push origin -- --delete", ""},
		{BuiltinPolicy(), "git push --delete origin -- x", "builtin"},
		{BuiltinPolicy(), "git push origin -- +HEAD:fix/x", "builtin"},
		{BuiltinPolicy(), "git push origin -- $REF", "builtin"},
		{BuiltinPolicy(), "git push origin -- -f", ""},
		{sed, "sed -n -- -i x", "deny 1"},
		{BuiltinPolicy(), "git push --follow-tags origin HEAD", ""},
		{BuiltinPolicy(), "git push -u origin HEAD", ""},
		{sed, "sed -i s/a/b/ x", "deny 1"},
		{sed, "sed -i.bak s/a/b/ x", "deny 1"},
		{sed, "sed -I s/a/b/ x", "deny 1"},
		{sed, "sed -I.bak s/a/b/ x", "deny 1"},
		{sed, "sed -I .bak s/a/b/ x", "deny 1"},
		{sed, "sed -nI.bak s/a/b/ x", "deny 1"},
		{sed, "sed -n -I.bak s/a/b/ x", "deny 1"},
		{sed, "sed --in-place=.bak s/a/b/ x", "deny 1"},
		{sed, "sed --in-pl s/a/b/ x", "deny 1"},
		{sed, "sed -n 1,20p x", ""},
		{sed, "sed -E -n 's/I/i/p' x", ""},
	} {
		v := tc.policy.Decide(bash(top, tc.cmd), Headless)
		switch {
		case tc.deny == "" && v.Answer == Deny:
			t.Errorf("%s: %q: %s (%s): %s; want no denial", tc.policy.Source, tc.cmd, v.Answer, v.Rule, v.Reason)
		case tc.deny != "" && (v.Answer != Deny || v.Rule != tc.deny):
			t.Errorf("%s: %q: %s (%s): %s; want deny (%s)", tc.policy.Source, tc.cmd, v.Answer, v.Rule, v.Reason, tc.deny)
		}
	}
}
