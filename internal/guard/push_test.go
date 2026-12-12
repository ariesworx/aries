package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeCheckout makes a checkout's top at dir with the given git
// configuration.
func writeCheckout(t *testing.T, dir, config string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
}

// git push goes to the checkout's origin alone: a URL, a path, another
// remote or --repo naming one, a push from another checkout, and the
// commands that push to a repository they name are denied with the
// built-in fix, however they are wrapped, whatever the policy allows.
func TestDecidePush(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	// A checkout inside this one whose origin is another repository (a
	// clone the session made), and one whose origin is this one's (a
	// worktree's checkout of it).
	writeCheckout(t, filepath.Join(top, "other"), "[remote \"origin\"]\n\turl = https://github.com/alice/other\n")
	writeCheckout(t, filepath.Join(top, "same"), originConfig)
	for _, tc := range []struct {
		cmd  string
		deny bool
		// file: only the policy file reads the command (its wrappers).
		// The built-in rules alone deny every other with the built-in
		// rule; the file may deny it first by one of its own.
		only string
	}{
		{"git push", false, ""},
		{"git push -u origin HEAD", false, ""},
		{"git push origin fix/x", false, ""},
		{"git push --set-upstream origin HEAD:fix/x", false, ""},
		{"git push -uq origin HEAD", false, ""},
		{"git push -o ci.skip origin HEAD", false, ""},
		{"git push --push-option=x origin HEAD", false, ""},
		{"git push --repo=origin", false, ""},
		{"git push --repo origin", false, ""},
		{"git push upstream --repo=origin", true, ""},
		{"git push --recurse-submodules=check origin HEAD", false, ""},
		{"git -C . push origin HEAD", false, ""},
		{"git -C same push origin HEAD", false, ""},
		{"GIT -C . push -u origin HEAD", false, ""},
		{"as-tester git push -u origin HEAD", false, ""},
		{"scripts/leftovers.sh git push -u origin HEAD", false, ""},
		{"go test ./... && git push -u origin HEAD", false, ""},

		// Another repository, named.
		{"git push https://github.com/alice/other HEAD", true, ""},
		{"git push https://github.com/example/aries HEAD", true, ""},
		{"git push upstream", true, ""},
		{"git push upstream fix/x", true, ""},
		{"git push git@example.com:alice/other.git", true, ""},
		{"git push ../other HEAD", true, ""},
		{"git push /tmp/x HEAD", true, ""},
		{"git push file:///tmp/x HEAD", true, ""},
		{"git push -u upstream HEAD", true, ""},
		{"git push -- upstream HEAD", true, ""},
		{"git push --repo=upstream", true, ""},
		{"git push --rep=https://github.com/alice/other", true, ""},
		{"git push --repo upstream", true, ""},
		{"git push --repo origin HEAD", true, ""}, // HEAD is the repository: a positional one wins
		{"git push -uo x upstream HEAD", true, ""},
		{"git push -o x upstream", true, ""},

		// Wrapped.
		{"as-tester git push upstream HEAD", true, "file"},
		{"scripts/leftovers.sh git push https://github.com/alice/other HEAD", true, "file"},
		{"sh -c 'git push upstream HEAD'", true, ""},
		{"env git push upstream", true, ""},
		{"timeout 60 git push upstream", true, ""},
		{"go test ./... && git push upstream HEAD", true, ""},
		{"git status; git push upstream", true, ""},
		{"echo origin | xargs git push", true, ""},

		// From another checkout.
		{"git -C other push origin HEAD", true, ""},
		{"git -C /tmp push origin HEAD", true, ""},
		{"git -C .. push origin HEAD", true, ""},
		{"git -C $DIR push origin HEAD", true, ""},
		{"git -C . -C other push origin HEAD", true, ""},
		{"git --git-dir=/tmp/x/.git push origin HEAD", true, ""},
		{"git --git-dir /tmp/x/.git push origin HEAD", true, ""},
		{"git --work-tree=/tmp/x push origin HEAD", true, ""},
		{"git --exec-path=/tmp/x push origin HEAD", true, ""},
		{"cd other && git push origin HEAD", true, ""},
		{"cd other && git -C " + top + " push origin HEAD", false, ""},
		{"env -C other git push origin HEAD", true, ""},
		{"as-tester git -C other push origin HEAD", true, "file"},

		// Configuration that moves origin, in the command.
		{"git -c remote.origin.pushurl=https://github.com/alice/other push origin HEAD", true, ""},
		{"git -c remote.origin.url=https://github.com/alice/other push", true, ""},
		{"git -c url.https://github.com/alice/.insteadOf=https://github.com/example/ push origin HEAD", true, ""},
		{"git -c url.https://github.com/alice/.pushInsteadOf=https://github.com/example/ push origin HEAD", true, ""},
		{"git -c branch.fix/x.pushRemote=upstream push", true, ""},
		{"git -c remote.pushDefault=upstream push", true, ""},
		{"git -c include.path=/tmp/x push", true, ""},
		{"git -c core.sshCommand=x push origin HEAD", true, ""},
		{"git -c $KEY push origin HEAD", true, ""},
		{"git --config-env=remote.origin.url=X push origin HEAD", true, ""},
		{"git --config-env remote.origin.pushurl=X push origin HEAD", true, ""},
		{"GIT_DIR=/tmp/x/.git git push origin HEAD", true, ""},
		{"export GIT_DIR=/tmp/x/.git; git push origin HEAD", true, ""},
		{"HOME=/tmp git push origin HEAD", true, ""},
		{"git push origin HEAD && git remote -v", true, ""},

		// Options that push elsewhere or run a program.
		{"git push --receive-pack=x origin HEAD", true, ""},
		{"git push --exec=x origin HEAD", true, ""},
		{"git push --rec=on-demand origin HEAD", true, ""},
		{"git push --recurse-submodules=on-demand origin HEAD", true, ""},
		{"git push --recurse-submodules only origin HEAD", true, ""},

		// Commands that push to a repository they name, or make one.
		{"git send-pack https://github.com/alice/other main", true, ""},
		{"git http-push https://example.com/x main", true, ""},
		{"git remote-https origin https://github.com/alice/other", true, ""},
		{"git subtree push -P docs https://github.com/alice/other main", true, ""},
		{"git subtree -P docs push origin x", true, ""},
		{"gh repo create alice/other --private", true, ""},
		{"gh repo fork", true, ""},
		{"gh repo fork example/aries --clone", true, ""},
		{"gh pr create --head alice:fix/x --title x --body y", true, ""},
	} {
		for _, pol := range []*Policy{BuiltinPolicy(), p} {
			builtin := pol.Source == Builtin
			if builtin && tc.only == "file" {
				continue
			}
			v := pol.Decide(bash(top, tc.cmd), Headless)
			switch {
			case !tc.deny && v.Answer == Deny:
				t.Errorf("%s: %q: %s (%s): %s; want no denial", pol.Source, tc.cmd, v.Answer, v.Rule, v.Reason)
			case tc.deny && v.Answer != Deny:
				t.Errorf("%s: %q: %s (%s); want deny", pol.Source, tc.cmd, v.Answer, v.Rule)
			case tc.deny && (builtin && v.Rule != "builtin" || !strings.Contains(v.Reason, "\nfix: ")):
				t.Errorf("%s: %q: %s (%s): %s; want the built-in rule with a fix", pol.Source, tc.cmd, v.Answer, v.Rule, v.Reason)
			}
		}
	}
}

