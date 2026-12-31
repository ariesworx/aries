package doctor

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/agentsetup"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/proto"
)

// writeCopy takes this session's copy of the policy, as the
// SessionStart hook does.
func writeCopy(t *testing.T, f *fixture) {
	t.Helper()
	path, err := guard.SnapshotPath(f.env[offline.EnvDataDir], f.env["CLAUDE_CODE_SESSION_ID"])
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.WriteSnapshot(path, guard.Snapshot(guard.Desktop, nil, false)); err != nil {
		t.Fatal(err)
	}
}

func TestMCPStep(t *testing.T) {
	t.Parallel()
	const entry = `{"mcpServers":{"aries":{"command":"aries","args":["mcp"]}}}`
	tests := []struct {
		name string
		set  func(t *testing.T, f *fixture)
		want check
	}{
		{"none", func(*testing.T, *fixture) {},
			check{status: Fail, found: []string{"no aries entry"}, fixes: []string{"person restart"}}},
		{"the checkout's .mcp.json", func(t *testing.T, f *fixture) { writeFile(t, f.repo, ".mcp.json", entry) },
			check{status: OK, found: []string{filepath.Join(f0, ".mcp.json")}}},
		{"user scope", func(t *testing.T, f *fixture) { writeFile(t, f.home, ".claude.json", entry) },
			check{status: OK, found: []string{"user scope"}}},
		{"local scope", func(t *testing.T, f *fixture) {
			writeFile(t, f.home, ".claude.json", `{"projects":{`+jsonString(f.repo)+`:`+entry+`}}`)
		}, check{status: OK, found: []string{"local scope"}}},
		{"two scopes", func(t *testing.T, f *fixture) {
			writeFile(t, f.repo, ".mcp.json", entry)
			writeFile(t, f.home, ".claude.json", entry)
		}, check{status: Note, found: []string{"user scope and in", "Conflicting scopes", "harmless"}}},
		{"user scope without -C outside a checkout", func(t *testing.T, f *fixture) {
			writeFile(t, f.home, ".claude.json", entry)
			f.in.Cwd = t.TempDir()
		}, check{status: Fail, found: []string{"without -C"}, fixes: []string{"person restart", "person restart"}}},
		{"user scope with -C outside a checkout", func(t *testing.T, f *fixture) {
			writeFile(t, f.home, ".claude.json", `{"mcpServers":{"aries":{"command":"aries","args":["-C",`+jsonString(f.repo)+`,"mcp"]}}}`)
			f.in.Cwd = t.TempDir()
		}, check{status: OK, found: []string{"user scope"}}},
		{"Codex's config", func(t *testing.T, f *fixture) {
			f.in.Harness = ""
			f.env["CODEX_THREAD_ID"] = "t-1"
			writeFile(t, f.repo, ".codex/config.toml", "[mcp_servers.aries]\ncommand = \"aries\"\nargs = [\"mcp\"]\n")
		}, check{status: OK, found: []string{"config.toml"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newClaudeFixture(t)
			f.writeConfig("project: " + testProject + "\nserver:\n  url: https://aries.example.com\n")
			tc.set(t, f)
			r, _, _ := f.run()
			tc.want.found = replaceAll(tc.want.found, f0, f.repo)
			tc.want.test(t, r, "mcp")
		})
	}
}

// f0 stands for the fixture's checkout in a test table made before it.
const f0 = "\x00repo"

func replaceAll(ws []string, from, to string) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = strings.ReplaceAll(w, from, to)
	}
	return out
}

func jsonString(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}

func TestApprovalStep(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		claude string // ~/.claude.json's project entry, "" for no file
		want   check
	}{
		{"no record", "", check{status: Note}},
		{"approved", `{"enabledMcpjsonServers":["aries"]}`, check{status: OK, found: []string{"approved"}}},
		{"turned off", `{"disabledMcpjsonServers":["aries"]}`, check{status: Warn, found: []string{"turned off"}, fixes: []string{"person restart"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newClaudeFixture(t)
			f.setUpClaude()
			if tc.claude != "" {
				writeFile(t, f.home, ".claude.json", `{"projects":{`+jsonString(f.repo)+`:`+tc.claude+`}}`)
			}
			r, _, _ := f.run()
			tc.want.test(t, r, "approval")
		})
	}
}

