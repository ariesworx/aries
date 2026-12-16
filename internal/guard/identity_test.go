package guard

import (
	"regexp"
	"strings"
	"testing"
)

// The coarse copy denies the overrides a rule from the command's start
// can name: git -c of the identity's keys and git commit's flags. git
// config and the variables are the guard's alone: a prefix rule cannot
// tell git config's writes from its reads, and Claude Code reads past a
// leading VAR=value.
func TestCoarseIdentity(t *testing.T) {
	t.Parallel()
	rules := Coarse(BuiltinPolicy())
	denied := func(cmd string) bool {
		for _, r := range rules {
			body, ok := strings.CutPrefix(r, "Bash(")
			if !ok {
				continue
			}
			re := "(?s)^" + strings.ReplaceAll(regexp.QuoteMeta(strings.TrimSuffix(body, ")")), `\*`, ".*") + "$"
			if regexp.MustCompile(re).MatchString(cmd) {
				return true
			}
		}
		return false
	}
	for _, cmd := range []string{
		"git -c user.name=x -c user.email=y commit -m z",
		"git -c user.email=y commit -m z",
		"git -c user.signingkey=k commit -m z",
		"git -c gpg.format=openpgp commit -m z",
		"git -c commit.gpgsign=false commit -m z",
		"git -c committer.name=x commit -m z",
		"git -c author.name=x commit -m z",
		"git -c include.path=/tmp/c commit -m z",
		"git -c includeIf.gitdir:/x/.path=/tmp/c commit -m z",
		"git -C . -c user.name=x commit -m z",
		"git -c alias.c='commit --author=M' c -m z",
		"git commit --author=x -m z",
		"git commit -m z --author x",
		"git commit --gpg-sign=KEY -m z",
		"git commit --no-gpg-sign -m z",
		"git commit -S -m z",
		"git commit -m z -SKEY",
	} {
		if !denied(cmd) {
			t.Errorf("%q: no coarse rule denies it", cmd)
		}
	}
	for _, cmd := range []string{
		"git commit -m z",
		"git commit -s -m z",
		"git -c core.pager=cat log",
		"git config user.name",
		"git config --get user.email",
		"git log --author=x",
	} {
		if denied(cmd) {
			t.Errorf("%q: a coarse rule denies it", cmd)
		}
	}
}