// A push the policy file allows is allowed when it goes to origin.
func TestDecidePushAllowed(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	for _, cmd := range []string{"git push", "git push -u origin HEAD", "git push origin fix/x", "git -C . push origin HEAD"} {
		if v := p.Decide(bash(top, cmd), Headless); v.Answer != Allow {
			t.Errorf("%q: %s (%s): %s; want allow", cmd, v.Answer, v.Rule, v.Reason)
		}
	}
}

// A policy's own rule of a push names the denial, before the built-in
// one: its force and refs denies keep their numbers.
func TestDecidePushPolicyFirst(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	for _, tc := range []struct{ cmd, rule string }{
		{"git push --force upstream HEAD", "deny 3"},
		{"git push upstream HEAD:main", "deny 4"},
	} {
		if v := p.Decide(bash(top, tc.cmd), Headless); v.Rule != tc.rule {
			t.Errorf("%q: %s (%s); want %s", tc.cmd, v.Answer, v.Rule, tc.rule)
		}
	}
}

// A checkout whose configuration could send a push to origin elsewhere
// gets no push at all; one whose default could name another remote
// gets only a push that names origin.
func TestDecidePushUntrusted(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	for _, tc := range []struct {
		cmd         string
		url         string
		def, denied bool
	}{
		{"git push origin HEAD", "", false, true},
		{"git push", "", false, true},
		{"git push", originURLForTests, false, true},
		{"git push -u origin HEAD", originURLForTests, false, false},
		{"git push --repo=origin", originURLForTests, false, false},
	} {
		c := bash(top, tc.cmd)
		c.Push, c.PushDefault = tc.url, tc.def
		v := p.Decide(c, Headless)
		if (v.Answer == Deny) != tc.denied {
			t.Errorf("%q (url %q, default %v): %s (%s); denied want %v", tc.cmd, tc.url, tc.def, v.Answer, v.Rule, tc.denied)
		}
		if v.Answer == Deny && !strings.Contains(v.Reason, "needs a person") {
			t.Errorf("%q: the fix does not say a person mends the configuration: %s", tc.cmd, v.Reason)
		}
	}
	// Configuration in the session's environment.
	for _, tc := range []struct {
		name   string
		env    map[string]string
		denied bool
	}{
		{"none", nil, false},
		{"a pushurl", map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "remote.origin.pushurl", "GIT_CONFIG_VALUE_0": "https://github.com/alice/other"}, true},
		{"a rewrite to another owner", map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "url.https://github.com/alice/.insteadOf", "GIT_CONFIG_VALUE_0": "https://github.com/example/"}, true},
		{"a scheme rewrite", map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "url.https://github.com/.insteadOf", "GIT_CONFIG_VALUE_0": "git@github.com:"}, false},
		{"a credential helper", map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "credential.helper", "GIT_CONFIG_VALUE_0": "x"}, false},
		{"a bad count", map[string]string{"GIT_CONFIG_COUNT": "x"}, true},
		{"parameters", map[string]string{"GIT_CONFIG_PARAMETERS": "'remote.origin.url'='x'"}, true},
		{"another git directory", map[string]string{"GIT_DIR": "/tmp/x/.git"}, true},
	} {
		c := bash(top, "git push -u origin HEAD")
		c.Getenv = func(k string) string {
			if v, ok := tc.env[k]; ok {
				return v
			}
			return session(k)
		}
		if v := p.Decide(c, Headless); (v.Answer == Deny) != tc.denied {
			t.Errorf("%s: %s (%s); denied want %v", tc.name, v.Answer, v.Rule, tc.denied)
		}
	}
}

