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
            "command": ` + string(mustJSON("aries guard --hook || "+guardFallback)) + `,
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
	for _, want := range []string{`"command": "'/opt/star fix/aries' guard --hook || if `, `"Bash(gh api *)"`, `"PreToolUse"`} {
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
// as its Hooks reference has it (docs/design/guard.md §2): exit 0
// applies the JSON printed, or makes no decision when nothing is;
// exit 2 blocks; and any other exit, output that is not JSON, or a
// timeout is a failure, which blocks under "onFailure": "block" and
// otherwise lets the call go on. It returns deny, block, the decision,
// or "" for none.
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
		return failed()
	}
	return out.Specific.Decision
}

// The guard's hook fails closed (ar-fpg7aoum) in a repository that uses
// the guard, one with .aries/guard.yaml or .aries.yaml in Claude Code's
// project directory: an aries that is missing, fails, prints what is
// not JSON or passes the timeout refuses the call. In a repository with
// neither it fails open where aries cannot run, with a line for the
// person: such a project has no policy for the guard to apply.
func TestGuardHookFailsClosed(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("stands in for aries with POSIX shell scripts")
	}
	deny := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}`
	settings, _, err := applyGuard(nil, DefaultEntry)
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
		closed, open string
	}
	failures := []failure{
		{name: "not on PATH", closed: "deny", open: ""},
		{name: "predates guard", closed: "deny", open: "",
			script: `echo 'aries: unknown command "guard"' >&2; echo 'fix: run ` + "`aries help`" + ` for the commands' >&2; exit 2`},
		{name: "crashes", closed: "deny", open: "", script: `echo 'panic: runtime error' >&2; exit 2`},
		{name: "exits 1", closed: "deny", open: "", script: `exit 1`},
		{name: "malformed output", closed: "block", open: "block", script: `echo '{"hookSpecificOutput":'`},
		{name: "times out", closed: "block", open: "block", timedOut: true, script: `exit 0`},
		{name: "denies", closed: "deny", open: "deny", script: `printf '%s\n' '` + deny + `'`},
		{name: "no decision", closed: "", open: "", script: `exit 0`},
	}
	for _, repo := range []struct {
		name, file string
	}{
		{"policy file", ".aries/guard.yaml"},
		{"aries project", ".aries.yaml"},
		{"neither", ""},
	} {
		for _, tc := range failures {
			t.Run(repo.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				project := t.TempDir()
				if repo.file != "" {
					if err := os.MkdirAll(filepath.Dir(filepath.Join(project, repo.file)), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(project, repo.file), []byte("version: 1\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				bin := t.TempDir()
				if tc.script != "" {
					if err := os.WriteFile(filepath.Join(bin, "aries"), []byte("#!/bin/sh\n"+tc.script+"\n"), 0o700); err != nil { //nolint:gosec // a stand-in the test runs
						t.Fatal(err)
					}
				}
				cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", command) //nolint:gosec // the command setup writes, run as Claude Code runs it
				cmd.Env = []string{"PATH=" + bin, "CLAUDE_PROJECT_DIR=" + project}
				cmd.Dir = t.TempDir() // Claude Code's project directory, not the hook's, says which repository it is
				cmd.Stdin = strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls"}}`)
				var stdout, stderr strings.Builder
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				exit := 0
				if err := cmd.Run(); err != nil {
					ee, ok := err.(*exec.ExitError) //nolint:errorlint // Run returns it unwrapped
					if !ok {
						t.Fatalf("sh -c %q: %v", command, err)
					}
					exit = ee.ExitCode()
				}
				want := tc.open
				if repo.file != "" {
					want = tc.closed
				}
				if got := claudeDecides(exit, stdout.String(), tc.timedOut, onFailure); got != want {
					t.Errorf("sh -c %q exited %d, printed %q: Claude Code would %q; want %q\nstderr: %s", command, exit, stdout.String(), got, want, stderr.String())
				}
				if tc.script != "" && !strings.Contains(tc.script, "exit 2") && !strings.Contains(tc.script, "exit 1") {
					return // aries ran: its own output is all there is
				}
				var out struct {
					Specific struct {
						Reason string `json:"permissionDecisionReason"`
					} `json:"hookSpecificOutput"`
					SystemMessage string `json:"systemMessage"`
				}
				if err := json.Unmarshal([]byte(stdout.String()), &out); err != nil {
					t.Fatalf("sh -c %q printed %q: %v; want one JSON object", command, stdout.String(), err)
				}
				msg := out.SystemMessage
				if !strings.Contains(msg, "aries guard did not run") || !strings.Contains(msg, "fix: ") || strings.Contains(msg, "\n") {
					t.Errorf("system message %q; want one line saying the guard did not run, with a fix", msg)
				}
				if r := out.Specific.Reason; repo.file != "" && (!strings.Contains(r, "fix: ") || !strings.Contains(r, "aries setup claude-code")) {
					t.Errorf("reason %q; want a fix naming aries setup claude-code", r)
				}
			})
		}
	}
}

// An install from before the hook's fallback, or with another wording of
// it, or one that fails open, is updated in place: the command becomes
// setup's, onFailure becomes block, and the person's other keys stay.
func TestGuardHookUpgrade(t *testing.T) {
	t.Parallel()
	g := guardOf(t, "claude-code")
	want, _, err := applyGuard(nil, DefaultEntry)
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