// An agent's git identity is the session's: the environment sets the
// author, and the committer and the signature are the harness's
// (ar-f6n4cnqf). Every spelling that overrides them is denied by a
// built-in rule, with or without a policy file, bare, behind a wrapper
// and inside a compound command, and its fix names the rule.
func TestDecideDeniesIdentityOverride(t *testing.T) {
	t.Parallel()
	top, file := repo(t)
	for _, tc := range []struct {
		cmd    string
		policy string // "builtin" for the built-in rules alone, or "both"
	}{
		// git -c, in each of its spellings.
		{"git -c user.name=x -c user.email=y commit -m z", "both"},
		{"git -c user.email=y commit -m z", "both"},
		{"git -cuser.name=x commit -m z", "both"},
		{"git -c USER.NAME=x commit -m z", "both"},
		{"git -c user.signingkey=k commit -m z", "both"},
		{"git -c user.signingKey=k commit -m z", "both"},
		{"git -c gpg.format=openpgp commit -m z", "both"},
		{"git -c gpg.ssh.program=x commit -m z", "both"},
		{"git -c commit.gpgsign=false commit -m z", "both"},
		{"git -c commit.gpgSign=false commit -m z", "both"},
		{"git -c committer.name=x commit -m z", "both"},
		{"git -c author.email=y commit -m z", "both"},
		{"git -c include.path=/tmp/c commit -m z", "both"},
		{"git -c includeIf.gitdir:/x/.path=/tmp/c commit -m z", "both"},
		{"git --config-env=user.name=NAME commit -m z", "both"},
		{"git --config-env user.email=EMAIL commit -m z", "both"},
		{"git -C . -c user.name=x commit -m z", "both"},
		{"git -c core.pager=cat -c user.name=x log", "both"},
		{"/usr/bin/git -c user.name=x commit -m z", "both"},

		// git config, in any scope, old and new forms.
		{"git config user.name x", "both"},
		{"git config user.email x", "both"},
		{"git config --global user.email x", "both"},
		{"git config --local user.name x", "both"},
		{"git config --system user.name x", "both"},
		{"git config --worktree user.name x", "both"},
		{"git config --file .git/config user.name x", "both"},
		{"git config -f x.cfg user.name x", "both"},
		{"git config --file=x.cfg user.name x", "both"},
		{"git config --type=bool commit.gpgsign false", "both"},
		{"git config --bool commit.gpgSign false", "both"},
		{"git config gpg.ssh.allowedSignersFile x", "both"},
		{"git config user.signingkey k", "both"},
		{"git config committer.email x", "both"},
		{"git config include.path /tmp/c", "both"},
		{"git config set user.name x", "both"},
		{"git config set --global user.email x", "both"},
		{"git config --unset user.signingkey", "both"},
		{"git config --unset-all user.name", "both"},
		{"git config unset --global commit.gpgsign", "both"},
		{"git config --add gpg.format ssh", "both"},
		{"git config --replace-all user.name x", "both"},
		{"git config --remove-section user", "both"},
		{"git config --rename-section user x", "both"},
		{"git config rename-section x user", "both"},
		{"git config remove-section gpg.ssh", "both"},
		{"git config --edit", "both"},
		{"git config -e --global", "both"},
		{"git config edit --local", "both"},
		{"git config --global user.name $NAME", "both"},
		{"git -C . config user.name x", "both"},

		// Abbreviations of git config's long options, which git takes.
		{"git config evil.name M && git config --rename-sec evil user", "both"},
		{"git config --remove-sec user", "both"},
		{"git config --unset-a user.name", "both"},
		{"git config --unset-al user.name", "both"},
		{"git config --un user.email", "both"},
		{"git config --repl user.name x", "both"},
		{"git config --edi", "both"},
		{"git config -ze", "both"},
		{"git config -e", "both"},
		{"git config -ze --global", "both"},
		{"git config --glob --unset user.name", "both"},

		// An alias can carry any of it: a committer variable, --author.
		{"git config alias.ci '!GIT_COMMITTER_NAME=M git commit'", "both"},
		{"git config --global alias.ci 'commit --author=M'", "both"},
		{"git -c alias.c='commit --author=M' c -m z", "builtin"},
		{"git -c ALIAS.c=commit c -m z", "builtin"},

		// The committer's variables, and git configuration carried in
		// the environment, however they are set.
		{"GIT_COMMITTER_NAME=x git commit -m z", "both"},
		{"GIT_COMMITTER_EMAIL=x git commit -m z", "both"},
		{"GIT_COMMITTER_DATE=2026-01-01 git commit -m z", "both"},
		{"GIT_COMMITTER_NAME+=x git commit -m z", "both"},
		{"GIT_COMMITTER_NAME=x", "both"},
		{"GIT_COMMITTER_NAME=x; git commit -m z", "both"},
		{"export GIT_COMMITTER_NAME=x", "both"},
		{"export GIT_COMMITTER_EMAIL", "both"},
		{"export GIT_COMMITTER_NAME+=x", "both"},
		{"declare -x GIT_COMMITTER_EMAIL=x", "both"},
		{"typeset -x GIT_COMMITTER_NAME=x", "both"},
		{"readonly GIT_COMMITTER_DATE=x", "both"},
		{"local GIT_COMMITTER_NAME=x", "both"},
		{"printf -v GIT_COMMITTER_NAME %s x", "both"},
		{"printf -v GIT_COMMITTER_NAME x", "both"},
		{"printf -vGIT_COMMITTER_NAME %s x", "both"},
		{"read -r GIT_COMMITTER_EMAIL < x.txt", "both"},
		{"for GIT_COMMITTER_NAME in x; do git commit -m z; done", "both"},
		{"env GIT_COMMITTER_NAME=x git commit -m z", "both"},
		{"env -u FOO GIT_COMMITTER_EMAIL=x git commit -m z", "both"},
		{"GIT_CONFIG_PARAMETERS=\"'user.name'='x'\" git commit -m z", "both"},
		{"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=user.name GIT_CONFIG_VALUE_0=x git commit -m z", "both"},
		{"export GIT_CONFIG_KEY_0=user.name", "both"},
		{"GIT_CONFIG_GLOBAL=/tmp/g git commit -m z", "both"},
		{"GIT_CONFIG_SYSTEM=/tmp/s git commit -m z", "both"},
		{"export GIT_CONFIG=/tmp/c", "both"},

		// git commit's own overrides of the author and the signature.
		{"git commit --author='x <x@example.com>' -m z", "both"},
		{"git commit --author=x -m z", "both"},
		{"git commit -m \"$(cat msg.txt)\" --author x", "both"},
		{"git commit -am z --author=x", "both"},
		{"git commit -mfixm --author x", "both"},
		{"git commit -m z --author x", "both"},
		{"git commit --amend --no-edit --author x", "both"},
		{"git commit --gpg-sign=KEY -m z", "both"},
		{"git commit --gpg-sign -m z", "both"},
		{"git commit --no-gpg-sign -m z", "both"},
		{"git -C . commit --author x -m z", "both"},
		{"git commit --auth='M <m@example.com>' -m z", "both"},
		{"git commit --aut=M -m z", "both"},
		{"git commit --au M -m z", "both"},
		{"git commit --no-gpg -m z", "both"},
		{"git commit --no-gpg-sig -m z", "both"},
		{"git commit --gpg -m z", "both"},
		// -S, --gpg-sign's short form, with its key in the cluster or
		// after other letters (ar-gthsd7hs).
		{"git commit -S -m z", "both"},
		{"git commit -SKEY -m z", "both"},
		{"git commit -aS -m z", "both"},
		{"git commit -m z -S", "both"},
		{"git commit -am z -S", "both"},
		// -- is the end of git's options, but not as -m's value.
		{"git commit -m -- --author=x", "both"},
		{"git commit --author=x -m z -- f", "both"},

		// Through wrappers and compound commands.
		{"env FOO=1 git -c user.name=x commit -m z", "both"},
		{"command git config user.name x", "both"},
		{"timeout 5 git commit --author x -m z", "both"},
		{"nohup git commit --author x -m z &", "both"},
		{"nice -n 5 git -c user.email=y commit -m z", "both"},
		{"sh -c 'git config --global user.email x'", "both"},
		{`bash -lc "export GIT_COMMITTER_NAME=x && git commit -m z"`, "both"},
		{"xargs git config user.name < x.txt", "both"},
		{"echo x | xargs git commit --author", "both"},
		{"git status && git -c user.email=y commit -m z", "both"},
		{"git add -A; git commit --author x -m z", "both"},
		{"(cd x && git config user.name y)", "both"},
		{"if true; then git commit --author x -m z; fi", "both"},
		{"echo $(git config --global user.name x)", "both"},
		{"go test ./... | GIT_COMMITTER_NAME=x git commit -F -", "both"},
		{"find . -name x -exec git config user.name y \\;", "builtin"},
		{"scripts/leftovers.sh git -c user.name=x commit -m z", "file"},
	} {
		policies := map[string]*Policy{"builtin": BuiltinPolicy(), "file": file}
		switch tc.policy {
		case "builtin":
			delete(policies, "file")
		case "file":
			delete(policies, "builtin")
		}
		for name, p := range policies {
			for _, m := range []Mode{Desktop, Headless} {
				v := p.Decide(bash(top, tc.cmd), m)
				if v.Answer != Deny || v.Rule != "builtin" {
					t.Errorf("%s, %s: %q: %s (%s): %s; want deny (builtin)", name, m, tc.cmd, v.Answer, v.Rule, v.Reason)
					continue
				}
				checkReason(t, tc.cmd, v.Reason)
				if !strings.Contains(v.Reason, "the git identity is the session's") {
					t.Errorf("%s: %q: the fix does not name the rule: %q", name, tc.cmd, v.Reason)
				}
			}
		}
	}
}

