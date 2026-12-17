package cli

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/agentsetup"
	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/guard"
)

const testConfig = "project: 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f\nserver:\n  host: aries.example.com\n  host_key: SHA256:et6CqkKsyU2BxzA7Ws+V18rXrtM9Gj6dk1/m0C5TqvU\n"

// repoWithConfig is a repository root holding .aries.yaml, and a
// subdirectory to run from.
func repoWithConfig(t *testing.T) (root, sub string) {
	t.Helper()
	root = t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".aries.yaml"), []byte(testConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	sub = filepath.Join(root, "src")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	return root, sub
}

func runIn(t *testing.T, home string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(t.Context(), args, Env{Stdout: &out, Stderr: &errb,
		Getenv: func(string) string { return "" }, Version: "v0.3.0",
		UserHomeDir: func() (string, error) { return home, nil }})
	return code, out.String(), errb.String()
}

// snapshot reads every file under dir, and where each link points.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 { // recorded, never followed
			target, err := os.Readlink(p)
			files[p] = "-> " + target
			return err
		}
		b, err := os.ReadFile(p) //nolint:gosec // a test's own temp files
		files[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// `aries setup claude-code --check` notes, after the files it found
// registered, that the tools load only in a session started in the
// checkout, and what to do on a session on several repositories
// (ar-auy3npup). A harness without that note prints none.
func TestSetupCheckNotesWhereTheToolsLoad(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent string
		want  []string
	}{
		{"claude-code", []string{"only in a session started in this checkout", "parent directory", "--global --dir"}},
		{"codex", nil},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			t.Parallel()
			_, sub := repoWithConfig(t)
			home := t.TempDir()
			if code, out, errb := runIn(t, home, "-C", sub, "setup", tc.agent, "--write"); code != ExitOK {
				t.Fatalf("write: exit %d\n%s%s", code, out, errb)
			}
			code, out, errb := runIn(t, home, "-C", sub, "setup", tc.agent, "--check")
			if code != ExitOK {
				t.Fatalf("check: exit %d\n%s%s", code, out, errb)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("check lacks %q:\n%s", w, out)
				}
			}
			if tc.want == nil && strings.Count(out, "\n") != strings.Count(out, ": registered\n") {
				t.Errorf("check printed more than its files:\n%s", out)
			}
		})
	}
}

