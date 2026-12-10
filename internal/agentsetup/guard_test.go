package agentsetup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/exectest"
)

// guardOf is the agent's guard target in the project.
func guardOf(t *testing.T, agent string) Target {
	t.Helper()
	for _, tg := range Agents[agent].Targets(false) {
		if tg.Kind == KindGuard {
			return tg
		}
	}
	t.Fatalf("%s has no guard target", agent)
	return Target{}
}

// Claude Code's project settings get the guard as a PreToolUse hook and
// the coarse copy of the policy's denies in permissions.deny, beside the
// person's own rules and hooks, which are kept (docs/design/guard.md §8).
// Applying twice changes nothing; removing takes out what setup wrote
// and nothing else.
func TestGuard(t *testing.T) {
	t.Parallel()
	e := DefaultEntry
	e.Deny = []string{"Bash(gh pr merge *)", "Edit(.mcp.json)"}
	g := guardOf(t, "claude-code")
	in := `{"permissions": {"allow": ["Bash(make *)"], "deny": ["Read(./.env)", "Edit(.mcp.json)"]},
  "hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "lint"}]}]}}`
	want := `{
  "permissions": {
    "allow": [
      "Bash(make *)"
    ],
    "deny": [
      "Read(./.env)",
      "Edit(.mcp.json)",
      "Bash(gh pr merge *)"
    ]
  },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "lint"
          }
        ]
      },
      {
        "matcher": "Bash|Edit|Write|NotebookEdit",
        "hooks": [
          {
            "type": "command",
            "command": ` + string(mustJSON(captureCmd("aries guard --hook")+" || "+guardFallback)) + `,
            "timeout": 5,
            "onFailure": "block"
          }
        ]
      }
    ]
  }
}
`
	if g.Registered([]byte(in), e) {
		t.Fatal("Registered before Apply")
	}
	if got := g.MissingHooks([]byte(in), e); !slices.Equal(got, []string{"PreToolUse"}) {
		t.Errorf("MissingHooks = %v; want [PreToolUse]", got)
	}
	if got := g.MissingDeny([]byte(in), e); !slices.Equal(got, []string{"Bash(gh pr merge *)"}) {
		t.Errorf("MissingDeny = %v", got)
	}
	out, res, err := g.Apply([]byte(in), e)
	if err != nil || res != Added || string(out) != want {
		t.Fatalf("apply: %s %v\n%s\nwant\n%s", res, err, out, want)
	}
	if again, res, err := g.Apply(out, e); err != nil || res != Unchanged || string(again) != string(out) {
		t.Fatalf("second apply: %s %v\n%s", res, err, again)
	}
	if !g.Registered(out, e) || len(g.MissingHooks(out, e)) != 0 || len(g.MissingDeny(out, e)) != 0 {
		t.Fatal("not registered after Apply")
	}

	// A rule the policy gained is out of step until Apply adds it.
	more := e
	more.Deny = append(slices.Clone(e.Deny), "Bash(gh api *)")
	if g.Registered(out, more) {
		t.Error("registered though a deny rule is missing")
	}
	if up, res, err := g.Apply(out, more); err != nil || res != Updated || !strings.Contains(string(up), `"Bash(gh api *)"`) {
		t.Errorf("apply of a new rule: %s %v\n%s", res, err, up)
	}

	// A rule an earlier aries wrote, which would deny what the guard
	// now allows, is taken out unless the policy still renders it.
	old := strings.Replace(string(out), `"Bash(gh pr merge *)"`, `"Bash(gh pr merge *)", "Bash(gh api *)"`, 1)
	if up, res, err := g.Apply([]byte(old), e); err != nil || res != Updated || strings.Contains(string(up), `"Bash(gh api *)"`) {
		t.Errorf("apply over a retired rule: %s %v\n%s", res, err, up)
	}

	rm, res, err := g.Remove(out, e)
	if err != nil || res != Removed {
		t.Fatalf("remove: %s %v", res, err)
	}
	for _, gone := range []string{"guard --hook", "Bash(gh pr merge *)", "Edit(.mcp.json)"} {
		if strings.Contains(string(rm), gone) {
			t.Errorf("remove left %s:\n%s", gone, rm)
		}
	}
	for _, kept := range []string{"Read(./.env)", "Bash(make *)", `"lint"`} {
		if !strings.Contains(string(rm), kept) {
			t.Errorf("remove took the person's %s:\n%s", kept, rm)
		}
	}
	if again, res, _ := g.Remove(rm, e); res != Unchanged || string(again) != string(rm) {
		t.Errorf("second remove: %s", res)
	}
}

