package doctor

import (
	"context"
	"encoding/json"
	"flag"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

var update = flag.Bool("update", false, "rewrite testdata/names.golden from the code")

// TestStepOrder pins the steps and their order (docs/design/setup.md
// §3.2, §3.3): the steps aries needs, each needing the one before, then
// the agent's environment.
func TestStepOrder(t *testing.T) {
	t.Parallel()
	var chain, agent []string
	for _, s := range Steps() {
		if s.Kind == Chain {
			chain = append(chain, s.Name)
		} else {
			agent = append(agent, s.Name)
		}
	}
	wantChain := []string{"version", "harness", "config", "config-file", "transport", "reach", "sign-in-methods", "credential", "access", "clock"}
	wantAgent := []string{"mcp", "approval", "hook", "loaded", "guard", "permissions", "git", "gh"}
	if !slices.Equal(chain, wantChain) || !slices.Equal(agent, wantAgent) {
		t.Errorf("Steps() = %v then %v, want %v then %v", chain, agent, wantChain, wantAgent)
	}
	if got := Steps(); got[0].Kind != Chain || got[len(got)-1].Kind != Agent {
		t.Errorf("Steps() puts the agent's steps before aries's own: %v", got)
	}
}

// TestNamesKept holds the step names to their record: agents' scripts
// and the docs key on them, so none is renamed or removed silently; a
// new one is recorded with -update, and kept from then on.
func TestNamesKept(t *testing.T) {
	t.Parallel()
	const golden = "testdata/names.golden"
	var got []string
	for _, s := range Steps() {
		got = append(got, s.Name)
	}
	if *update {
		if err := os.WriteFile(golden, []byte(strings.Join(got, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read %s: %v; run go test -run TestNamesKept -update to make it", golden, err)
	}
	kept := strings.Split(strings.TrimSpace(string(b)), "\n")
	for _, k := range kept {
		if !slices.Contains(got, k) {
			t.Errorf("step %q is gone: a step's name is kept, since scripts and the docs read it", k)
		}
	}
	for _, g := range got {
		if !slices.Contains(kept, g) {
			t.Errorf("step %q is new: record it with go test -run TestNamesKept -update, and it is kept from then on", g)
		}
	}
}

// TestWorksFromHere is the run on a machine set up for Claude Code
// against a server over HTTPS: every step of aries's own passes, and
// the result line says aries works from here.
func TestWorksFromHere(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.serveHTTPS()
	f.setUpClaude()
	r, text, _ := f.run()
	for _, s := range r.Steps {
		if s.Status == Fail || s.Status == Skip && s.Step != "gh" {
			t.Errorf("step %s = %s %q, want it to pass\n%s", s.Step, s.Status, s.Found, text)
		}
	}
	if !r.Usable || r.Exit() != 0 {
		t.Errorf("Usable = %t, Exit() = %d, want true and 0\n%s", r.Usable, r.Exit(), text)
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if last := lines[len(lines)-1]; last != "result                 aries works from here" {
		t.Errorf("last line = %q, want the result, that aries works from here\n%s", last, text)
	}
	if f.dialed.Load() != 1 {
		t.Errorf("access dialed %d times, want once", f.dialed.Load())
	}
}

// TestToolsMissing is the case of an agent whose tools did not load: the
// CLI works, so usable is true, and mcp fails, so the exit code is 1,
// and the result line says both.
func TestToolsMissing(t *testing.T) {
	t.Parallel()
	f := newClaudeFixture(t)
	f.serveHTTPS()
	r, text, _ := f.run()
	if !r.Usable || r.Exit() != 1 {
		t.Errorf("Usable = %t, Exit() = %d, want true and 1\n%s", r.Usable, r.Exit(), text)
	}
	if s := step(t, r, "mcp"); s.Status != Fail || strings.Contains(s.Found, "no agent harness") || len(s.Fixes) == 0 {
		t.Errorf("mcp = %s %q %v, want a failure with its fix, as to an agent", s.Status, s.Found, s.Fixes)
	}
	if !strings.HasSuffix(text, "result                 aries works from here; not set up for this harness: mcp\n") {
		t.Errorf("text does not end with the result naming mcp:\n%s", text)
	}
}

// noteHarness is what leads a step's finding when no agent is signaled.
const noteHarness = "no harness found, not needed: "

// setupTail is the result line's end when no agent is signaled and mcp
// or hook found nothing set up.
const setupTail = "; no agent harness found: to set one up, run aries setup AGENT --write in the checkout, as aries setup claude-code --write"

// TestNoHarness is the case of a person with no agent, as an evaluator
// from a terminal: aries works, so doctor exits 0, what the harness's
// files lack is a note with no fix, and the setup fix is on the result
// line once.
func TestNoHarness(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.serveHTTPS()
	r, text, js := f.run()
	if !r.Usable || r.Exit() != 0 {
		t.Errorf("Usable = %t, Exit() = %d, want true and 0\n%s", r.Usable, r.Exit(), text)
	}
	if s := step(t, r, "mcp"); !strings.Contains(s.Found, "no aries entry Claude Code reads from "+strconv.Quote(f.repo)) {
		t.Errorf("mcp = %q, want it to name the harness whose files were read, and the directory whole", s.Found)
	}
	if !strings.HasSuffix(text, "result                 aries works from here"+setupTail+"\n") {
		t.Errorf("text does not end with the result and the setup fix:\n%s", text)
	}
	if !strings.Contains(js, `"doctor":1,"usable":true,`) || !strings.Contains(js, `{"step":"mcp","status":"note","found":"`+noteHarness) || strings.Contains(js, "to set one up") {
		t.Errorf("JSON = %s, want version 1, usable, mcp a note and no setup hint", js)
	}

	// Set up, it says nothing of a harness on the result line.
	f.setUpClaude()
	r, text, _ = f.run()
	if !strings.HasSuffix(text, "result                 aries works from here\n") || r.Exit() != 0 {
		t.Errorf("set up: Exit() = %d, want 0 and the plain result:\n%s", r.Exit(), text)
	}

	// The chain's failure still fails.
	g := newFixture(t)
	r, text, _ = g.run()
	if r.Usable || r.Exit() != 1 || !strings.Contains(text, "aries does not work from here: config"+setupTail) {
		t.Errorf("no config: Usable = %t, Exit() = %d, want false and 1, and both on the result line:\n%s", r.Usable, r.Exit(), text)
	}
}

// TestNoHarnessSteps pins which steps become notes with no agent: each
// that reads the harness's files, where it would fail or warn, and not
// git or gh, which check the machine.
func TestNoHarnessSteps(t *testing.T) {
	t.Parallel()
	tests := []struct {
		step string
		set  func(t *testing.T, f *fixture)
		// was is the step's status in an agent's session.
		was Status
	}{
		{"mcp", func(*testing.T, *fixture) {}, Fail},
		{"hook", func(*testing.T, *fixture) {}, Warn},
		{"guard", func(*testing.T, *fixture) {}, Warn},
		{"approval", func(t *testing.T, f *fixture) {
			f.setUpClaude()
			writeFile(t, f.home, ".claude.json", `{"projects":{`+jsonString(f.repo)+`:{"disabledMcpjsonServers":["aries"]}}}`)
		}, Warn},
		{"permissions", func(t *testing.T, f *fixture) {
			writeFile(t, f.repo, ".claude/settings.json", `{"permissions":{"deny":["Bash(aries lock:*)"]}}`)
		}, Warn},
	}
	for _, tc := range tests {
		t.Run(tc.step, func(t *testing.T) {
			t.Parallel()
			for _, agent := range []bool{true, false} {
				f := newFixture(t)
				if agent {
					f.in.Harness = "claude-code"
				}
				f.serveHTTPS()
				tc.set(t, f)
				s := step(t, f.runReport(), tc.step)
				switch {
				case agent && (s.Status != tc.was || len(s.Fixes) == 0 || strings.HasPrefix(s.Found, noteHarness)):
					t.Errorf("in Claude Code: %s = %s %q %v, want %s with its fixes", tc.step, s.Status, s.Found, s.Fixes, tc.was)
				case !agent && (s.Status != Note || len(s.Fixes) != 0 || !strings.HasPrefix(s.Found, noteHarness)):
					t.Errorf("no agent: %s = %s %q %v, want a note saying so, with no fix", tc.step, s.Status, s.Found, s.Fixes)
				}
			}
		})
	}

	// git and gh check the machine: a warning stays one.
	f := newFixture(t)
	f.serveHTTPS()
	f.fail["git -C "+f.repo+" config user.name"] = true
	f.fail["gh auth status"] = true
	r := f.runReport()
	for _, name := range []string{"git", "gh"} {
		if s := step(t, r, name); s.Status != Warn || len(s.Fixes) == 0 || strings.HasPrefix(s.Found, noteHarness) {
			t.Errorf("no agent: %s = %s %q %v, want a warning with its fix", name, s.Status, s.Found, s.Fixes)
		}
	}
}

// TestNoHarnessSignals pins that any sign of an agent keeps its steps as
// they are in its session, a harness's variable that names none
// included: only with none at all is mcp a note.
func TestNoHarnessSignals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		set  func(f *fixture)
		note bool
	}{
		{"nothing", func(*fixture) {}, true},
		{"CLAUDECODE", func(f *fixture) { f.env["CLAUDECODE"] = "1" }, false},
		{"CLAUDE_CODE_SESSION_ID", func(f *fixture) { f.env["CLAUDE_CODE_SESSION_ID"] = "s-1" }, false},
		{"CODEX_THREAD_ID", func(f *fixture) { f.env["CODEX_THREAD_ID"] = "t-1" }, false},
		{"CODEX_SANDBOX", func(f *fixture) { f.env["CODEX_SANDBOX"] = "seatbelt" }, false},
		{"GEMINI_CLI", func(f *fixture) { f.env["GEMINI_CLI"] = "1" }, false},
		{"CURSOR_AGENT", func(f *fixture) { f.env["CURSOR_AGENT"] = "1" }, false},
		{"ARIES_HARNESS", func(f *fixture) { f.env["ARIES_HARNESS"] = "claude-code" }, false},
		{"an ancestor", func(f *fixture) { f.in.Ancestry = func() string { return "claude" } }, false},
		{"no ancestor", func(f *fixture) { f.in.Ancestry = func() string { return "" } }, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.serveHTTPS()
			tc.set(f)
			r, text, _ := f.run()
			s := step(t, r, "mcp")
			if tc.note {
				if s.Status != Note || r.Exit() != 0 {
					t.Errorf("mcp = %s, Exit() = %d, want a note and 0:\n%s", s.Status, r.Exit(), text)
				}
				return
			}
			if s.Status != Fail || len(s.Fixes) == 0 || r.Exit() != 1 || strings.Contains(text, noteHarness) || strings.Contains(text, "to set one up") {
				t.Errorf("mcp = %s %v, Exit() = %d, want a failure with its fix, exit 1 and no note of a harness:\n%s", s.Status, s.Fixes, r.Exit(), text)
			}
		})
	}
}

// TestNoHarnessStep pins that --step with a step of the harness's files
// is a recheck as an agent's session runs it: it prints no result line,
// so a note would read as a pass with nothing to do.
func TestNoHarnessStep(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.serveHTTPS()
	f.in.Step = "mcp"
	r, text, _ := f.run()
	if s := step(t, r, "mcp"); s.Status != Fail || len(s.Fixes) == 0 || r.Exit() != 1 || strings.Contains(text, noteHarness) {
		t.Errorf("--step mcp: mcp = %s %v, Exit() = %d, want a failure with its fix and exit 1:\n%s", s.Status, s.Fixes, r.Exit(), text)
	}
}

// TestChainStops pins that the steps aries needs stop at the first
// failure, each later one skipped with what it needs, while the agent's
// steps still run.
func TestChainStops(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r, text, _ := f.run()
	if s := step(t, r, "config"); s.Status != Fail {
		t.Fatalf("config = %s %q, want it to fail with no .aries.yaml\n%s", s.Status, s.Found, text)
	}
	for _, name := range []string{"config-file", "transport", "reach", "sign-in-methods", "credential", "access", "clock"} {
		if s := step(t, r, name); s.Status != Skip || s.Found != "(needs config)" {
			t.Errorf("%s = %s %q, want skip (needs config)", name, s.Status, s.Found)
		}
	}
	if s := step(t, r, "loaded"); s.Status != Note {
		t.Errorf("loaded = %s, want its note after a failure", s.Status)
	}
	if r.Usable || r.Exit() != 1 || !strings.Contains(text, "result                 aries does not work from here: config") {
		t.Errorf("Usable %t, Exit %d, want false, 1 and the result naming config\n%s", r.Usable, r.Exit(), text)
	}
	if f.dialed.Load() != 0 {
		t.Errorf("access dialed after config failed")
	}
	if !strings.Contains(text, "skip  transport        (needs config)\n") {
		t.Errorf("a skipped step's line is not as the design shows it:\n%s", text)
	}
	if !strings.Contains(text, "FAIL  config           ") {
		t.Errorf("a failed step's line is not as the design shows it:\n%s", text)
	}
}

// TestJSONShape pins the document --json prints: versioned, lowercase
// statuses, fixes as {fix, who, then} and absent when none.
func TestJSONShape(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, _, doc := f.run()
	var got struct {
		Doctor *int  `json:"doctor"`
		Usable *bool `json:"usable"`
		Steps  []map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(doc), &got); err != nil {
		t.Fatal(err)
	}
	if got.Doctor == nil || *got.Doctor != 1 || got.Usable == nil || len(got.Steps) != len(Steps()) {
		t.Fatalf("document = %s, want doctor 1, usable and every step", doc)
	}
	statuses := []string{`"ok"`, `"fail"`, `"warn"`, `"skip"`, `"note"`}
	for _, s := range got.Steps {
		for k := range s {
			if !slices.Contains([]string{"step", "status", "found", "fixes"}, k) {
				t.Errorf("step %s has key %q, want only step, status, found and fixes", s["step"], k)
			}
		}
		if !slices.Contains(statuses, string(s["status"])) {
			t.Errorf("step %s has status %s, want one of %v", s["step"], s["status"], statuses)
		}
		if fixes, ok := s["fixes"]; ok {
			var fs []map[string]string
			if err := json.Unmarshal(fixes, &fs); err != nil || len(fs) == 0 {
				t.Errorf("step %s has fixes %s, want a non-empty array", s["step"], fixes)
			}
			for _, fx := range fs {
				if len(fx) != 3 || fx["fix"] == "" || fx["who"] == "" || fx["then"] == "" {
					t.Errorf("step %s has fix %v, want fix, who and then", s["step"], fx)
				}
			}
		}
	}
	if cfg := got.Steps[2]; string(cfg["step"]) != `"config"` || string(cfg["status"]) != `"fail"` {
		t.Errorf("third step = %v, want config failing", cfg)
	}
}

// TestOnlyStep pins --step: the one step, after the steps it needs, and
// no other line.
func TestOnlyStep(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.serveHTTPS()
	f.in.Step = "reach"
	r, text, _ := f.run()
	if len(r.Steps) != 1 || r.Steps[0].Step != "reach" || r.Steps[0].Status != OK {
		t.Errorf("--step reach = %+v, want reach alone, passing", r.Steps)
	}
	if strings.Count(text, "\n") != 1 || !strings.HasPrefix(text, "ok    reach ") {
		t.Errorf("--step reach printed\n%s\nwant its one line", text)
	}
	if f.dialed.Load() != 0 {
		t.Errorf("--step reach dialed access, which comes after it")
	}
	if r.Usable {
		t.Errorf("--step reach: usable = true, want false: access and clock did not run")
	}

	f.in.Step = "access"
	if r, _, _ := f.run(); len(r.Steps) != 1 || r.Steps[0].Step != "access" || r.Steps[0].Status != OK || f.dialed.Load() != 1 || r.Usable {
		t.Errorf("--step access = %+v, dialed %d, usable %t, want access alone, dialed once, not usable", r.Steps, f.dialed.Load(), r.Usable)
	}

	f.in.Step = "clock"
	if r, _, _ := f.run(); len(r.Steps) != 1 || r.Steps[0].Step != "clock" || !r.Usable {
		t.Errorf("--step clock = %+v, usable %t, want clock alone, usable", r.Steps, r.Usable)
	}

	f.in.Step = "loaded"
	if r, _, _ := f.run(); len(r.Steps) != 1 || r.Steps[0].Step != "loaded" || f.dialed.Load() != 2 || r.Usable {
		t.Errorf("--step loaded = %+v, usable %t, want loaded alone, dialing nothing, not usable", r.Steps, r.Usable)
	}
	// A step before --step's that fails is printed too, with its fixes,
	// so that a recheck does not look clean: exit 1.
	f.writeConfig("project: " + testProject + "\nserver:\n  url: https://127.0.0.1:1\nkey: id_ed25519\n")
	f.in.Step = "access"
	r, text, _ = f.run()
	if len(r.Steps) != 2 || r.Steps[0].Step != "reach" || r.Steps[0].Status != Fail || len(r.Steps[0].Fixes) == 0 ||
		r.Steps[1].Step != "access" || r.Steps[1].Status != Skip || r.Exit() != 1 || r.Usable {
		t.Errorf("--step access, reach failing = %+v, exit %d, usable %t, want reach failing with its fixes, then access skipped, exit 1, not usable", r.Steps, r.Exit(), r.Usable)
	}
	if !strings.HasPrefix(text, "FAIL  reach ") || !strings.Contains(text, "fix (") || !strings.Contains(text, "skip  access ") || strings.Contains(text, "result") {
		t.Errorf("--step access, reach failing, printed\n%s\nwant reach's line and fixes, then access's", text)
	}

	if !Known("clock") || Known("nosuchstep") {
		t.Errorf("Known(clock), Known(nosuchstep) = %t, %t, want true, false", Known("clock"), Known("nosuchstep"))
	}
}

// TestSetupMode pins --setup: a setup script cannot see the
// environment's variables, so credential and access are skipped saying
// so, and the agent's steps still run.
func TestSetupMode(t *testing.T) {
	t.Parallel()
	f := newClaudeFixture(t)
	f.serveHTTPS()
	f.in.Setup = true
	r, text, _ := f.run()
	for _, name := range []string{"credential", "access"} {
		if s := step(t, r, name); s.Status != Skip || !strings.Contains(s.Found, "cannot see the environment's variables") {
			t.Errorf("--setup: %s = %s %q, want skip, saying why", name, s.Status, s.Found)
		}
	}
	if s := step(t, r, "sign-in-methods"); s.Status != OK {
		t.Errorf("--setup: sign-in-methods = %s %q, want it run", s.Status, s.Found)
	}
	if s := step(t, r, "mcp"); s.Status != Fail {
		t.Errorf("--setup: mcp = %s, want the agent's steps run", s.Status)
	}
	if f.dialed.Load() != 0 {
		t.Errorf("--setup dialed access")
	}
	if !strings.Contains(text, "result                 aries reaches its server from here; credential and access are checked in the session") {
		t.Errorf("--setup's result line:\n%s", text)
	}
}

// scenarios are runs that between them reach every step's failures and
// warnings, for the tests that hold every fix to its rules.
func scenarios(t *testing.T) map[string]*fixture {
	t.Helper()
	out := map[string]*fixture{}
	add := func(name string, set func(f *fixture)) {
		f := newFixture(t)
		set(f)
		out[name] = f
	}
	add("no config", func(*fixture) {})
	add("config one directory down", func(f *fixture) {
		writeFile(t, f.repo, "app/.aries.yaml", "project: "+testProject+"\n")
	})
	add("-C names no directory", func(f *fixture) { f.in.Dir, f.in.DirGiven = "/nonexistent/dir", true })
	add("bad config", func(f *fixture) { f.writeConfig("project: [\n") })
	add("bad transport", func(f *fixture) { f.serveHTTPS(); f.env["ARIES_TRANSPORT"] = "carrier-pigeon" })
	add("unreachable", func(f *fixture) {
		f.serveHTTPS()
		f.in.LookupHost = func(_ context.Context, host string) ([]string, error) {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
		f.writeConfig("project: " + testProject + "\nserver:\n  url: https://aries.example.com\nkey: id_ed25519\n")
	})
	add("key file missing", func(f *fixture) { f.serveHTTPS(); f.env["ARIES_KEY_FILE"] = "/nonexistent/agent_key" })
	add("refused", func(f *fixture) {
		f.serveHTTPS()
		f.refuse = proto.Errf(proto.CodeForbidden, "ask a project admin to add alice", "alice is not a member of project p")
	})
	add("clock", func(f *fixture) {
		f.serveHTTPS()
		f.in.Now = func() time.Time { return time.Now().Add(3 * time.Minute) }
	})
	add("git", func(f *fixture) {
		f.serveHTTPS()
		f.fail["git -C "+f.repo+" config user.name"] = true
		f.env["CLAUDE_CODE_REMOTE"] = "true"
		f.env["GIT_COMMITTER_NAME"] = "Bot"
	})
	add("gh signed out", func(f *fixture) { f.serveHTTPS(); f.fail["gh auth status"] = true })
	add("no gh", func(f *fixture) { f.serveHTTPS(); delete(f.paths, "gh") })
	add("other aries on PATH", func(f *fixture) { f.serveHTTPS(); f.paths["aries"] = "/usr/local/bin/aries" })
	return out
}

// TestEveryFixHasWhoAndThen holds every failure and warning to a fix,
// each saying who carries it out and what then; an agent's fix is only a
// read-only command or a flag on its next aries call.
func TestEveryFixHasWhoAndThen(t *testing.T) {
	t.Parallel()
	for name, f := range scenarios(t) {
		r, text, _ := f.run()
		for _, s := range r.Steps {
			if (s.Status == Fail || s.Status == Warn) && len(s.Fixes) == 0 {
				t.Errorf("%s: %s = %s %q has no fix\n%s", name, s.Step, s.Status, s.Found, text)
			}
			if s.Status != Fail && s.Status != Warn && len(s.Fixes) > 0 {
				t.Errorf("%s: %s = %s has fixes %v; only a failure or a warning has one", name, s.Step, s.Status, s.Fixes)
			}
			for i, fx := range s.Fixes {
				if fx.Fix == "" || !slices.Contains([]Who{WhoAgent, WhoPerson, WhoAdmin}, fx.Who) || !slices.Contains([]Then{Retry, Restart, Stop}, fx.Then) {
					t.Errorf("%s: %s's fix %+v lacks a fix, who or then", name, s.Step, fx)
				}
				if fx.Who == WhoAgent && i > 0 {
					t.Errorf("%s: %s's agent fix comes after another: %v", name, s.Step, s.Fixes)
				}
				if fx.Who == WhoAgent && !agentFix(fx.Fix) {
					t.Errorf("%s: %s's agent fix %q is neither a read-only command nor -C", name, s.Step, fx.Fix)
				}
			}
		}
	}
}

// agentFix reports whether a fix is one an agent may carry out.
func agentFix(fix string) bool {
	for _, p := range []string{"run aries -C ", "pass -C ", "git fetch origin"} {
		if strings.HasPrefix(fix, p) {
			return true
		}
	}
	return false
}

// TestTellTheUser pins that under an agent's harness each person's and
// admin's fix is printed for the user, and without one plainly.
func TestTellTheUser(t *testing.T) {
	t.Parallel()
	for name, f := range scenarios(t) {
		f.env["CLAUDECODE"] = "1"
		_, text, _ := f.run()
		for line := range strings.Lines(text) {
			if (strings.Contains(line, "fix (person): ") || strings.Contains(line, "fix (admin): ")) && !strings.Contains(line, "): stop and tell the user: ") {
				t.Errorf("%s: under Claude Code, %q is not for the user", name, line)
			}
		}
	}
	f := newFixture(t)
	if _, text, _ := f.run(); strings.Contains(text, "stop and tell the user") || !strings.Contains(text, "fix (person): ") {
		t.Errorf("with no harness, a person's fix is not plain:\n%s", text)
	}
}

// TestWords holds what doctor prints to the words of the design (§3.1):
// none of these.
func TestWords(t *testing.T) {
	t.Parallel()
	for name, f := range scenarios(t) {
		_, text, doc := f.run()
		for _, w := range []string{"chain", "welcome", "snapshot", "coarse copy", "pointer block", "the key variable", "identity"} {
			if strings.Contains(strings.ToLower(text+doc), w) {
				t.Errorf("%s: output says %q:\n%s", name, w, text)
			}
		}
	}
}

// TestTextBudget holds a typical run's text to about 800 tokens, 24
// lines, as the design's token figures are held (§4). The test's paths
// are counted as if its temporary directory were /tmp: a machine's, as
// long as macOS's, is not the typical run's. So is GOTMPDIR, where go
// test makes each t.TempDir when it is set, as CI sets it.
func TestTextBudget(t *testing.T) {
	t.Parallel()
	tmps := []string{filepath.Clean(os.TempDir())}
	if d := os.Getenv("GOTMPDIR"); d != "" {
		tmps = append([]string{filepath.Clean(d)}, tmps...)
	}
	for scenario, f := range scenarios(t) {
		// Each scenario as an agent's session prints it and as a person
		// with no agent sees it, its notes and the result's setup tail.
		for _, agent := range []bool{true, false} {
			name := scenario + ", no agent"
			delete(f.env, "CLAUDECODE")
			if agent {
				name = scenario
				f.env["CLAUDECODE"] = "1"
			}
			_, text, _ := f.run()
			for _, tmp := range tmps {
				text = strings.ReplaceAll(text, tmp, "/tmp")
			}
			if n := (len(text) + 2) / 3; n > 800 {
				t.Errorf("%s: text is about %d tokens, want at most 800:\n%s", name, n, text)
			}
			if n := strings.Count(text, "\n"); n > 30 {
				t.Errorf("%s: text is %d lines:\n%s", name, n, text)
			}
			for _, s := range Run(t.Context(), f.in).Steps {
				if len(s.Found) > maxFound+len("…") {
					t.Errorf("%s: %s's found is %d bytes, want at most about %d", name, s.Step, len(s.Found), maxFound)
				}
			}
		}
	}
}