func TestSetupWriteIsIdempotent(t *testing.T) {
	t.Parallel()
	// files maps each file setup writes to a string it must hold; parts
	// is how many parts setup reports, when a file holds two; note is in
	// the output of the first write and the printed snippets.
	for _, agent := range []struct {
		name  string
		files map[string]string
		parts int
		note  string
	}{
		{name: "claude-code", files: map[string]string{".mcp.json": `"type": "stdio"`, "CLAUDE.md": "<!-- aries:begin -->",
			".claude/settings.json": `"command": "out=$(aries guard --hook) `}, parts: 4, note: "approve"},
		{name: "codex", files: map[string]string{".codex/config.toml": "[mcp_servers.aries]", "AGENTS.md": "<!-- aries:end -->",
			".codex/hooks.json": `"command": "aries prime --hook=codex"`}, parts: 4, note: "/hooks"},
		{name: "gemini", files: map[string]string{".gemini/settings.json": `"command": "aries prime --hook=gemini"`, "GEMINI.md": "`prime`"},
			parts: 3, note: "trusted folder"},
		{name: "cursor", files: map[string]string{".cursor/mcp.json": `"mcpServers"`, ".cursor/rules/aries.mdc": "alwaysApply: true",
			".cursor/hooks.json": `"command": "aries prime --hook=cursor"`}, note: "Settings › MCP"},
		{name: "vscode", files: map[string]string{".vscode/mcp.json": `"servers"`, ".github/copilot-instructions.md": "`finish`",
			".github/hooks/aries.json": `"command": "aries prime --hook=vscode"`}, note: "Preview"},
		{name: "junie", files: map[string]string{".junie/mcp/mcp.json": `"ARIES_HARNESS": "junie"`, "AGENTS.md": "`start`"},
			note: "--global"},
		{name: "jetbrains", files: map[string]string{".aiassistant/rules/aries.md": "apply: always"},
			note: `"ARIES_HARNESS": "jetbrains"`},
	} {
		t.Run(agent.name, func(t *testing.T) {
			root, sub := repoWithConfig(t)
			home := t.TempDir()
			parts := agent.parts
			if parts == 0 {
				parts = len(agent.files)
			}

			// Without --write nothing is written; the output shows every file.
			code, out, errb := runIn(t, home, "-C", sub, "setup", agent.name)
			if code != ExitOK || !strings.Contains(out, "--write") || !strings.Contains(out, agent.note) {
				t.Fatalf("print: exit %d\n%s%s", code, out, errb)
			}
			for f, want := range agent.files {
				if !strings.Contains(out, "# ") || !strings.Contains(out, f) || !strings.Contains(out, want) {
					t.Fatalf("print lacks %s (%s):\n%s", f, want, out)
				}
			}
			if code, _, errb := runIn(t, home, "-C", sub, "setup", agent.name, "--check"); code != ExitFailure ||
				!strings.Contains(errb, "fix: run `aries setup "+agent.name+" --write`") {
				t.Fatalf("check before write: exit %d %s", code, errb)
			}
			if len(snapshot(t, root)) != 1 {
				t.Fatal("printing wrote a file")
			}

			code, out, errb = runIn(t, home, "-C", sub, "setup", agent.name, "--write")
			if code != ExitOK || strings.Count(out, ": added\n") != parts || !strings.Contains(out, agent.note) {
				t.Fatalf("write: exit %d\n%s%s", code, out, errb)
			}
			first := snapshot(t, root)
			if len(first) != 1+len(agent.files) {
				t.Fatalf("wrote %d files, want %d", len(first)-1, len(agent.files))
			}
			for f, want := range agent.files {
				if b := first[filepath.Join(root, filepath.FromSlash(f))]; !strings.Contains(b, want) {
					t.Fatalf("%s:\n%s", f, b)
				}
			}
			code, out, _ = runIn(t, home, "-C", sub, "setup", agent.name, "--write")
			if code != ExitOK || strings.Count(out, ": unchanged\n") != parts {
				t.Fatalf("second write: exit %d %s", code, out)
			}
			sameFiles(t, first, snapshot(t, root))
			if code, out, errb := runIn(t, home, "-C", sub, "setup", agent.name, "--check"); code != ExitOK ||
				strings.Count(out, ": registered\n") != parts {
				t.Fatalf("check: %d %s %s", code, out, errb)
			}
			if len(snapshot(t, home)) != 0 {
				t.Fatal("wrote to the home directory without --global")
			}
			if code, out, _ := runIn(t, home, "-C", sub, "setup", agent.name, "--remove"); code != ExitOK ||
				strings.Count(out, ": removed\n") != parts {
				t.Fatalf("remove: %d %s", code, out)
			}
			// A file that held only Aries's part is gone; the configs stay.
			for f := range agent.files {
				_, err := os.Stat(filepath.Join(root, filepath.FromSlash(f)))
				own := strings.HasSuffix(f, ".md") || strings.HasSuffix(f, ".mdc") || f == ".github/hooks/aries.json"
				if gone := errors.Is(err, fs.ErrNotExist); gone != own {
					t.Errorf("%s after remove: %v", f, err)
				}
			}
			removed := snapshot(t, root)
			if code, out, _ := runIn(t, home, "-C", sub, "setup", agent.name, "--remove"); code != ExitOK ||
				strings.Count(out, ": unchanged\n") != parts {
				t.Fatalf("second remove: %d %s", code, out)
			}
			sameFiles(t, removed, snapshot(t, root))
		})
	}
}

func sameFiles(t *testing.T, a, b map[string]string) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("files changed: %v vs %v", a, b)
	}
	for p, c := range a {
		if b[p] != c {
			t.Fatalf("%s changed:\n%s\n---\n%s", p, c, b[p])
		}
	}
}