// The guard's hook is Claude Code's alone, and the project's: no other
// harness, and no home directory, gets one.
func TestGuardIsClaudeCodeProjects(t *testing.T) {
	t.Parallel()
	for _, name := range Names() {
		for _, global := range []bool{false, true} {
			for _, tg := range Agents[name].Targets(global) {
				if tg.Kind == KindGuard && (name != "claude-code" || global) {
					t.Errorf("%s global=%v has a guard target", name, global)
				}
			}
		}
	}
	snip := guardOf(t, "claude-code").Snippet(Entry{Command: "/opt/star fix/aries", Deny: []string{"Bash(gh api *)"}})
	for _, want := range []string{`"command": "out=$('/opt/star fix/aries' guard --hook) && case `, `2>/dev/null`, `"Bash(gh api *)"`, `"PreToolUse"`} {
		if !strings.Contains(snip, want) {
			t.Errorf("snippet lacks %s:\n%s", want, snip)
		}
	}
}

// guardHookOf is the one guard hook in settings: its command and its
// onFailure.
func guardHookOf(t *testing.T, settings []byte) (command, onFailure string) {
	t.Helper()
	var doc struct {
		Hooks struct {
			PreToolUse []struct {
				Hooks []struct {
					Command   string `json:"command"`
					OnFailure string `json:"onFailure"`
				} `json:"hooks"`
			} `json:"PreToolUse"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(settings, &doc); err != nil {
		t.Fatalf("settings: %v\n%s", err, settings)
	}
	if pre := doc.Hooks.PreToolUse; len(pre) != 1 || len(pre[0].Hooks) != 1 {
		t.Fatalf("settings hold %d PreToolUse groups, want one with one hook:\n%s", len(pre), settings)
	}
	h := doc.Hooks.PreToolUse[0].Hooks[0]
	return h.Command, h.OnFailure
}

// claudeDecides is what Claude Code makes of a PreToolUse hook's run,
// as its Hooks reference has it (docs/design/guard.md §2, §14): exit 0
// applies the JSON printed, or makes no decision when nothing is, or
// when what is printed is not JSON (a non-blocking error, which
// onFailure is not documented to cover); exit 2 blocks; and any other
// exit or a timeout is a failure, which blocks under "onFailure":
// "block" and otherwise lets the call go on. It returns deny, block,
// the decision, or "" for none.
func claudeDecides(exit int, stdout string, timedOut bool, onFailure string) string {
	failed := func() string {
		if onFailure == "block" {
			return "block"
		}
		return ""
	}
	switch {
	case timedOut:
		return failed()
	case exit == 2:
		return "block"
	case exit != 0:
		return failed()
	case strings.TrimSpace(stdout) == "":
		return ""
	}
	var out struct {
		Specific struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(stdout), &out) != nil {
		return "" // printing invalid JSON is a non-blocking error: the call goes on
	}
	return out.Specific.Decision
}

// The guard's hook fails closed (ar-fpg7aoum) in a repository that uses
// the guard, one with .aries/guard.yaml or .aries.yaml at Claude Code's
// project directory, at the top of the repository the hook runs in, or
// at its main worktree's: an aries that is missing, fails (whatever it
// printed first), prints what is not JSON or passes the timeout refuses
// the call. In a repository with neither it fails open where aries
// cannot run, with a line for the person: such a project has no policy
// for the guard to apply.
func TestGuardHookFailsClosed(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("stands in for aries with POSIX shell scripts")
	}
	deny := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}`
	settings, _, err := applyGuard(nil, DefaultEntry, false)
	if err != nil {
		t.Fatal(err)
	}
	command, onFailure := guardHookOf(t, settings)
	if onFailure != "block" {
		t.Errorf("the guard's hook has onFailure %q, want block: a guard that fails must not let the call go on", onFailure)
	}
	type failure struct {
		name string
		// script is the aries on PATH, as a shell script's body; "" puts
		// none there.
		script string
		// timedOut stands for a hook Claude Code stopped at its timeout,
		// which a test does not wait for.
		timedOut bool
		// open is the decision where the repository does not use the
		// guard.
		closed, open     string
		caught, fellBack bool
	}
	allow := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","permissionDecisionReason":"yes"}}`
	// caught marks a run whose decision must hold with no onFailure at
	// all, so it does not rest on Claude Code's reading of a failed hook;
	// the others are failures only onFailure can catch. fellBack marks a
	// run where aries failed and the fallback printed instead.
	failures := []failure{
		{name: "not on PATH", closed: "deny", open: "", caught: true, fellBack: true},
		{name: "predates guard", closed: "deny", open: "", caught: true, fellBack: true,
			script: `echo 'aries: unknown command "guard"' >&2; echo 'fix: run ` + "`aries help`" + ` for the commands' >&2; exit 2`},
		{name: "crashes", closed: "deny", open: "", caught: true, fellBack: true, script: `echo 'panic: runtime error' >&2; exit 2`},
		{name: "exits 1", closed: "deny", open: "", caught: true, fellBack: true, script: `exit 1`},
		{name: "denies, then exits 1", closed: "deny", open: "", caught: true, fellBack: true, script: `printf '%s\n' '` + deny + `'; exit 1`},
		{name: "allows, then exits 1", closed: "deny", open: "", caught: true, fellBack: true, script: `printf '%s\n' '` + allow + `'; exit 1`},
		{name: "prints what is not JSON", closed: "deny", open: "", caught: true, fellBack: true, script: `echo 'panic: runtime error'`},
		{name: "JSON cut short", closed: "deny", open: "", caught: true, fellBack: true, script: `echo '{"hookSpecificOutput":'`},
		{name: "JSON, then more", closed: "deny", open: "", caught: true, fellBack: true, script: `printf '%s\n%s\n' '` + deny + `' 'panic: x'`},
		{name: "times out", closed: "block", open: "block", timedOut: true, script: `exit 0`},
		{name: "denies", closed: "deny", open: "deny", caught: true, script: `printf '%s\n' '` + deny + `'`},
		{name: "allows", closed: "allow", open: "allow", caught: true, script: `printf '%s\n' '` + allow + `'`},
		{name: "no decision", closed: "", open: "", caught: true, script: `exit 0`},
	}
	// Each layout is a repository, and where the hook runs in it. Claude
	// Code sets CLAUDE_PROJECT_DIR for a hook; without it, the hook finds
	// the repository's top, and a linked worktree's main worktree, by git.
	type layout struct {
		name string
		// file is the one that marks the repository as using the guard,
		// at its top; "" for none.
		file string
		// projectDir sets CLAUDE_PROJECT_DIR; else the hook runs in a
		// subdirectory of the repository, or in a linked worktree of it.
		projectDir, worktree bool
		closed               bool
	}
	layouts := []layout{
		{name: "policy file", file: ".aries/guard.yaml", projectDir: true, closed: true},
		{name: "aries project", file: ".aries.yaml", projectDir: true, closed: true},
		{name: "neither", projectDir: true},
		{name: "policy file, subdirectory", file: ".aries/guard.yaml", closed: true},
		{name: "aries project, subdirectory", file: ".aries.yaml", closed: true},
		{name: "aries project, worktree", file: ".aries.yaml", worktree: true, closed: true},
		{name: "neither, subdirectory"},
	}
	for _, l := range layouts {
		for _, tc := range failures {
			t.Run(l.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				r := hookRepo(t, l.file, l.projectDir, l.worktree)
				exit, stdout, stderr := r.run(t, command, tc.script, "Bash")
				want := tc.open
				if l.closed {
					want = tc.closed
				}
				failure := onFailure
				if tc.caught {
					failure = "continue"
				}
				if got := claudeDecides(exit, stdout, tc.timedOut, failure); got != want {
					t.Errorf("sh -c %q exited %d, printed %q: with onFailure %q Claude Code would %q; want %q\nstderr: %s",
						command, exit, stdout, failure, got, want, stderr)
				}
				if tc.fellBack {
					checkFallback(t, stdout, l.closed)
				}
			})
		}
	}

	// The shell cannot tell the tool that called it, so a guard repository
	// refuses the file tools too when aries does not run.
	for _, tool := range []string{"Edit", "Write", "NotebookEdit"} {
		t.Run("policy file/not on PATH/"+tool, func(t *testing.T) {
			t.Parallel()
			r := hookRepo(t, ".aries/guard.yaml", true, false)
			exit, stdout, _ := r.run(t, command, "", tool)
			if got := claudeDecides(exit, stdout, false, "continue"); got != "deny" {
				t.Errorf("%s with no aries: %q; want deny", tool, got)
			}
			checkFallback(t, stdout, true)
		})
	}
}

// checkFallback checks what the fallback printed: one JSON object with a
// one-line message for the person, and, where it refuses, a reason with
// the fix.
func checkFallback(t *testing.T, stdout string, closed bool) {
	t.Helper()
	var out struct {
		Specific struct {
			Reason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
		SystemMessage string `json:"systemMessage"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("the fallback printed %q: %v; want one JSON object", stdout, err)
	}
	msg := out.SystemMessage
	if !strings.Contains(msg, "aries guard did not run") || !strings.Contains(msg, "fix: ") || strings.Contains(msg, "\n") {
		t.Errorf("system message %q; want one line saying the guard did not run, with a fix", msg)
	}
	if r := out.Specific.Reason; closed && (!strings.Contains(r, "fix: ") || !strings.Contains(r, "aries setup claude-code")) {
		t.Errorf("reason %q; want a fix naming aries setup claude-code", r)
	}
}

// hookEnv is where a test runs the guard's hook command: a repository,
// the directory the hook runs in, and Claude Code's project directory,
// if set.
type hookEnv struct {
	dir, projectDir string
	// git is the directory holding a link to git, put on the hook's PATH
	// beside the stand-in aries.
	git string
}

// gitOf runs git with no configuration of the developer's.
func gitOf(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=alice", "-c", "user.email=alice@example.com"}, args...)...) //nolint:gosec // the test's own repository
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// hookRepo makes a git repository with file at its top ("" for none),
// left untracked, and returns where the hook runs: with projectDir, in
// a directory outside it, with CLAUDE_PROJECT_DIR naming it; else in a
// subdirectory of it, or in a linked worktree of it.
func hookRepo(t *testing.T, file string, projectDir, worktree bool) hookEnv {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("needs git")
	}
	// A path the shell must keep whole: quotes, a space and a $.
	top := filepath.Join(t.TempDir(), `it's "a" $repo`)
	if err := os.Mkdir(top, 0o700); err != nil {
		t.Fatal(err)
	}
	gitOf(t, top, "init", "-q")
	if file != "" {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(top, file)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(top, file), []byte("version: 1\n"), 0o600); err != nil { //nolint:gosec // the test's own repository
			t.Fatal(err)
		}
	}
	links := t.TempDir()
	if err := os.Symlink(git, filepath.Join(links, "git")); err != nil {
		t.Fatal(err)
	}
	e := hookEnv{git: links}
	switch {
	case projectDir:
		e.dir, e.projectDir = t.TempDir(), top
	case worktree:
		gitOf(t, top, "commit", "-q", "--allow-empty", "-m", "first")
		e.dir = filepath.Join(t.TempDir(), `wt 'x' "y"`)
		gitOf(t, top, "worktree", "add", "-q", "-b", "wt", e.dir)
	default:
		e.dir = filepath.Join(top, "internal", "x")
		if err := os.MkdirAll(e.dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// run runs command as Claude Code runs a hook, with script as the aries
// on PATH ("" for none) and a call of tool on stdin.
func (e hookEnv) run(t *testing.T, command, script, tool string) (exit int, stdout, stderr string) {
	t.Helper()
	bin := t.TempDir()
	if script != "" {
		if err := exectest.WriteFile(filepath.Join(bin, "aries"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", command) //nolint:gosec // the command setup writes, run as Claude Code runs it
	cmd.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + e.git, "HOME=" + t.TempDir(),
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	if e.projectDir != "" {
		cmd.Env = append(cmd.Env, "CLAUDE_PROJECT_DIR="+e.projectDir)
	}
	cmd.Dir = e.dir
	cmd.Stdin = strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"` + tool + `","tool_input":{}}`)
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError) //nolint:errorlint // Run returns it unwrapped
		if !ok {
			t.Fatalf("sh -c %q: %v", command, err)
		}
		exit = ee.ExitCode()
	}
	return exit, out.String(), errb.String()
}

// An install from before the hook's fallback, or with another wording of
// it, or one that fails open, is updated in place: the command becomes
// setup's, onFailure becomes block, and the person's other keys stay.
func TestGuardHookUpgrade(t *testing.T) {
	t.Parallel()
	g := guardOf(t, "claude-code")
	want, _, err := applyGuard(nil, DefaultEntry, false)
	if err != nil {
		t.Fatal(err)
	}
	wantCmd, _ := guardHookOf(t, want)
	hook := func(cmd, extra string) string {
		b, _ := json.Marshal(cmd)
		return `{"hooks": {"PreToolUse": [{"matcher": "Bash|Edit|Write|NotebookEdit", "hooks": [{"type": "command", "command": ` +
			string(b) + `, "timeout": 9` + extra + `}]}]}}`
	}
	tests := []struct {
		name, in, onFailure string
	}{
		{name: "before the fallback", in: hook("aries guard --hook", ""), onFailure: "block"},
		{name: "another wording", in: hook(`aries guard --hook || echo '{"systemMessage":"older words"}'`, ""), onFailure: "block"},
		{name: "fails open", in: hook(`aries guard --hook || echo '{"systemMessage":"aries guard did not run: the aries on PATH is missing, failed, or predates guard; the permission rules of Claude Code still apply. fix: install or upgrade aries (aries upgrade)"}'`,
			`, "onFailure": "continue"`), onFailure: "block"},
		{name: "a fallback that fails closed, another wording", in: hook(`aries guard --hook || if [ -f .aries.yaml ]; then echo '{"x":1}'; else echo '{"y":2}'; fi`,
			`, "onFailure": "continue"`), onFailure: "block"},
		{name: "the first form that fails closed", in: hook(`aries guard --hook || if [ -f "${CLAUDE_PROJECT_DIR:-.}/.aries/guard.yaml" ] || [ -f "${CLAUDE_PROJECT_DIR:-.}/.aries.yaml" ]; then echo '{"a":1}'; else echo '{"b":2}'; fi`,
			`, "onFailure": "block"`), onFailure: "block"},
		{name: "a captured hook of the person's", in: hook(`out=$(aries guard --hook) && case "$out" in *) printf '%s\n' "$out";; esac || { echo mine; }`,
			`, "onFailure": "continue"`), onFailure: "block"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, res, err := g.Apply([]byte(tc.in), DefaultEntry)
			if err != nil || res != Updated {
				t.Fatalf("Apply(%s) = %s, %v; want updated", tc.in, res, err)
			}
			cmd, onFailure := guardHookOf(t, out)
			if cmd != wantCmd || onFailure != tc.onFailure || !strings.Contains(string(out), `"timeout": 9`) {
				t.Errorf("Apply(%s) =\n%s\nwant command %q, onFailure %q and timeout 9", tc.in, out, wantCmd, tc.onFailure)
			}
			if !g.Registered(out, DefaultEntry) {
				t.Errorf("not registered after Apply:\n%s", out)
			}
		})
	}
}

// TestSetupCursorOmitsGuardHooks holds what setup installs to
// CursorGuardHooksEnabled, and holds the writer to the guard hooks
// either way. The constant stays false until the cloud image pins a
// client that accepts guard --hook=cursor.
func TestSetupCursorOmitsGuardHooks(t *testing.T) {
	t.Parallel()
	installed := false
	for _, s := range Agents["cursor"].setupHooks() {
		if s.verb == "guard" {
			installed = true
		}
	}
	if installed != CursorGuardHooksEnabled {
		t.Fatalf("setup installs the guard: %v; CursorGuardHooksEnabled: %v", installed, CursorGuardHooksEnabled)
	}
	var shell, write bool
	for _, s := range Agents["cursor"].cursorHooks() {
		switch s.event {
		case "beforeShellExecution":
			shell = s.verb == "guard"
		case "preToolUse":
			write = s.verb == "guard" && len(s.matchers) == 1 && s.matchers[0] == "Write|Delete"
		}
	}
	if !shell || !write {
		t.Fatalf("writer renders shell %v write %v; want both guard hooks", shell, write)
	}
}

// cursorGuardHooks is the guard hooks the Cursor writer renders: the shell
// hook's command and whether it fails closed, and the file hook's matcher.
func cursorGuardHooks(t *testing.T) (command string, failClosed bool, matcher string) {
	t.Helper()
	out, _, err := applyHooks(Agents["cursor"].cursorHooks(), nil, DefaultEntry, "cursor")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks map[string][]struct {
			Command    string `json:"command"`
			FailClosed bool   `json:"failClosed"`
			Matcher    string `json:"matcher"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	shell := doc.Hooks["beforeShellExecution"]
	write := doc.Hooks["preToolUse"]
	if len(shell) != 1 || len(write) != 1 || !shell[0].FailClosed || !write[0].FailClosed || write[0].Matcher != "Write|Delete" || shell[0].Matcher != "" {
		t.Fatalf("cursor guard hooks: shell %v write %v", shell, write)
	}
	if shell[0].Command != write[0].Command || !strings.Contains(shell[0].Command, "guard --hook=cursor") {
		t.Fatalf("commands: shell %q write %q", shell[0].Command, write[0].Command)
	}
	return shell[0].Command, true, write[0].Matcher
}

// cursorDecides is what Cursor does with a permission hook's result.
// Exit 2 denies. Invalid JSON denies. A timeout, a non-zero exit other
// than 2, or no output denies when failClosed is set and otherwise lets
// the call go on. A JSON object with no permission is no decision.
func cursorDecides(exit int, stdout string, timedOut, failClosed bool) string {
	block := func() string {
		if failClosed {
			return "deny"
		}
		return ""
	}
	switch {
	case timedOut:
		return block()
	case exit == 2:
		return "deny"
	case exit != 0:
		return block()
	}
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return block()
	}
	var out struct {
		Permission string `json:"permission"`
	}
	if json.Unmarshal([]byte(trimmed), &out) != nil {
		return "deny"
	}
	switch out.Permission {
	case "allow", "deny", "ask":
		return out.Permission
	case "":
		return ""
	default:
		return "deny"
	}
}

// Cursor's guard hook fails closed like Claude Code's: in a repository
// that uses the guard, an aries that is missing, fails, or prints what is
// not one JSON object refuses the call; a timeout or a crash does too,
// because the hook sets failClosed. A repository that uses neither is
// not shut out. A no-decision the guard prints is left as no decision.
func TestCursorGuardHookFailsClosed(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("stands in for aries with POSIX shell scripts")
	}
	command, failClosed, matcher := cursorGuardHooks(t)
	if !failClosed || matcher != "Write|Delete" {
		t.Fatalf("failClosed %v matcher %q", failClosed, matcher)
	}
	deny := `{"permission":"deny","agent_message":"no"}`
	allow := `{"permission":"allow"}`
	none := `{"continue":true}`
	type failure struct {
		name, script     string
		timedOut         bool
		closed, open     string
		caught, fellBack bool
	}
	failures := []failure{
		{name: "not on PATH", closed: "deny", open: "", caught: true, fellBack: true},
		{name: "predates guard", closed: "deny", open: "", caught: true, fellBack: true,
			script: `echo 'aries: unknown command "guard"' >&2; exit 2`},
		{name: "exits 1", closed: "deny", open: "", caught: true, fellBack: true, script: `exit 1`},
		{name: "denies, then exits 1", closed: "deny", open: "", caught: true, fellBack: true, script: `printf '%s\n' '` + deny + `'; exit 1`},
		{name: "prints what is not JSON", closed: "deny", open: "", caught: true, fellBack: true, script: `echo 'panic: runtime error'`},
		{name: "JSON cut short", closed: "deny", open: "", caught: true, fellBack: true, script: `echo '{"permission":'`},
		{name: "prints nothing", closed: "deny", open: "", caught: true, fellBack: true, script: `exit 0`},
		{name: "times out", closed: "deny", open: "deny", timedOut: true, script: `exit 0`},
		{name: "denies", closed: "deny", open: "deny", caught: true, script: `printf '%s\n' '` + deny + `'`},
		{name: "allows", closed: "allow", open: "allow", caught: true, script: `printf '%s\n' '` + allow + `'`},
		{name: "no decision", closed: "", open: "", caught: true, script: `printf '%s\n' '` + none + `'`},
	}
	for _, l := range []struct {
		name, file string
		closed     bool
	}{
		{name: "policy file", file: ".aries/guard.yaml", closed: true},
		{name: "aries project", file: ".aries.yaml", closed: true},
		{name: "neither"},
		{name: "policy file, subdirectory", file: ".aries/guard.yaml", closed: true},
	} {
		for _, tc := range failures {
			t.Run(l.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				r := hookRepo(t, l.file, !strings.Contains(l.name, "subdirectory"), false)
				exit, stdout, stderr := r.run(t, command, tc.script, "Shell")
				want := tc.open
				if l.closed {
					want = tc.closed
				}
				// caught runs are decided by the command itself, which
				// exits 0, so failClosed does not apply. A timeout is the
				// case failClosed is there for.
				closed := failClosed && !tc.caught
				if got := cursorDecides(exit, stdout, tc.timedOut, closed); got != want {
					t.Errorf("sh -c exited %d, printed %q: Cursor would %q; want %q\nstderr: %s",
						exit, stdout, got, want, stderr)
				}
				if tc.fellBack {
					var out struct {
						Permission  string `json:"permission"`
						UserMessage string `json:"user_message"`
						Agent       string `json:"agent_message"`
					}
					if err := json.Unmarshal([]byte(stdout), &out); err != nil {
						t.Fatalf("fallback printed %q: %v", stdout, err)
					}
					if !strings.Contains(out.UserMessage, "aries guard did not run") || !strings.Contains(out.UserMessage, "fix: ") || strings.Contains(out.UserMessage, "\n") {
						t.Errorf("user message %q", out.UserMessage)
					}
					if l.closed && (out.Permission != "deny" || !strings.Contains(out.Agent, "aries setup cursor")) {
						t.Errorf("closed fallback: %+v", out)
					}
					if !l.closed && out.Permission != "" {
						t.Errorf("open fallback set permission %q", out.Permission)
					}
				}
			})
		}
	}
}