// A command that cannot be ruled out, an unknown word where a key could
// be, is denied as uncertain, and says to write the arguments out. With
// the file, its own git -c rule (deny 5) may refuse it first.
func TestDecideIdentityUnsure(t *testing.T) {
	t.Parallel()
	top, file := repo(t)
	for _, cmd := range []string{
		"git config $KEY x",
		"git config --global $KEY",
		"git config set $KEY x",
		"git -c $KV commit -m z",
		"git commit -m z $ARGS",
		"git config --frobnicate core.pager",

		// A value the shell could split is not skipped as one word: its
		// fields could hold --author (the second review of PR 419).
		"git commit --allow-empty -m $(cat ../f)",
		"git commit --allow-empty -m {y,\"--author=Eve <e@example.com>\"}",
		"git commit -m msg*",
		"git commit -m $M",
		"git commit -m $*",
		"git commit -m $@",
		"git commit -m \"$@\"",
		"git commit -m `cat f`",
		"git commit -F $(cat f)",
		"git commit --mes $(cat f)",
		"git commit -am $(cat f)",

		// The third review: a brace list past $'…' or quotes in a
		// substitution, a glob bracket with a quoted or escaped dash,
		// and indirection, each of which git took as --author.
		`git commit -q --allow-empty -m {x$'\'',"--author=Eve <e@example.com>"}`,
		`git commit -m {"x$(: '"')","--author=Eve <e@example.com>"}`,
		`git commit -m {"$(echo "'")","--author=Eve <e@example.com>"}`,
		`git commit -m msg ["-"]-author=Eve\ \<e@example.com\>`,
		`git commit -m msg [\-]-author=Eve`,
		`git commit -m msg [$'-']-author=Eve`,
		`git commit -m [\-]-author=Eve x`,
		`git config ["u"]ser.name Eve`,
		`git -c ["u"]ser.email=e@example.com commit -m z`,
		`set -- y '--author=Eve <e@example.com>'; x=@; git commit -m "${!x}"`,

		// A nameref to an array's [@] (B4, the maintainer's choice of the
		// narrow fix): in such a script a quoted parameter splits.
		`arr[0]=y; arr[1]='--author=Eve <e@example.com>'; declare -n r='arr[@]'; git commit -m "$r"`,
		`arr[0]=y; arr[1]='--author=Eve <e@example.com>'; local -n r='arr[@]'; git commit -m "$r"`,
		`arr[0]=y; arr[1]='--author=Eve <e@example.com>'; typeset -n r='arr[@]'; git commit -m "$r"`,
		`declare -gn r=arr; git commit -m "x$r"`,
		// A nameref made in a compound command's body: the parser reads
		// every command, wherever it is nested.
		`{ declare -n r='arr[@]'; }; git commit -m "$r"`,
		`(declare -n r='arr[@]'); git commit -m "$r"`,
		`if true; then declare -n r='arr[@]'; fi; git commit -m "$r"`,
		`while true; do local -n r='arr[@]'; done; git commit -m "$r"`,
		`for i in 1; do typeset -n r='arr[@]'; done; git commit -m "$r"`,

		// printf's first word unknown: it may be -v, and then printf sets
		// the name after it (ar-hbfu5yrb).
		"printf $OPT GIT_COMMITTER_NAME x",
		"printf $OPT GIT_COMMITTER_EMAIL %s x",
	} {
		for _, p := range []*Policy{BuiltinPolicy(), file} {
			v := p.Decide(bash(top, cmd), Headless)
			if v.Answer != Deny || !strings.Contains(v.Reason, "cannot be ruled out") ||
				p.Source == Builtin && v.Rule != "builtin" {
				t.Errorf("%s: %q: %s (%s): %s; want deny, uncertain", p.Source, cmd, v.Answer, v.Rule, v.Reason)
			}
		}
	}
}