// Older installs upgrade: one from before usage capture has the
// SessionStart hook alone, and one from its first release runs
// SessionEnd async. --check names the hooks to fix and the fix; --write
// fixes them, reporting the hook file updated and nothing else changed,
// and is then idempotent; --remove takes every Aries hook out.
func TestSetupUpgradesHooks(t *testing.T) {
	t.Parallel()
	sync := ",\n" + `            "timeout": 10`
	tests := []struct {
		name string
		old  func(current string) string
		hint string
		// guard is what the write does to the guard's part: an install
		// from before the guard gains it.
		guard string
	}{
		{name: "prime only", hint: "(Stop, SubagentStop and SessionEnd hooks), .claude/settings.json (the guard's PreToolUse hook; " + strconv.Itoa(len(guard.Coarse(guard.BuiltinPolicy()))) + " permissions.deny rules of .aries/guard.yaml)",
			guard: "added", old: func(string) string {
				return `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "aries prime --hook"}]}]}}`
			}},
		{name: "async SessionEnd", hint: "(SessionEnd hook)", guard: "unchanged", old: func(current string) string {
			return strings.Replace(current, sync, ",\n"+`            "async": true,`+"\n"+`            "timeout": 30`, 1)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root, sub := repoWithConfig(t)
			home := t.TempDir()
			if code, out, errb := runIn(t, home, "-C", sub, "setup", "claude-code", "--write"); code != ExitOK {
				t.Fatalf("write: exit %d\n%s%s", code, out, errb)
			}
			settings := filepath.Join(root, ".claude", "settings.json")
			current, err := os.ReadFile(settings) //nolint:gosec // the test's temp repository
			if err != nil || !strings.Contains(string(current), sync) {
				t.Fatalf("settings lack a synchronous SessionEnd hook: %v\n%s", err, current)
			}
			if err := os.WriteFile(settings, []byte(tc.old(string(current))), 0o600); err != nil {
				t.Fatal(err)
			}
			code, _, errb := runIn(t, home, "-C", sub, "setup", "claude-code", "--check")
			// This repository has no guard policy, which setup says first
			// (setup_policy_test.go); what follows is the check's own.
			if i := strings.Index(errb, "aries: aries is not set up"); i > 0 && strings.HasPrefix(errb, "aries: warning: ") {
				errb = errb[i:]
			}
			if want := "aries: aries is not set up for Claude Code in .claude/settings.json " + tc.hint + "\n" +
				"fix: run `aries setup claude-code --write`\n"; code != ExitFailure || errb != want {
				t.Fatalf("check of the old install: exit %d\n%s\nwant %d\n%s", code, errb, ExitFailure, want)
			}
			code, out, errb := runIn(t, home, "-C", sub, "setup", "claude-code", "--write")
			if want := ".mcp.json: unchanged\nCLAUDE.md: unchanged\n.claude/settings.json (hook): updated\n.claude/settings.json (guard): " + tc.guard + "\n"; code != ExitOK || out != want {
				t.Fatalf("upgrade write: exit %d\n%s%s\nwant\n%s", code, out, errb, want)
			}
			first := snapshot(t, root)
			if b := first[settings]; b != string(current) {
				t.Fatalf("settings after the upgrade:\n%s\nwant\n%s", b, current)
			}
			if code, out, _ := runIn(t, home, "-C", sub, "setup", "claude-code", "--write"); code != ExitOK || strings.Count(out, ": unchanged\n") != 4 {
				t.Fatalf("second write: exit %d %s", code, out)
			}
			sameFiles(t, first, snapshot(t, root))
			if code, _, errb := runIn(t, home, "-C", sub, "setup", "claude-code", "--check"); code != ExitOK {
				t.Fatalf("check after the upgrade: exit %d %s", code, errb)
			}
			if code, _, errb := runIn(t, home, "-C", sub, "setup", "claude-code", "--remove"); code != ExitOK {
				t.Fatalf("remove: exit %d %s", code, errb)
			}
			// Claude Code's settings file is the person's: emptied, it is kept.
			if b, err := os.ReadFile(settings); err != nil || string(b) != "{}\n" { //nolint:gosec // the test's temp repository
				t.Errorf("settings after remove = %q, %v; want {} with every aries hook gone", b, err)
			}
		})
	}
}

