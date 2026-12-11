package agentsetup

import (
	"encoding/json"
	"runtime"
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

// TestSetupCodexOmitsGuardHook holds what setup installs to
// CodexGuardHooksEnabled, and the writer to the guard hook either way.
// The constant stays false until the cloud image pins a client that
// accepts guard --hook=codex: v0.10.0 exits 2 on the unknown flag, and
// Codex treats that exit as a denial.
func TestSetupCodexOmitsGuardHook(t *testing.T) {
	t.Parallel()
	a := Agents["codex"]
	installed := false
	for _, s := range a.setupHooks() {
		if s.verb == "guard" {
			installed = true
		}
	}
	if installed != CodexGuardHooksEnabled {
		t.Fatalf("setup installs the guard: %v; CodexGuardHooksEnabled: %v", installed, CodexGuardHooksEnabled)
	}
	if _, ok := a.GuardProbe(); ok != CodexGuardHooksEnabled {
		t.Errorf("GuardProbe ok %v; CodexGuardHooksEnabled: %v", ok, CodexGuardHooksEnabled)
	}
	var plain *Target
	for _, tg := range a.Targets(false) {
		if tg.Kind == KindHook {
			plain = &tg
		}
	}
	if plain == nil {
		t.Fatal("codex has no hook target")
	}
	out, res, err := plain.Apply(nil, DefaultEntry)
	if err != nil || res != Added {
		t.Fatalf("setup apply: %v %v\n%s", res, err, out)
	}
	var doc codexHooksDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Hooks["SessionStart"]) != 1 {
		t.Errorf("SessionStart: %+v", doc.Hooks["SessionStart"])
	}
	if has := len(doc.Hooks["PreToolUse"]) != 0; has != CodexGuardHooksEnabled {
		t.Errorf("setup PreToolUse present=%v; CodexGuardHooksEnabled=%v\n%s", has, CodexGuardHooksEnabled, out)
	}
	if global := codexHooksOf(t, true); len(global.Hooks["PreToolUse"]) != 0 || len(global.Hooks["SessionStart"]) != 1 {
		t.Errorf("--global writes %+v; want SessionStart alone", global.Hooks)
	}
	hooks := a.codexHooks()
	if len(hooks) == 0 || hooks[0].event != "SessionStart" {
		t.Fatalf("SessionStart is not first: %+v", hooks)
	}
	guarded := *plain
	guarded.hookList = a.codexHooks()
	withGuard, _, err := guarded.Apply(nil, DefaultEntry)
	if err != nil {
		t.Fatal(err)
	}
	if rm, res, err := plain.Remove(withGuard, DefaultEntry); err != nil || res != Removed || strings.Contains(string(rm), "guard") {
		t.Errorf("Remove = %s, %v\n%s; want the guard gone too", res, err, rm)
	}
	command, timeout, onFailure := codexGuardHook(t)
	if command != "aries guard --hook=codex" || timeout != 5 || onFailure != "block" {
		t.Errorf("command %q timeout %d onFailure %q", command, timeout, onFailure)
	}
}

// codexGuardHook is the PreToolUse hook the Codex writer renders: its
// command, timeout and onFailure. It is one group, matched to the shell
// and apply_patch, beside SessionStart.
func codexGuardHook(t *testing.T) (command string, timeout int, onFailure string) {
	t.Helper()
	out, _, err := applyHooks(Agents["codex"].codexHooks(), nil, DefaultEntry, "codex")
	if err != nil {
		t.Fatal(err)
	}
	var doc codexHooksDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Hooks["SessionStart"]) != 1 {
		t.Errorf("SessionStart groups: %+v", doc.Hooks["SessionStart"])
	}
	groups := doc.Hooks["PreToolUse"]
	if len(groups) != 1 || len(groups[0].Hooks) != 1 || groups[0].Matcher != "Bash|apply_patch" || groups[0].Hooks[0].Type != "command" {
		t.Fatalf("PreToolUse: %+v", groups)
	}
	h := groups[0].Hooks[0]
	return h.Command, h.Timeout, h.OnFailure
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
	command, _, _ := codexGuardHook(t)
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