func TestHookStep(t *testing.T) {
	t.Parallel()
	f := newClaudeFixture(t)
	r, _, _ := f.run()
	check{status: Warn, found: []string{"no SessionStart hook runs aries prime from " + strconv.Quote(f.repo)}, fixes: []string{"person restart"}}.test(t, r, "hook")

	f.setUpClaude()
	r, _, _ = f.run()
	check{status: OK, found: []string{filepath.Join(".claude", "settings.json")}}.test(t, r, "hook")

	g := newFixture(t)
	writeFile(t, g.home, ".claude/settings.json", `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":`+jsonString(g.exe+" prime --hook")+`}]}]}}`)
	r, _, _ = g.run()
	check{status: OK}.test(t, r, "hook")

	r, _, _ = newFixture(t).run()
	check{status: Note, found: []string{"mcp__aries__"}}.test(t, r, "loaded")
}

// TestHookStepDir pins that doctor reads the hooks `aries setup
// claude-code --global --dir DIR --write` writes, which run aries with
// -C DIR: DIR this checkout's is its hook, and another is not.
func TestHookStepDir(t *testing.T) {
	t.Parallel()
	// userHooks is what setup's --global --dir writes in the user's
	// settings for dir.
	userHooks := func(t *testing.T, dir string) string {
		t.Helper()
		e := agentsetup.DefaultEntry
		e.Dir = dir
		for _, tg := range agentsetup.Agents["claude-code"].DirTargets() {
			if tg.Kind != agentsetup.KindHook {
				continue
			}
			b, _, err := tg.Apply(nil, e)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		t.Fatal("claude-code has no user-scope hook target")
		return ""
	}
	const other = "/home/alice/other app"
	tests := []struct {
		name string
		set  func(t *testing.T, f *fixture)
		want check
	}{
		{"user scope, -C this checkout", func(t *testing.T, f *fixture) {
			writeFile(t, f.home, ".claude/settings.json", userHooks(t, f.repo))
		}, check{status: OK, found: []string{filepath.Join("~", ".claude", "settings.json")}}},
		{"user scope, -C another directory", func(t *testing.T, f *fixture) {
			writeFile(t, f.home, ".claude/settings.json", userHooks(t, other))
		}, check{status: Warn, found: []string{other, "not this checkout", f0}, fixes: []string{"person restart"}}},
		{"the project's hook", func(_ *testing.T, f *fixture) { f.setUpClaude() }, check{status: OK, found: []string{filepath.Join(".claude", "settings.json")}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newClaudeFixture(t)
			tc.set(t, f)
			r, _, _ := f.run()
			tc.want.found = replaceAll(tc.want.found, f0, f.repo)
			tc.want.test(t, r, "hook")
			if tc.want.status != Warn {
				return
			}
			want := `run aries setup claude-code --global --dir "` + f.repo + `" --write`
			if fx := step(t, r, "hook").Fixes; len(fx) != 1 || fx[0].Fix != want {
				t.Errorf("hook fixes = %+v, want one: %q", fx, want)
			}
		})
	}
}

// gitRepo makes a checkout whose origin's main has the policy file
// policy, or none when it is "".
func gitRepo(t *testing.T, policy string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	origin, work := t.TempDir(), t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		gitIn(t, dir, args...)
	}
	git(origin, "init", "--quiet", "--bare", "-b", "main")
	git(work, "init", "--quiet", "-b", "main")
	writeFile(t, work, "README", "a checkout\n")
	if policy != "" {
		writeFile(t, work, ".aries/guard.yaml", policy)
	}
	git(work, "add", ".")
	git(work, "-c", "user.name=alice", "-c", "user.email=alice@example.com", "commit", "--quiet", "-m", "start")
	git(work, "remote", "add", "origin", origin)
	git(work, "push", "--quiet", "origin", "main")
	return work
}