// Setup adds its parts to files that hold other things, and removing them
// gives the files back as they were.
func TestSetupKeepsOtherContent(t *testing.T) {
	t.Parallel()
	root, sub := repoWithConfig(t)
	before := map[string]string{
		"CLAUDE.md": "# Project\n\nUse tabs.\n",
		".claude/settings.json": `{
  "permissions": {
    "deny": [
      "Read(./.env)"
    ]
  },
  "hooks": {
    "SessionStart": [
      {
        "matcher": "startup",
        "hooks": [
          {
            "type": "command",
            "command": "echo hi"
          }
        ]
      }
    ]
  }
}
`,
		".mcp.json": `{
  "mcpServers": {
    "figma": {
      "type": "http",
      "url": "https://mcp.example.com"
    }
  }
}
`,
	}
	for f, c := range before {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	orig := snapshot(t, root)
	if code, out, errb := runIn(t, t.TempDir(), "-C", sub, "setup", "claude-code", "--write"); code != ExitOK ||
		strings.Count(out, ": added\n") != 4 {
		t.Fatalf("write: %d %s %s", code, out, errb)
	}
	after := snapshot(t, root)
	for f, c := range before {
		got := after[filepath.Join(root, filepath.FromSlash(f))]
		if f == "CLAUDE.md" && !strings.HasPrefix(got, c+"\n<!-- aries:begin -->\n") {
			t.Errorf("%s:\n%s", f, got)
		}
		for _, keep := range []string{"Use tabs.", "Read(./.env)", `"echo hi"`, `"figma"`} {
			if strings.Contains(c, keep) && !strings.Contains(got, keep) {
				t.Errorf("%s lost %s:\n%s", f, keep, got)
			}
		}
	}
	if st, err := os.Stat(filepath.Join(root, ".mcp.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode not kept: %v %v", st.Mode(), err)
	}
	if code, _, errb := runIn(t, t.TempDir(), "-C", sub, "setup", "claude-code", "--remove"); code != ExitOK {
		t.Fatalf("remove: %d %s", code, errb)
	}
	got := snapshot(t, root)
	for p, c := range orig {
		if filepath.Base(p) == ".mcp.json" {
			continue // keeps an empty mcpServers
		}
		if got[p] != c {
			t.Errorf("%s not restored:\n%s\nwant\n%s", p, got[p], c)
		}
	}
}

func TestSetupGlobal(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	// --global needs no repository.
	code, out, errb := runIn(t, home, "-C", t.TempDir(), "setup", "gemini", "--global", "--write", "--command", "/opt/bin/aries")
	if code != ExitOK || !strings.Contains(out, "added") {
		t.Fatalf("exit %d %s %s", code, out, errb)
	}
	b, err := os.ReadFile(filepath.Join(home, ".gemini", "settings.json")) //nolint:gosec // the test's temp home
	if err != nil || !strings.Contains(string(b), `"command": "/opt/bin/aries"`) {
		t.Fatalf("%s %v", b, err)
	}
}

func TestSetupRefusals(t *testing.T) {
	t.Parallel()
	_, sub := repoWithConfig(t)
	tests := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"setup"}, ExitUsage, "setup needs one agent, or --all: claude-code, claude-desktop, codex, cursor, gemini, jetbrains, junie, vscode"},
		{[]string{"setup", "aider"}, ExitUsage, `unknown agent "aider"`},
		{[]string{"setup", "codex", "--all"}, ExitUsage, "--all takes no agent"},
		{[]string{"setup", "vscode", "--global", "--write"}, ExitFailure, "fix: drop --global"},
		{[]string{"setup", "jetbrains", "--global"}, ExitFailure, "fix: drop --global"},
		{[]string{"setup", "codex", "--write", "--remove"}, ExitUsage, "at most one"},
		{[]string{"-C", t.TempDir(), "setup", "codex", "--write"}, ExitFailure, ".aries.yaml not found"},
	}
	for _, tc := range tests {
		args := tc.args
		if args[0] == "setup" {
			args = append([]string{"-C", sub}, args...)
		}
		code, _, errb := runIn(t, t.TempDir(), args...)
		if code != tc.code || !strings.Contains(errb, tc.want) || !strings.Contains(errb, "fix: ") {
			t.Errorf("%v: exit %d\n%s", tc.args, code, errb)
		}
	}
	bad := filepath.Join(filepath.Dir(sub), ".mcp.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := runIn(t, t.TempDir(), "-C", sub, "setup", "claude-code", "--write"); code != ExitFailure ||
		!strings.Contains(errb, "cannot edit .mcp.json: not JSON") {
		t.Errorf("bad json: exit %d %s", code, errb)
	}
	// One file that cannot be edited leaves all of them alone.
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(filepath.Dir(sub), ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"hooks": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := runIn(t, t.TempDir(), "-C", sub, "setup", "claude-code", "--write"); code != ExitFailure ||
		!strings.Contains(errb, "cannot edit .claude/settings.json: hooks: not a JSON object") {
		t.Errorf("bad settings: exit %d %s", code, errb)
	}
	if files := snapshot(t, filepath.Dir(sub)); len(files) != 2 {
		t.Errorf("a refused setup wrote files: %v", files)
	}
}

func TestSetupGlobalClaudeCode(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	code, out, errb := runIn(t, home, "-C", t.TempDir(), "setup", "claude-code", "--global", "--write")
	if code != ExitOK || strings.Count(out, ": added\n") != 3 || strings.Contains(out, "approve") {
		t.Fatalf("exit %d %s %s", code, out, errb)
	}
	for _, f := range []string{".claude.json", ".claude/CLAUDE.md", ".claude/settings.json"} {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(f))); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// Junie runs hooks only from the home config, so only --global writes one.
func TestSetupGlobalJunie(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	code, out, errb := runIn(t, home, "-C", t.TempDir(), "setup", "junie", "--global", "--write")
	if code != ExitOK || strings.Count(out, ": added\n") != 3 {
		t.Fatalf("exit %d %s %s", code, out, errb)
	}
	b, err := os.ReadFile(filepath.Join(home, ".junie", "config.json")) //nolint:gosec // the test's temp home
	if err != nil || !strings.Contains(string(b), `"command": "aries prime --hook=junie"`) {
		t.Fatalf("%s %v", b, err)
	}
}

// lineOf is the line of out that starts with prefix.
func lineOf(out, prefix string) string {
	for l := range strings.Lines(out) {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

// setup --all sets up every agent in one run. A file two agents share,
// or one agent keeps two parts in, is edited once with both parts, and a
// second run changes nothing.
func TestSetupAll(t *testing.T) {
	t.Parallel()
	root, sub := repoWithConfig(t)
	home := t.TempDir()

	code, out, errb := runIn(t, home, "-C", sub, "setup", "--all")
	if code != ExitOK || len(snapshot(t, root)) != 1 {
		t.Fatalf("print: exit %d, wrote files\n%s%s", code, out, errb)
	}
	for _, name := range []string{"Claude Code", "Codex", "Cursor", "Gemini CLI", "JetBrains AI Assistant", "Junie", "VS Code"} {
		if !strings.Contains(out, "# "+name+": ") {
			t.Errorf("print lacks %s:\n%s", name, out)
		}
	}
	if code, _, errb := runIn(t, home, "-C", sub, "setup", "--all", "--check"); code != ExitFailure ||
		!strings.Contains(errb, "fix: run `aries setup --all --write`") {
		t.Fatalf("check before write: exit %d %s", code, errb)
	}

	code, out, errb = runIn(t, home, "-C", sub, "setup", "--all", "--write")
	if code != ExitOK {
		t.Fatalf("write: exit %d\n%s%s", code, out, errb)
	}
	// One summary per agent, in name order.
	var names []string
	for l := range strings.Lines(out) {
		if name, _, ok := strings.Cut(l, ": "); ok && !strings.HasPrefix(l, " ") {
			names = append(names, name)
		}
	}
	if got := strings.Join(names, " "); got != "claude-code codex cursor gemini jetbrains junie vscode" {
		t.Fatalf("summaries for %s:\n%s", got, out)
	}
	if l := lineOf(out, "codex: "); !strings.Contains(l, "AGENTS.md added") {
		t.Errorf("codex: %s", l)
	}
	if l := lineOf(out, "junie: "); !strings.Contains(l, "AGENTS.md unchanged") {
		t.Errorf("junie: %s", l)
	}
	first := snapshot(t, root)
	agents := first[filepath.Join(root, "AGENTS.md")]
	if strings.Count(agents, "<!-- aries:begin -->") != 1 {
		t.Errorf("AGENTS.md:\n%s", agents)
	}
	gemini := first[filepath.Join(root, ".gemini", "settings.json")]
	if !strings.Contains(gemini, `"mcpServers"`) || !strings.Contains(gemini, `"SessionStart"`) {
		t.Errorf(".gemini/settings.json lost a part:\n%s", gemini)
	}
	if len(snapshot(t, home)) != 0 {
		t.Fatal("wrote to the home directory without --global")
	}

	code, out, _ = runIn(t, home, "-C", sub, "setup", "--all", "--write")
	if code != ExitOK || strings.Contains(out, "added") || strings.Contains(out, "updated") {
		t.Fatalf("second write: exit %d\n%s", code, out)
	}
	sameFiles(t, first, snapshot(t, root))
	// A line per agent, and Claude Code's note of where the tools load.
	if code, out, errb := runIn(t, home, "-C", sub, "setup", "--all", "--check"); code != ExitOK || strings.Count(out, "\n") != 8 ||
		!strings.Contains(out, "\n  Claude Code loads .mcp.json") {
		t.Fatalf("check: exit %d\n%s%s", code, out, errb)
	}
	if code, out, errb := runIn(t, home, "--json", "-C", sub, "setup", "--all", "--check"); code != ExitOK || strings.Count(out, "\n") != 1 ||
		!strings.Contains(out, `"agent":"junie"`) {
		t.Fatalf("check --json: exit %d\n%s%s", code, out, errb)
	}

	if code, out, _ := runIn(t, home, "-C", sub, "setup", "--all", "--remove"); code != ExitOK || strings.Contains(out, "added") {
		t.Fatalf("remove: exit %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(root, "AGENTS.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("AGENTS.md after remove: %v", err)
	}
	removed := snapshot(t, root)
	if code, out, _ := runIn(t, home, "-C", sub, "setup", "--all", "--remove"); code != ExitOK || strings.Contains(out, "removed") {
		t.Fatalf("second remove: exit %d\n%s", code, out)
	}
	sameFiles(t, removed, snapshot(t, root))
}

// setup --all --global skips the agents with no home config, saying why.
func TestSetupAllGlobal(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	code, out, errb := runIn(t, home, "-C", t.TempDir(), "setup", "--all", "--global", "--write")
	if code != ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, errb)
	}
	for _, name := range []string{"vscode", "jetbrains"} {
		if l := lineOf(out, name+": "); !strings.Contains(l, "skipped") || !strings.Contains(l, "fix: drop --global") {
			t.Errorf("%s: %q", name, l)
		}
	}
	for _, f := range []string{".claude/settings.json", ".codex/hooks.json", ".cursor/hooks.json", ".gemini/settings.json", ".junie/config.json"} {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(f))); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// The printed snippets say where each agent's session id comes from. With
// no session variable from the harness, aries mcp picks its own: the server
// assigns one only to a client that sends none.
func TestSetupSessionID(t *testing.T) {
	t.Parallel()
	_, sub := repoWithConfig(t)
	const picks = " gives aries mcp none; aries mcp picks its own per process (m-…) unless ARIES_SESSION is set\n"
	const person = " marks none that aries reads: aries run there is the session cli, a person's, unless ARIES_SESSION or ARIES_AGENT is set (docs/agents.md, Sessions)\n"
	for _, tc := range []struct{ agent, want, shell string }{
		{"claude-code", "# session id: read from CLAUDE_CODE_SESSION_ID\n", "# shell commands: session id read from CLAUDE_CODE_SESSION_ID\n"},
		{"codex", "# session id: Codex gives aries mcp CODEX_THREAD_ID when the process has it, and otherwise one id per process (m-…) unless ARIES_SESSION is set\n",
			"# shell commands: session id read from CODEX_THREAD_ID\n"},
		{"gemini", "# session id: Gemini CLI gives aries mcp none of its own; aries mcp uses GEMINI_SESSION_ID when the process has it, or the id a shell command recorded, or one id per run\n",
			"# shell commands: session id read from GEMINI_SESSION_ID when set; otherwise marked by GEMINI_CLI, so each run has its own session (agent-gemini-…), never cli\n"},
		{"cursor", "# session id: Cursor gives aries mcp none of its own; aries mcp uses CURSOR_CONVERSATION_ID when the process has it, or the id a shell command recorded, or one id per run\n",
			"# shell commands: session id read from CURSOR_CONVERSATION_ID when set; otherwise marked by CURSOR_AGENT, so each run has its own session (agent-cursor-…), never cli\n"},
		{"vscode", "# session id: VS Code" + picks, "# shell commands: marked by COPILOT_AGENT, so each run has its own session (agent-copilot-…), never cli\n"},
		{"junie", "# session id: Junie" + picks, "# shell commands: Junie" + person},
		{"jetbrains", "# session id: JetBrains AI Assistant" + picks, "# shell commands: JetBrains AI Assistant" + person},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			code, out, errb := runIn(t, t.TempDir(), "-C", sub, "setup", tc.agent)
			if code != ExitOK || !strings.Contains(out, tc.want) || !strings.Contains(out, tc.shell) {
				t.Errorf("aries setup %s: exit %d, output lacks %q or %q:\n%s%s", tc.agent, code, tc.want, tc.shell, out, errb)
			}
			marker := strings.Contains(out, "[shell_environment_policy.set]\nARIES_AGENT = \"codex\"\n")
			if marker != (tc.agent == "codex") {
				t.Errorf("aries setup %s: prints the ARIES_AGENT marker: %v\n%s", tc.agent, marker, out)
			}
		})
	}
}