// A nameref made where the guard cannot read, in a function's body or
// through eval, is the unreadable command's case: the built-in rules
// alone decide nothing of it, as of any unreadable command (decision
// 4), and a policy file asks in a Desktop session and denies in a
// headless run.
func TestDecideIdentityUnreadable(t *testing.T) {
	t.Parallel()
	top, file := repo(t)
	for _, cmd := range []string{
		`f() { local -n r=$1; git commit -m "$r"; }; arr=(y '--author=E <e@example.com>'); f 'arr[@]'`,
		`eval 'declare -n r=arr'; git commit -m "$r"`,
	} {
		if v := BuiltinPolicy().Decide(bash(top, cmd), Headless); v.Answer != None {
			t.Errorf("builtin: %q: %s (%s); want no decision", cmd, v.Answer, v.Rule)
		}
		if v := file.Decide(bash(top, cmd), Headless); v.Answer != Deny || v.Rule != "unreadable" {
			t.Errorf("file, headless: %q: %s (%s); want deny (unreadable)", cmd, v.Answer, v.Rule)
		}
		if v := file.Decide(bash(top, cmd), Desktop); v.Answer != Ask || v.Rule != "unreadable" {
			t.Errorf("file, desktop: %q: %s (%s); want ask (unreadable)", cmd, v.Answer, v.Rule)
		}
	}
}

