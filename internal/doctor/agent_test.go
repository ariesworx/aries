package doctor

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/offline"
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
		}, check{status: Fail, found: []string{"without -C"}, fixes: []string{"person restart"}}},
		{"user scope with -C outside a checkout", func(t *testing.T, f *fixture) {
			writeFile(t, f.home, ".claude.json", `{"mcpServers":{"aries":{"command":"aries","args":["-C",`+jsonString(f.repo)+`,"mcp"]}}}`)
			f.in.Cwd = t.TempDir()
		}, check{status: OK, found: []string{"user scope"}}},
		{"Codex's config", func(t *testing.T, f *fixture) {
			f.env["CODEX_THREAD_ID"] = "t-1"
			writeFile(t, f.repo, ".codex/config.toml", "[mcp_servers.aries]\ncommand = \"aries\"\nargs = [\"mcp\"]\n")
		}, check{status: OK, found: []string{"config.toml"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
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
			f := newFixture(t)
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
	f := newFixture(t)
	r, _, _ := f.run()
	check{status: Warn, found: []string{"no SessionStart hook runs aries prime from " + f.repo}, fixes: []string{"person restart"}}.test(t, r, "hook")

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
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // git, with the test's own arguments
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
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
			check{status: Warn, found: []string{"no allowed way to read CI checks in this session: .aries/guard.yaml deny 2 refuses gh api, and its fix (gh pr checks) needs GraphQL, which this session refuses"},
				fixes: []string{"person stop"}}},
		{"no copy for this session", "", map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}, false,
			check{status: Warn, found: []string{"this session has no copy of the policy"}, fixes: []string{"agent retry", "person restart"}}},
		{"this session's copy", "", map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}, true, check{status: OK}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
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

	f := newFixture(t) // .git, and no origin
	r, _, _ := f.run()
	check{status: Warn, found: []string{"origin/main is not here"}, fixes: []string{"agent retry", "person restart"}}.test(t, r, "guard")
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
			f := newFixture(t)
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

// TestNoSecrets plants what doctor must never print, in text or JSON: a
// private key file's contents, a sign-in's token, and the values of
// GIT_AUTHOR_EMAIL, ARIES_KEY and a proxy URL with credentials.
func TestNoSecrets(t *testing.T) {
	t.Parallel()
	const (
		token  = "tok-PLANTED-0123456789"
		email  = "planted-author@example.com"
		ariesK = "PLANTED-ARIES-KEY-VALUE"
		proxy  = "http://bob:PLANTEDpw@proxy.example.com:3128" //nolint:gosec // a planted stand-in, which the test checks is never printed
	)
	for _, reachable := range []bool{true, false} {
		f := newFixture(t)
		s := f.serveHTTPS("corp")
		keyText, _ := newKey(t, filepath.Join(f.home, "agent_key"))
		f.env["ARIES_KEY_FILE"] = filepath.Join(f.home, "agent_key")
		f.env["GIT_AUTHOR_EMAIL"], f.env["GIT_AUTHOR_NAME"] = email, "Planted Name"
		f.env["ARIES_KEY"] = ariesK
		f.env["HTTPS_PROXY"] = proxy
		f.env["CLAUDE_CODE_REMOTE"] = "true"
		f.keepSignIn(s.url, "corp", token, time.Now().Add(time.Hour))
		if !reachable {
			f.writeConfig("project: " + testProject + "\nserver:\n  url: https://127.0.0.1:1\nkey: id_ed25519\n")
		}
		_, text, doc := f.run()
		planted := []string{token, email, "Planted Name", ariesK, "PLANTEDpw", "proxy.example.com"}
		for line := range strings.Lines(keyText) {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "-----") {
				planted = append(planted, line)
			}
		}
		for _, p := range planted {
			if strings.Contains(text, p) || strings.Contains(doc, p) {
				t.Errorf("reachable %t: output holds %q:\n%s\n%s", reachable, p, text, doc)
			}
		}
	}
	if _, err := os.Stat("testdata/names.golden"); err != nil {
		t.Errorf("testdata/names.golden: %v", err)
	}
}
