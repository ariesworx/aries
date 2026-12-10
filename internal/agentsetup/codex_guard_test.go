package agentsetup

import (
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// codexHooksDoc is a .codex/hooks.json's groups by event.
type codexHooksDoc struct {
	Hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Type      string `json:"type"`
			Command   string `json:"command"`
			Timeout   int    `json:"timeout"`
			OnFailure string `json:"onFailure"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func codexHooksOf(t *testing.T, global bool) codexHooksDoc {
	t.Helper()
	var hook *Target
	for _, tg := range Agents["codex"].Targets(global) {
		if tg.Kind == KindHook {
			hook = &tg
		}
	}
	if hook == nil {
		t.Fatalf("codex has no hook target (global %v)", global)
	}
	out, res, err := hook.Apply(nil, DefaultEntry)
	if err != nil || res != Added {
		t.Fatalf("apply: %v %v", res, err)
	}
	if !hook.Registered(out, DefaultEntry) {
		t.Errorf("what Apply wrote is not Registered:\n%s", out)
	}
	if again, res, err := hook.Apply(out, DefaultEntry); err != nil || res != Unchanged || string(again) != string(out) {
		t.Errorf("a second Apply: %v %v", res, err)
	}
	var doc codexHooksDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	return doc
}

// aries setup codex writes the guard as a PreToolUse hook in the
// project's .codex/hooks.json, beside SessionStart, matched to the shell
// (Bash, which unified exec shares) and to apply_patch. The guard is a
// project's, as Claude Code's is: --global writes SessionStart alone.
// Setup probes the aries it writes with guard --hook=codex.
func TestSetupCodexGuard(t *testing.T) {
	t.Parallel()
	doc := codexHooksOf(t, false)
	if len(doc.Hooks["SessionStart"]) != 1 {
		t.Errorf("SessionStart: %+v", doc.Hooks["SessionStart"])
	}
	pre := doc.Hooks["PreToolUse"]
	if len(pre) != 1 || pre[0].Matcher != "Bash|apply_patch" || len(pre[0].Hooks) != 1 {
		t.Fatalf("PreToolUse: %+v", pre)
	}
	h := pre[0].Hooks[0]
	if h.Type != "command" || h.Timeout != 5 || h.OnFailure != "" || !strings.Contains(h.Command, "aries guard --hook=codex") {
		t.Errorf("PreToolUse hook: %+v", h)
	}
	if global := codexHooksOf(t, true); len(global.Hooks["PreToolUse"]) != 0 || len(global.Hooks["SessionStart"]) != 1 {
		t.Errorf("--global writes %+v; want SessionStart alone", global.Hooks)
	}
	if args, ok := Agents["codex"].GuardProbe(); !ok || !slices.Equal(args, []string{"guard", "--hook=codex"}) {
		t.Errorf("GuardProbe: %v %v", args, ok)
	}
}

// codexDecides is what Codex does with a PreToolUse hook's result
// (docs/codex-cli-setup.md, Guard): exit 2 denies; a timeout, another
// non-zero exit, no output or output it cannot parse lets the call run;
// permissionDecision deny or decision block denies, and anything else
// decides nothing.
func codexDecides(exit int, stdout string, timedOut bool) string {
	switch {
	case timedOut, exit != 0 && exit != 2:
		return ""
	case exit == 2:
		return "deny"
	}
	var out struct {
		Specific struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
		Decision string `json:"decision"`
	}
	if strings.TrimSpace(stdout) == "" || json.Unmarshal([]byte(stdout), &out) != nil {
		return ""
	}
	if out.Specific.Decision == "deny" || out.Decision == "block" {
		return "deny"
	}
	return ""
}

// Codex runs a call when its hook fails, so the hook catches what it can
// itself: in a repository that uses the guard, an aries that is missing,
// fails, predates guard --hook=codex or prints what is not one JSON
// object refuses the call with the fix. A repository that uses neither
// .aries/guard.yaml nor .aries.yaml gets nothing. A timeout lets the
// call run: Codex has no way to fail closed.
func TestCodexGuardHookFailsClosed(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("stands in for aries with POSIX shell scripts")
	}
	command := codexHooksOf(t, false).Hooks["PreToolUse"][0].Hooks[0].Command
	deny := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}`
	type failure struct {
		name, script string
		timedOut     bool
		closed, open string
		fellBack     bool
	}
	failures := []failure{
		{name: "not on PATH", closed: "deny", fellBack: true},
		{name: "predates guard --hook=codex", closed: "deny", fellBack: true,
			script: `echo 'aries: invalid boolean value "codex" for -hook' >&2; exit 2`},
		{name: "exits 1", closed: "deny", fellBack: true, script: `exit 1`},
		{name: "denies, then exits 1", closed: "deny", fellBack: true, script: `printf '%s\n' '` + deny + `'; exit 1`},
		{name: "prints what is not JSON", closed: "deny", fellBack: true, script: `echo 'panic: runtime error'`},
		{name: "JSON cut short", closed: "deny", fellBack: true, script: `echo '{"hookSpecificOutput":'`},
		{name: "times out", timedOut: true, script: `exit 0`},
		{name: "denies", closed: "deny", open: "deny", script: `printf '%s\n' '` + deny + `'`},
		{name: "no decision", script: `exit 0`},
	}
	for _, l := range []struct {
		name, file string
		worktree   bool
		closed     bool
	}{
		{name: "policy file", file: ".aries/guard.yaml", closed: true},
		{name: "aries project", file: ".aries.yaml", closed: true},
		{name: "aries project, worktree", file: ".aries.yaml", worktree: true, closed: true},
		{name: "neither"},
	} {
		for _, tc := range failures {
			t.Run(l.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				r := hookRepo(t, l.file, false, l.worktree)
				exit, stdout, stderr := r.run(t, command, tc.script, "Bash")
				want := tc.open
				if l.closed {
					want = tc.closed
				}
				if got := codexDecides(exit, stdout, tc.timedOut); got != want {
					t.Errorf("sh -c exited %d, printed %q: Codex would %q; want %q\nstderr: %s", exit, stdout, got, want, stderr)
				}
				if !tc.fellBack {
					return
				}
				if !l.closed {
					if stdout != "" {
						t.Errorf("open fallback printed %q; want nothing", stdout)
					}
					return
				}
				var out map[string]map[string]string
				if err := json.Unmarshal([]byte(stdout), &out); err != nil || len(out) != 1 {
					t.Fatalf("fallback printed %q: %v; want hookSpecificOutput alone", stdout, err)
				}
				if r := out["hookSpecificOutput"]["permissionDecisionReason"]; !strings.Contains(r, "aries guard did not run") ||
					!strings.Contains(r, "fix: ") || !strings.Contains(r, "aries setup codex") {
					t.Errorf("reason %q", r)
				}
			})
		}
	}
}