// What reads the identity, configures anything else, or only mentions
// an override in a message is not denied by the identity rule.
func TestDecideIdentityAllows(t *testing.T) {
	t.Parallel()
	top, file := repo(t)
	for _, tc := range []struct {
		cmd   string
		allow bool // allowed by the file; otherwise only not denied
	}{
		{"git config user.name", true},
		{"git config user.email", true},
		{"git config --get user.email", true},
		{"git config --global --get user.name", true},
		{"git config --get-all user.name", true},
		{"git config --get-regexp '^user'", true},
		{"git config get user.name", true},
		{"git config get --global user.signingkey", true},
		{"git config --list", true},
		{"git config -l --show-origin", true},
		{"git config list --global", true},
		{"git config --show-origin --get commit.gpgsign", true},
		{"git config --glob --get user.name", true},
		{"git config --global --get-al user.name", true},
		{"git config --show-o --list", true},
		{"git config --null --name-only --list", true},
		{"git config -zl", true},
		{"git config -z --get user.name", true},
		{"git config -t bool commit.gpgsign", true},
		{"git config -f x.cfg -l", true},
		{"git config -zf x.cfg --get user.name", true},
		{"git config --bool-or-str core.x", true},
		{"git config --show-names --get-regexp '^core'", true},
		{"git config --no-show-names --get-regexp '^core'", true},
		{"git config --no-show-origin --list", true},
		{"git commit --all -m z", true},
		{"git commit --no-verify -m z", true},
		{"git commit --mess \"$(cat msg.txt)\"", true},
		{`git commit -m "$MSG"`, true},
		{`MSG=x; git commit -m "$MSG"`, false},
		{`declare -r X=1; git commit -m "$MSG"`, false},
		// Keys that name a program (core.hooksPath, core.pager) are
		// denied by their own rule (TestDecideGitPrograms).
		{"git config core.autocrlf input", true},
		{"git config --global color.ui auto", true},
		{"git config --rename-section x y", true},
		{"git -c color.ui=always log", true},
		{"git -c color.ui=never status", true},
		{"git commit -m z", true},
		{"git commit -s -m z", true},
		// -S inside a message, a value, or -m's cluster is no flag.
		{"git commit -mS", true},
		{"git commit -m -S", true},
		{"git commit -m 'use -S here'", true},
		{"git commit -F -S", true},
		{"git commit -uS -m z", true}, // S is -u's value (ar-5fm3nf6a)
		// After --, a pathspec (ar-gthsd7hs).
		{"git commit -m x -- --author", true},
		{"git commit -m x -- -S", true},
		{"git commit -m 'never use --author here'", true},
		{"git commit -F msg.txt", true},
		{"git commit -m \"$(cat <<'EOF'\nsubject\n\nbody\nEOF\n)\"", true},
		{"git commit -am \"$(cat <<'EOF'\nsubject\nEOF\n)\"", true},
		{"git commit --message \"$(cat msg.txt)\" -s", true},
		{"git commit -m --author -m x", true},
		{"git commit --fixup HEAD", true},
		{"git commit --amend --no-edit", true},
		{"git log --author=x", true},
		{"git var GIT_COMMITTER_IDENT", true},
		{"git log --format=%cn", true},
		{"echo $GIT_COMMITTER_NAME", false},
		{"GIT_AUTHOR_NAME=x git commit -m z", false},
		{"export GIT_DIR=x", false},
		{"unset GIT_CONFIG_NOSYSTEM", false},
		// What prints or unexports a committer's variable sets none
		// (ar-gthsd7hs).
		{"declare -p GIT_COMMITTER_NAME", false},
		{"typeset -p GIT_COMMITTER_EMAIL", false},
		{"export -n GIT_COMMITTER_NAME", false},
		{"printf -- -v GIT_COMMITTER_NAME", false},
		{"printf '%s\\n' -v GIT_COMMITTER_NAME", false},
		{"printf '%s' GIT_COMMITTER_NAME", false},
		{"printf %s GIT_COMMITTER_NAME", false},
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