// gitIn runs git in dir, failing the test if it fails.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // git, with the test's own arguments
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// apiDenied is a policy that denies gh api, with a fix that suggests
// commands a cloud session refuses. The guard still lets through it the
// reads of the form gh fills in ('repos/{owner}/{repo}/…'), checked as
// the commands they stand for.
const apiDenied = `version: 1
deny:
  - run: gh pr merge
    fix: "merges are the coordinator's"
  - run: gh api
    fix: "gh api is not allowed: use gh pr view, gh pr checks or gh run view"
`

// checksDenied is apiDenied that also denies gh pr checks, and so the
// read of the checks through gh api, which stands for it.
const checksDenied = apiDenied + `  - run: gh pr checks
    fix: "the coordinator reads CI"
`

func TestGuardStep(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		policy  string
		env     map[string]string
		session bool // this session's copy of the policy was taken
		want    check
	}{
		{"no policy file", "", nil, false, check{status: OK, found: []string{"built-in rules"}}},
		{"gh api denied, on a laptop", apiDenied, nil, false, check{status: OK, found: []string{".aries/guard.yaml"}}},
		{"gh api denied, in a cloud session: its reads of the checkout's repository pass", apiDenied, map[string]string{"CLAUDE_CODE_REMOTE": "true"}, false,
			check{status: OK}},
		{"gh api and gh pr checks denied, in a cloud session", checksDenied, map[string]string{"CLAUDE_CODE_REMOTE": "true"}, false,
			check{status: Warn, found: []string{"no allowed way to read CI checks in this session: .aries/guard.yaml deny 2 refuses \"gh api\", and its fix (gh pr checks) needs GraphQL, which this session refuses"},
				fixes: []string{"person stop"}}},
		{"no copy for this session", "", map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}, false,
			check{status: Warn, found: []string{"this session has no copy of the policy"}, fixes: []string{"agent retry", "person restart"}}},
		{"this session's copy", "", map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}, true, check{status: OK}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newClaudeFixture(t)
			f.repo = gitRepo(t, tc.policy)
			f.in.Dir, f.in.Cwd = f.repo, f.repo
			for k, v := range tc.env {
				f.env[k] = v
			}
			if tc.session {
				writeCopy(t, f)
			}
			r, _, _ := f.run()
			tc.want.test(t, r, "guard")
		})
	}

	// A pushurl makes the guard refuse every push: a person mends it.
	pf := newClaudeFixture(t)
	pf.repo = gitRepo(t, "")
	pf.in.Dir, pf.in.Cwd = pf.repo, pf.repo
	gitIn(t, pf.repo, "config", "remote.origin.pushurl", "https://example.com/alice/other.git")
	pr, _, _ := pf.run()
	check{status: Warn, found: []string{"could send a push to origin somewhere else"}, fixes: []string{"person restart"}}.test(t, pr, "guard")

	f := newClaudeFixture(t)
	f.repo = gitRepo(t, "")
	f.in.Dir, f.in.Cwd = f.repo, f.repo
	gitIn(t, f.repo, "update-ref", "-d", "refs/remotes/origin/main")
	r, _, _ := f.run()
	check{status: Warn, found: []string{`"origin/main" is not here`}, fixes: []string{"agent retry", "person restart"}}.test(t, r, "guard")
	gitIn(t, f.repo, "remote", "remove", "origin")
	r, _, _ = f.run()
	check{status: Warn, found: []string{"no remote named origin"}, not: []string{"is not here"}, fixes: []string{"person restart"}}.test(t, r, "guard")
	if fx := step(t, r, "guard").Fixes; len(fx) != 1 || strings.Contains(fx[0].Fix, "git fetch") {
		t.Errorf("guard with no origin: fixes %+v, want one, adding the remote, and no fetch", fx)
	}
	f.in.Dir, f.in.Cwd = t.TempDir(), t.TempDir()
	r, _, _ = f.run()
	check{status: Note, found: []string{"not in a git repository"}}.test(t, r, "guard")
}

