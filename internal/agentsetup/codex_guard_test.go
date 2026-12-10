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
			tg.hookList = Agents["codex"].codexHooks() // the writer with its guard on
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
	if h.Type != "command" || h.Timeout != 5 || h.OnFailure != "block" || h.Command != "aries guard --hook=codex" {
		t.Errorf("PreToolUse hook: %+v", h)
	}
	if global := codexHooksOf(t, true); len(global.Hooks["PreToolUse"]) != 0 || len(global.Hooks["SessionStart"]) != 1 {
		t.Errorf("--global writes %+v; want SessionStart alone", global.Hooks)
	}
	if args, ok := Agents["codex"].GuardProbe(); ok != CodexGuardHooksEnabled || ok && !slices.Equal(args, []string{"guard", "--hook=codex"}) {
		t.Errorf("GuardProbe: %v %v; CodexGuardHooksEnabled %v", args, ok, CodexGuardHooksEnabled)
	}
}

// aries setup codex installs the guard only while CodexGuardHooksEnabled
// is set: the client the cloud image pins, v0.10.0, exits 2 on
// guard --hook=codex, which with onFailure "block" Codex reads as a
// denial of every call. Remove takes a guard out either way.
func TestSetupCodexOmitsGuardHook(t *testing.T) {
	t.Parallel()
	installed := slices.ContainsFunc(Agents["codex"].setupHooks(), func(s hookStyle) bool { return s.verb == "guard" })
	if installed != CodexGuardHooksEnabled {
		t.Fatalf("setup installs the guard: %v; CodexGuardHooksEnabled: %v", installed, CodexGuardHooksEnabled)
	}
	var plain *Target
	for _, tg := range Agents["codex"].Targets(false) {
		if tg.Kind == KindHook {
			plain = &tg
		}
	}
	guarded := *plain
	guarded.hookList = Agents["codex"].codexHooks()
	withGuard, _, err := guarded.Apply(nil, DefaultEntry)
	if err != nil {
		t.Fatal(err)
	}
	if out, _, _ := plain.Apply(nil, DefaultEntry); strings.Contains(string(out), "PreToolUse") != CodexGuardHooksEnabled {
		t.Errorf("setup writes:\n%s", out)
	}
	if rm, res, err := plain.Remove(withGuard, DefaultEntry); err != nil || res != Removed || strings.Contains(string(rm), "guard") {
		t.Errorf("Remove = %s, %v\n%s; want the guard gone too", res, err, rm)
	}
}

// codexDecides is what Codex 0.175.0 does with a PreToolUse hook's
// result (codex-rs/hooks/src/events/pre_tool_use.rs, parse_completed),
// with onFailure "block": a timeout, an exit other than 0 and 2, exit 2
// with nothing on stderr, or output that looks like JSON and does not
// parse is a failure, which blocks; exit 2 with a reason on stderr, and
// permissionDecision deny or decision block, deny; empty output, or
// plain text that does not look like JSON, decides nothing.
func codexDecides(exit int, stdout, stderr string, timedOut bool) string {
	switch {
	case timedOut:
		return "block"
	case exit == 2 && strings.TrimSpace(stderr) != "":
		return "deny"
	case exit != 0:
		return "block"
	}
	t := strings.TrimSpace(stdout)
	if t == "" {
		return ""
	}
	var out struct {
		Specific struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
		Decision string `json:"decision"`
	}
	if json.Unmarshal([]byte(t), &out) != nil {
		if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			return "block"
		}
		return ""
	}
	if out.Specific.Decision == "deny" || out.Decision == "block" {
		return "deny"
	}
	return ""
}

// The hook is the plain command, which every shell Codex may run it with
// reads alike ($SHELL -lc, or cmd /C on Windows), with onFailure
// "block": an aries that is missing, crashes, exits other than 0, prints
// broken JSON or times out refuses the call, and one from before
// guard --hook=codex refuses it with its usage line. Only aries's own
// answer lets a call through.
func TestCodexGuardHookFailsClosed(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("stands in for aries with POSIX shell scripts")
	}
	command := codexHooksOf(t, false).Hooks["PreToolUse"][0].Hooks[0].Command
	if command != "aries guard --hook=codex" {
		t.Fatalf("command %q; want the plain command", command)
	}
	deny := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}`
	for _, tc := range []struct {
		name, script string
		timedOut     bool
		want         string
	}{
		{name: "not on PATH", want: "block"},
		{name: "predates guard --hook=codex", want: "deny",
			script: `echo 'aries: invalid boolean value "codex" for -hook' >&2; exit 2`},
		{name: "exits 1", script: `exit 1`, want: "block"},
		{name: "denies, then exits 1", script: `printf '%s\n' '` + deny + `'; exit 1`, want: "block"},
		{name: "JSON cut short", script: `echo '{"hookSpecificOutput":'`, want: "block"},
		{name: "times out", timedOut: true, script: `exit 0`, want: "block"},
		{name: "denies", script: `printf '%s\n' '` + deny + `'`, want: "deny"},
		{name: "no decision", script: `exit 0`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := hookRepo(t, ".aries.yaml", false, false)
			exit, stdout, stderr := r.run(t, command, tc.script, "Bash")
			if got := codexDecides(exit, stdout, stderr, tc.timedOut); got != tc.want {
				t.Errorf("sh -c exited %d, printed %q: Codex would %q; want %q\nstderr: %s", exit, stdout, got, tc.want, stderr)
			}
		})
	}
}