// Every harness's shell session variable and marker that setup names is
// one aries reads.
func TestSetupShellVariablesAreRead(t *testing.T) {
	t.Parallel()
	for _, name := range agentsetup.Names() {
		a := agentsetup.Agents[name]
		if a.ShellSession != "" && !slices.Contains(client.SessionEnv, a.ShellSession) {
			t.Errorf("%s: %s is not in client.SessionEnv", name, a.ShellSession)
		}
		if a.ShellMarker != "" && !slices.ContainsFunc(client.AgentMarkers, func(m client.AgentMarker) bool { return m.Env == a.ShellMarker }) {
			t.Errorf("%s: %s is not in client.AgentMarkers", name, a.ShellMarker)
		}
	}
	if agentsetup.AgentEnvVar != client.AgentEnv {
		t.Errorf("agentsetup.AgentEnvVar = %s, client.AgentEnv = %s", agentsetup.AgentEnvVar, client.AgentEnv)
	}
}

// Setup writes the Codex marker beside the MCP entry in one file, and
// --remove takes both out, keeping the person's file.
func TestSetupCodexAgentEnv(t *testing.T) {
	t.Parallel()
	root, sub := repoWithConfig(t)
	cfg := filepath.Join(root, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("model = \"o4\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errb := runIn(t, t.TempDir(), "-C", sub, "setup", "codex", "--write"); code != ExitOK {
		t.Fatalf("write: exit %d\n%s%s", code, out, errb)
	}
	b, err := os.ReadFile(cfg) //nolint:gosec // the test's temp repository
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "[mcp_servers.aries]") || !strings.HasSuffix(string(b), "\n[shell_environment_policy.set]\nARIES_AGENT = \"codex\"\n") {
		t.Fatalf("config.toml after write:\n%s", b)
	}
	if code, out, errb := runIn(t, t.TempDir(), "-C", sub, "setup", "codex", "--check"); code != ExitOK {
		t.Fatalf("check: exit %d\n%s%s", code, out, errb)
	}
	if code, out, errb := runIn(t, t.TempDir(), "-C", sub, "setup", "codex", "--remove"); code != ExitOK {
		t.Fatalf("remove: exit %d\n%s%s", code, out, errb)
	}
	if b, err := os.ReadFile(cfg); err != nil || string(b) != "model = \"o4\"\n" { //nolint:gosec // the test's temp repository
		t.Fatalf("config.toml after remove: %q, %v", b, err)
	}
}