func TestPermissionsStep(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		file  string // relative to the checkout, or ~/ for the home
		rules string
		cloud bool
		want  check
	}{
		{"none", "", "", false, check{status: Note, found: []string{"classifier"}}},
		{"gh api denied, gh pr allowed", ".claude/settings.json", `["Bash(gh api *)"]`, false, check{status: Note}},
		{"gh api denied in a cloud session", ".claude/settings.json", `["Bash(gh api *)"]`, true,
			check{status: Warn, found: []string{"Bash(gh api *)", filepath.Join(".claude", "settings.json"), "read CI checks"}, fixes: []string{"person stop"}}},
		{"aries lock denied, in the home's settings", "~/.claude/settings.json", `["Bash(aries lock:*)"]`, false,
			check{status: Warn, found: []string{"Bash(aries lock:*)", "take a lock"}, fixes: []string{"person stop"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newClaudeFixture(t)
			if tc.cloud {
				f.env["CLAUDE_CODE_REMOTE"] = "true"
			}
			switch {
			case strings.HasPrefix(tc.file, "~/"):
				writeFile(t, f.home, tc.file[2:], `{"permissions":{"deny":`+tc.rules+`}}`)
			case tc.file != "":
				writeFile(t, f.repo, tc.file, `{"permissions":{"deny":`+tc.rules+`}}`)
			}
			r, _, _ := f.run()
			tc.want.test(t, r, "permissions")
		})
	}
}

func TestGitStep(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		set  func(f *fixture)
		want check
	}{
		{"in git's config", func(*fixture) {}, check{status: OK, found: []string{"set"}}},
		{"in the environment", func(f *fixture) {
			f.env["GIT_AUTHOR_NAME"], f.env["GIT_AUTHOR_EMAIL"] = "Alice", "alice@example.com"
			f.in.Run = nil
		}, check{status: OK, found: []string{"set"}, not: []string{"Alice", "alice@example.com"}}},
		{"none", func(f *fixture) { f.fail["git -C "+f.repo+" config user.email"] = true },
			check{status: Warn, found: []string{"not set"}, fixes: []string{"person restart"}}},
		{"a committer override in a cloud session", func(f *fixture) {
			f.env["CLAUDE_CODE_REMOTE"], f.env["GIT_COMMITTER_EMAIL"] = "true", "bot@example.com"
		}, check{status: Warn, found: []string{"GIT_COMMITTER_EMAIL is set"}, not: []string{"bot@example.com"}, fixes: []string{"person restart"}}},
		{"a committer override on a laptop", func(f *fixture) { f.env["GIT_COMMITTER_EMAIL"] = "bot@example.com" }, check{status: OK}},
		{"-C names no directory: git's config is read from the start directory", func(f *fixture) {
			f.in.Dir, f.in.DirGiven = "/nonexistent/dir", true
			// git -C fails in a directory that does not exist.
			f.fail["git -C /nonexistent/dir config user.name"] = true
			f.fail["git -C /nonexistent/dir config user.email"] = true
		}, check{status: OK, found: []string{"author set in git's config"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			tc.set(f)
			r, _, _ := f.run()
			tc.want.test(t, r, "git")
		})
	}
}

func TestGhStep(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		set  func(f *fixture)
		want check
	}{
		{"signed in", func(*fixture) {}, check{status: OK}},
		{"not on PATH", func(f *fixture) { delete(f.paths, "gh") }, check{status: Warn, found: []string{"not on PATH"}, fixes: []string{"person restart"}}},
		{"signed out", func(f *fixture) { f.fail["gh auth status"] = true }, check{status: Warn, found: []string{"not signed in"}, fixes: []string{"person restart"}}},
		{"no program run here", func(f *fixture) { f.in.Run = nil }, check{status: Skip}},
		{"signed out in a cloud session", func(f *fixture) {
			f.fail["gh auth status"] = true
			f.env["CLAUDE_CODE_REMOTE"] = "true"
		}, check{status: Note, found: []string{"gh auth status fails here", "gh api calls may still work"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			tc.set(f)
			r, _, _ := f.run()
			tc.want.test(t, r, "gh")
		})
	}
}

