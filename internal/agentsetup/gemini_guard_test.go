package agentsetup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/exectest"
)

// TestSetupGeminiOmitsGuardHook holds what setup installs to
// GeminiGuardHooksEnabled, and the writer to the guard hook either way.
// The constant stays false until the cloud image pins a client that
// accepts guard --hook=gemini: an older one exits 2 on the flag, which
// the hook's fallback turns into a denial of every call in an Aries
// project.
func TestSetupGeminiOmitsGuardHook(t *testing.T) {
	t.Parallel()
	a := Agents["gemini"]
	installed := false
	for _, s := range a.setupHooks() {
		if s.verb == "guard" {
			installed = true
		}
	}
	if installed != GeminiGuardHooksEnabled {
		t.Fatalf("setup installs the guard: %v; GeminiGuardHooksEnabled: %v", installed, GeminiGuardHooksEnabled)
	}
	if _, ok := a.GuardProbe(); ok != GeminiGuardHooksEnabled {
		t.Errorf("GuardProbe ok %v; GeminiGuardHooksEnabled: %v", ok, GeminiGuardHooksEnabled)
	}
	hooks := a.geminiHooks()
	if len(hooks) == 0 || hooks[0].event != "SessionStart" {
		t.Fatalf("SessionStart is not first: %+v", hooks)
	}
	command, timeout := geminiGuardHook(t)
	if !strings.Contains(command, "guard --hook=gemini") || timeout != 5000 {
		t.Errorf("command %q timeout %d", command, timeout)
	}
}

// geminiGuardHook is the BeforeTool hook the Gemini writer renders: its
// command and its timeout in milliseconds. It is in one group, matched to
// the shell and file tools, and the MCP tools stay out of it.
func geminiGuardHook(t *testing.T) (command string, timeout int) {
	t.Helper()
	out, _, err := applyHooks(Agents["gemini"].geminiHooks(), nil, DefaultEntry, "gemini")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Hooks["SessionStart"]) != 3 {
		t.Errorf("SessionStart groups: %+v", doc.Hooks["SessionStart"])
	}
	groups := doc.Hooks["BeforeTool"]
	if len(groups) != 1 || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Type != "command" {
		t.Fatalf("BeforeTool: %s", out)
	}
	if groups[0].Matcher != "run_shell_command|write_file|replace" {
		t.Errorf("matcher %q", groups[0].Matcher)
	}
	return groups[0].Hooks[0].Command, groups[0].Hooks[0].Timeout
}

// geminiDecides is what Gemini CLI does with a BeforeTool hook's result
// (hooks reference): exit 2 denies; exit 0 with {"decision":"deny"}
// denies; any other exit, a timeout, or no decision lets the call run,
// under Gemini's own approval.
func geminiDecides(exit int, stdout string, timedOut bool) string {
	if timedOut {
		return ""
	}
	switch exit {
	case 2:
		return "deny"
	case 0:
	default:
		return ""
	}
	var out struct {
		Decision string `json:"decision"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(stdout)), &out) == nil && (out.Decision == "deny" || out.Decision == "block") {
		return "deny"
	}
	return ""
}

// Gemini's guard hook fails as Claude Code's does where it can: in a
// repository that uses the guard, an aries that is missing, fails, or
// prints what is not one JSON object refuses the call, and one that uses
// neither is only told. A timeout runs the call, since Gemini documents
// no way to fail closed (docs/design/guard.md §9).
func TestGeminiGuardHookFailsClosed(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("stands in for aries with POSIX shell scripts")
	}
	command, _ := geminiGuardHook(t)
	deny := `{"decision":"deny","reason":"no"}`
	failures := []struct {
		name, script string
		closed, open string
		fellBack     bool
	}{
		{name: "not on PATH", closed: "deny", fellBack: true},
		{name: "predates the flag", closed: "deny", fellBack: true,
			script: `echo 'aries: invalid boolean value "gemini" for -hook' >&2; exit 2`},
		{name: "exits 1", closed: "deny", fellBack: true, script: `exit 1`},
		{name: "denies, then exits 1", closed: "deny", fellBack: true, script: `printf '%s\n' '` + deny + `'; exit 1`},
		{name: "prints what is not JSON", closed: "deny", fellBack: true, script: `echo 'panic: runtime error'`},
		{name: "JSON cut short", closed: "deny", fellBack: true, script: `echo '{"decision":'`},
		{name: "denies", closed: "deny", open: "deny", script: `printf '%s\n' '` + deny + `'`},
		{name: "no decision", script: `exit 0`},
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
				exit, stdout, stderr := r.runGemini(t, command, tc.script)
				want := tc.open
				if l.closed {
					want = tc.closed
				}
				if exit != 0 {
					t.Errorf("hook exited %d: Gemini reads only 0 and 2, and 2 would deny without the fix", exit)
				}
				if got := geminiDecides(exit, stdout, false); got != want {
					t.Errorf("sh -c exited %d, printed %q: Gemini would %q; want %q\nstderr: %s", exit, stdout, got, want, stderr)
				}
				if !tc.fellBack {
					return
				}
				var out struct {
					Decision string `json:"decision"`
					Reason   string `json:"reason"`
					System   string `json:"systemMessage"`
				}
				if err := json.Unmarshal([]byte(stdout), &out); err != nil {
					t.Fatalf("fallback printed %q: %v", stdout, err)
				}
				if !strings.Contains(out.System, "aries guard did not run") || !strings.Contains(out.System, "fix: ") || strings.Contains(out.System, "\n") {
					t.Errorf("system message %q", out.System)
				}
				if l.closed && (out.Decision != "deny" || !strings.Contains(out.Reason, "aries setup gemini")) {
					t.Errorf("closed fallback: %+v", out)
				}
				if !l.closed && out.Decision != "" {
					t.Errorf("open fallback set decision %q", out.Decision)
				}
			})
		}
	}
}

// runGemini runs command as Gemini CLI 0.73.0 runs a hook on Linux and
// macOS: `bash -c COMMAND`, never $SHELL (hookRunner.ts,
// getShellConfiguration), with GEMINI_PROJECT_DIR and its alias
// CLAUDE_PROJECT_DIR set and a BeforeTool call on stdin. It skips
// without bash.
func (e hookEnv) runGemini(t *testing.T, command, script string) (exit int, stdout, stderr string) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("Gemini CLI runs hooks with bash")
	}
	bin := t.TempDir()
	if script != "" {
		if err := exectest.WriteFile(filepath.Join(bin, "aries"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), bash, "-c", command) //nolint:gosec // the command setup writes, run as Gemini CLI runs it
	cmd.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + e.git, "HOME=" + t.TempDir(),
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	if e.projectDir != "" {
		cmd.Env = append(cmd.Env, "GEMINI_PROJECT_DIR="+e.projectDir, "CLAUDE_PROJECT_DIR="+e.projectDir)
	}
	cmd.Dir = e.dir
	cmd.Stdin = strings.NewReader(`{"hook_event_name":"BeforeTool","tool_name":"run_shell_command","tool_input":{"command":"go test ./..."}}`)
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