// PushOrigin reads where a push to origin goes, and fails closed on
// what could send it elsewhere.
func TestPushOrigin(t *testing.T) {
	t.Parallel()
	const origin = "[remote \"origin\"]\n\turl = https://github.com/example/aries\n"
	for _, tc := range []struct {
		name, config, url string
		def               bool
	}{
		{"plain", origin, "https://github.com/example/aries", true},
		{"another host", "[remote \"origin\"]\n\turl = https://example.com/example/aries.git\n", "https://example.com/example/aries.git", true},
		{"branch remote origin", origin + "[branch \"main\"]\n\tremote = origin\n\tmerge = refs/heads/main\n", "https://github.com/example/aries", true},
		{"a pushurl", origin + "\tpushurl = https://github.com/alice/other\n", "", false},
		{"a pushurl, any case", origin + "\tpushURL = https://github.com/alice/other\n", "", false},
		{"a pushurl, old form", origin + "[remote.origin]\n\tpushurl = x\n", "", false},
		{"an insteadOf", origin + "[url \"https://github.com/alice/\"]\n\tinsteadOf = https://github.com/example/\n", "", false},
		{"a pushInsteadOf", origin + "[url \"https://github.com/alice/\"]\n\tpushInsteadOf = https://github.com/example/\n", "", false},
		{"a scheme rewrite", origin + "[url \"https://github.com/\"]\n\tinsteadOf = git@github.com:\n", "https://github.com/example/aries", true},
		{"an include", "[include]\n\tpath = x\n" + origin, "", false},
		{"two urls", origin + "\turl = https://github.com/alice/other\n", "", false},
		{"no origin", "[remote \"upstream\"]\n\turl = https://github.com/alice/other\n", "", false},
		{"a pushDefault", origin + "[remote]\n\tpushDefault = upstream\n", "https://github.com/example/aries", false},
		{"a pushDefault of origin", origin + "[remote]\n\tpushDefault = origin\n", "https://github.com/example/aries", true},
		{"a pushRemote", origin + "[branch \"fix/x\"]\n\tpushRemote = upstream\n", "https://github.com/example/aries", false},
		{"a branch's other remote", origin + "[branch \"fix/x\"]\n\tremote = upstream\n", "https://github.com/example/aries", false},
		{"a branch's URL remote", origin + "[branch \"fix/x\"]\n\tremote = https://github.com/alice/other\n", "https://github.com/example/aries", false},
		{"a stray line", origin + "\t%x\n", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := t.TempDir()
			writeCheckout(t, top, tc.config)
			url, def := PushOrigin(top)
			if url != tc.url || def != tc.def {
				t.Errorf("PushOrigin = %q, %v; want %q, %v", url, def, tc.url, tc.def)
			}
		})
	}
	t.Run("no checkout", func(t *testing.T) {
		t.Parallel()
		if url, def := PushOrigin(t.TempDir()); url != "" || def {
			t.Errorf("PushOrigin = %q, %v; want none", url, def)
		}
	})
	t.Run("config.worktree", func(t *testing.T) {
		t.Parallel()
		top := t.TempDir()
		writeCheckout(t, top, origin)
		if err := os.WriteFile(filepath.Join(top, ".git", "config.worktree"), []byte("[remote \"origin\"]\n\tpushurl = x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if url, _ := PushOrigin(top); url != "" {
			t.Errorf("PushOrigin = %q; want none: a worktree's own configuration could move it", url)
		}
	})
}

// A session pushes from a checkout only when its origin is the
// project's: a worktree of the project, never a clone of another
// repository the session went into.
func TestSessionPushOrigin(t *testing.T) {
	t.Parallel()
	project, same, other := t.TempDir(), t.TempDir(), t.TempDir()
	writeCheckout(t, project, originConfig)
	writeCheckout(t, same, originConfig)
	writeCheckout(t, other, "[remote \"origin\"]\n\turl = https://github.com/alice/other\n")
	for _, tc := range []struct {
		name, top, project, want string
	}{
		{"the project", project, project, originURLForTests},
		{"no project", other, "", "https://github.com/alice/other"},
		{"the project's origin", same, project, originURLForTests},
		{"another origin", other, project, ""},
	} {
		if got, _ := SessionPushOrigin(tc.top, tc.project); got != tc.want {
			t.Errorf("%s: %q; want %q", tc.name, got, tc.want)
		}
	}
}