// TestGhFixCloud pins that gh's fixes offer connecting GitHub to the
// cloud environment in a cloud session alone.
func TestGhFixCloud(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		cloud     bool
		signedOut bool
		want      string
	}{
		{"not on PATH, on a laptop", false, false, "install gh"},
		{"not on PATH, in a cloud session", true, false, "install gh, or connect GitHub to the cloud environment"},
		{"signed out, on a laptop", false, true, "run gh auth login"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newClaudeFixture(t)
			if tc.cloud {
				f.env["CLAUDE_CODE_REMOTE"] = "true"
			}
			if tc.signedOut {
				f.fail["gh auth status"] = true
			} else {
				delete(f.paths, "gh")
			}
			r, _, _ := f.run()
			if s := step(t, r, "gh"); len(s.Fixes) != 1 || s.Fixes[0].Fix != tc.want {
				t.Errorf("gh fixes = %+v, want one: %q", s.Fixes, tc.want)
			}
		})
	}
}

// TestNoSecrets plants what doctor must never print, in text or JSON: a
// private key file's contents, a sign-in's token, and the values of
// GIT_AUTHOR_EMAIL, ARIES_KEY and a proxy URL with credentials; over
// HTTPS and SSH, and where access relays the server's refusal.
func TestNoSecrets(t *testing.T) {
	t.Parallel()
	const (
		token  = "tok-PLANTED-0123456789"
		email  = "planted-author@example.com"
		ariesK = "PLANTED-ARIES-KEY-VALUE"
		proxy  = "http://bob:PLANTEDpw@proxy.example.com:3128" //nolint:gosec // a planted stand-in, which the test checks is never printed
	)
	refusal := proto.Errf(proto.CodeForbidden, "ask a project admin to add alice", "alice is not a member of project p")
	for _, mode := range []string{"https", "unreachable", "ssh", "refused over https", "refused over ssh"} {
		f := newFixture(t)
		var url string
		if strings.HasSuffix(mode, "ssh") {
			f.serveSSH()
		} else {
			url = f.serveHTTPS("corp").url
		}
		keyText, _ := newKey(t, filepath.Join(f.home, "agent_key"))
		f.env["ARIES_KEY_FILE"] = filepath.Join(f.home, "agent_key")
		f.env["GIT_AUTHOR_EMAIL"], f.env["GIT_AUTHOR_NAME"] = email, "Planted Name"
		f.env["ARIES_KEY"] = ariesK
		f.env["HTTPS_PROXY"] = proxy
		f.env["CLAUDE_CODE_REMOTE"] = "true"
		if url != "" {
			f.keepSignIn(url, "corp", token, time.Now().Add(time.Hour))
		}
		if mode == "unreachable" {
			f.writeConfig("project: " + testProject + "\nserver:\n  url: https://127.0.0.1:1\nkey: id_ed25519\n")
		}
		if strings.HasPrefix(mode, "refused") {
			f.refuse = refusal
		}
		r, text, doc := f.run()
		if strings.HasPrefix(mode, "refused") {
			if s := step(t, r, "access"); s.Status != Fail || !strings.Contains(s.Found, refusal.Message) || len(s.Fixes) != 1 || !strings.Contains(s.Fixes[0].Fix, refusal.Fix) {
				t.Errorf("%s: access = %s %q, fixes %v, want it to relay the server's refusal", mode, s.Status, s.Found, s.Fixes)
			}
		}
		planted := []string{token, email, "Planted Name", ariesK, "PLANTEDpw", "proxy.example.com"}
		for line := range strings.Lines(keyText) {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "-----") {
				planted = append(planted, line)
			}
		}
		for _, p := range planted {
			if strings.Contains(text, p) || strings.Contains(doc, p) {
				t.Errorf("%s: output holds %q:\n%s\n%s", mode, p, text, doc)
			}
		}
	}
	if _, err := os.Stat("testdata/names.golden"); err != nil {
		t.Errorf("testdata/names.golden: %v", err)
	}
}
