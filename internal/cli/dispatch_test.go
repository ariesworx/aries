package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/credential"
	"github.com/ariesworx/aries/internal/dispatch"
	"github.com/ariesworx/aries/internal/exectest"
	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/modellabels"
)

// noChanges is a forge with no pull requests.
type noChanges struct{}

func (noChanges) Open(context.Context) ([]forge.Change, error)          { return nil, nil }
func (noChanges) Change(context.Context, string) (*forge.Change, error) { return nil, nil }
func (noChanges) Required(context.Context, int) ([]forge.Check, error)  { return nil, nil }

// memStore is a credential store in memory.
type memStore struct {
	mu      sync.Mutex
	secrets map[string]string
}

func (m *memStore) Kind() credential.Kind { return credential.KindFile }
func (m *memStore) Name() string          { return "test store" }
func (m *memStore) Get(_ context.Context, name string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secrets[name]
	return s, ok, nil
}
func (m *memStore) Set(_ context.Context, name, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.secrets[name] = secret
	return nil
}
func (m *memStore) Remove(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.secrets, name)
	return nil
}

// dispatchEnv is an Env for the dispatch commands: a data directory of
// the test's own, the store given, and stdin.
type dispatchEnv struct {
	data, dir string
	store     *memStore
	stdin     string
	terminal  bool
	goos      string
	aries     string
	environ   []string
	noGH      bool
}

func newDispatchEnv(t *testing.T) *dispatchEnv {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".aries.yaml"), "project: 0f6e5c1a-1111-4222-8333-444455556666\nserver:\n  url: https://aries.example.com\n")
	return &dispatchEnv{data: t.TempDir(), dir: dir, store: &memStore{secrets: map[string]string{}}}
}

func (e *dispatchEnv) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	env := Env{Stdout: &out, Stderr: &errb, Stdin: strings.NewReader(e.stdin), Version: "v0.6.0",
		Getenv: func(k string) string {
			if k == "ARIES_DATA_DIR" {
				return e.data
			}
			return ""
		},
		Terminal:    func() bool { return e.terminal },
		GOOS:        e.goos,
		Credentials: func(context.Context) (credential.Store, error) { return e.store, nil },
	}
	// gh is on PATH unless the test says it is not, whatever this
	// machine has: the dispatcher reads the forge through it.
	env.LookPath = func(name string) (string, error) {
		if name == "gh" || name == "glab" {
			if e.noGH {
				return "", exec.ErrNotFound
			}
			return "/usr/bin/" + name, nil
		}
		return exec.LookPath(name)
	}
	// The forge has no pull requests: the test's origin is a directory,
	// which the gh on this machine would refuse to read.
	env.DispatchForge = func(string) dispatch.Changes { return noChanges{} }
	if e.aries != "" {
		env.Executable = func() (string, error) { return e.aries, nil }
	}
	if e.environ != nil {
		env.Environ = func() []string { return e.environ }
	}
	code := Run(t.Context(), append([]string{"-C", e.dir}, args...), env)
	return code, out.String(), errb.String()
}

// The loop refuses on Windows with a fix, while the command still builds
// there (rule 14).
func TestDispatchRefusesOnWindows(t *testing.T) {
	t.Parallel()
	e := newDispatchEnv(t)
	e.goos = "windows"
	code, _, errb := e.run(t, "dispatch", "run", "--dry-run", "--once")
	if code != ExitFailure || !strings.Contains(errb, "only on macOS and Linux") || !strings.Contains(errb, "fix: run aries dispatch on macOS or Linux") {
		t.Errorf("exit %d, stderr %q", code, errb)
	}
}

// An agent-metrics endpoint with a user name or password is refused before
// anything starts, without quoting it: a run's argv carries the endpoint,
// and other users of the machine can read argv (rule 2, ar-i2fxody6).
func TestDispatchRefusesEndpointWithCredentials(t *testing.T) {
	t.Parallel()
	e := newDispatchEnv(t)
	e.environ = []string{"PATH=" + os.Getenv("PATH"), "ARIES_AGENT_OTLP_ENDPOINT=https://alice:s3cret@collector.example.com"}
	code, out, errb := e.run(t, "dispatch", "run", "--dry-run", "--once")
	if code != ExitFailure || !strings.Contains(errb, "ARIES_AGENT_OTLP_ENDPOINT") || !strings.Contains(errb, "fix: ") ||
		!strings.Contains(errb, "otelHeadersHelper") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errb)
	}
	if strings.Contains(out+errb, "s3cret") {
		t.Errorf("the refusal quotes the password: %q %q", out, errb)
	}
}

// Mistakes on the command line are usage errors.
func TestDispatchUsage(t *testing.T) {
	t.Parallel()
	e := newDispatchEnv(t)
	for _, args := range [][]string{
		{"dispatch"}, {"dispatch", "go"}, {"dispatch", "run", "--json"}, {"dispatch", "run", "--capacity", "0"}, {"dispatch", "run", "--models", "haiku,"}, {"dispatch", "run", "--labels", "a,,b"},
		{"dispatch", "run", "extra"}, {"dispatch", "key"}, {"dispatch", "key", "show"},
		{"dispatch", "brief"}, {"dispatch", "brief", "ar-1", "ar-2"}, {"dispatch", "brief", "ar-1", "--harness", "codex"},
		{"dispatch", "brief", "ar-1", "--harness", "claude-code", "--note", "x"}, {"dispatch", "brief", "ar-1", "--record"},
		{"dispatch", "brief", "ar-1", "--record", "--session", "s"},
		{"dispatch", "brief", "ar-1", "--harness", "claude-code", "--record", "--model", "m"},
	} {
		// With --json the refusal is the one document on stdout.
		if code, out, errb := e.run(t, args...); code != ExitUsage || !strings.Contains(out+errb, "usage: aries dispatch") {
			t.Errorf("aries %s: exit %d, %q %q", strings.Join(args, " "), code, out, errb)
		}
	}
}

// The help says it is experimental (dispatcher.md §12).
func TestDispatchHelpSaysExperimental(t *testing.T) {
	t.Parallel()
	if out := helpText(t, "dispatch"); !strings.Contains(out, "experimental") {
		t.Errorf("aries help dispatch:\n%s", out)
	}
	_, top, _ := runCLI(t, "help")
	if _, under := listing(top); !slices.ContainsFunc(under["Experimental"], func(l string) bool { return strings.HasPrefix(l, "  dispatch ") }) {
		t.Errorf("aries help lists dispatch under Experimental:\n%s", top)
	}
}

// key set reads the key from stdin alone, keeps it in the store and
// never prints it; a terminal at stdin is refused, so a key typed would
// never show; remove removes it.
func TestDispatchKey(t *testing.T) {
	t.Parallel()
	e := newDispatchEnv(t)
	e.terminal = true
	if code, _, errb := e.run(t, "dispatch", "key", "set"); code != ExitFailure || !strings.Contains(errb, "never shows on the screen") {
		t.Errorf("from a terminal: exit %d, %q", code, errb)
	}
	e.terminal = false
	e.stdin = "two words\n"
	if code, _, _ := e.run(t, "dispatch", "key", "set"); code != ExitFailure {
		t.Error("two words were kept as a key")
	}
	e.stdin = "sk-test-not-a-key\n"
	code, out, errb := e.run(t, "dispatch", "key", "set")
	if code != ExitOK || !strings.Contains(out, "kept the API key in test store") {
		t.Fatalf("exit %d, %q %q", code, out, errb)
	}
	if strings.Contains(out+errb, "sk-test") {
		t.Error("the key was printed")
	}
	if got := e.store.secrets[dispatch.KeyName]; got != "sk-test-not-a-key" {
		t.Errorf("kept %q", got)
	}
	if code, out, _ := e.run(t, "dispatch", "key", "remove"); code != ExitOK || !strings.Contains(out, "removed") || len(e.store.secrets) != 0 {
		t.Errorf("remove: exit %d, %q, %v", code, out, e.store.secrets)
	}
}

// status reads the state file alone; stop with no dispatcher running
// says so and asks nothing of one.
func TestDispatchStatusAndStop(t *testing.T) {
	t.Parallel()
	e := newDispatchEnv(t)
	code, out, _ := e.run(t, "dispatch", "status")
	if code != ExitOK || !strings.Contains(out, "dispatcher: not running") || !strings.Contains(out, "runs: none") {
		t.Errorf("no state: exit %d\n%s", code, out)
	}
	paths := dispatch.PathsFor(e.data, "0f6e5c1a-1111-4222-8333-444455556666")
	at := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	// PID 7 names no process of this session: the run is unended in the
	// state, but its process is gone, so status says it ended unknown.
	s := &dispatch.State{Failures: 1, Hold: dispatch.HoldBudget, HoldWhy: "past the cap",
		Budget: dispatch.Budget{Day: "2026-10-20", Output: 1400000, Cap: 1300000, At: at},
		Runs: []*dispatch.Run{
			{Issue: "ar-1", Session: "s-1", Model: "opus", PID: 7, Started: at, Worktree: "/w/ar-1"},
			{Issue: "ar-2", Session: "s-2", Model: "sonnet", PID: 8, Started: at, Ended: at, Outcome: dispatch.OutcomeOK,
				PR: "https://example.com/pr/9", CI: dispatch.ChecksPass, Cleaned: true},
		}}
	if err := s.Write(paths.State); err != nil {
		t.Fatal(err)
	}
	_, out, _ = e.run(t, "dispatch", "status")
	for _, want := range []string{"hold: budget: past the cap", "budget: 1400000 of 1300000 capped output tokens (Opus and the labels marked capped) on 2026-10-20",
		"CI failures in a row: 1", "runs: 0 live, 2 ended", "ar-1  opus  ended unknown  session s-1  pid 7", "ar-2  sonnet  ended ok",
		"https://example.com/pr/9  ci pass  cleaned"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	// The filters show only while a dispatcher runs.
	if strings.Contains(out, "scope:") {
		t.Errorf("status shows a scope with no filters:\n%s", out)
	}
	var sb strings.Builder
	f := dispatch.Filter{Models: []string{"haiku"}, Labels: []string{"trial"}}
	printDispatchStatus(&sb, &dispatch.State{PID: 9, Models: f.Models, Labels: f.Labels}, true, "")
	if !strings.Contains(sb.String(), "scope: only models haiku; only labels trial") {
		t.Errorf("a running dispatcher's status lacks its scope:\n%s", sb.String())
	}
	sb.Reset()
	swept := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	printDispatchStatus(&sb, &dispatch.State{Sweep: dispatch.Sweep{At: swept, Main: "c0ffee", Due: true, Reworks: []*dispatch.Rework{
		{PR: 7, Issue: "ar-1", Kind: dispatch.ReworkConflict, Action: dispatch.SweepResume, Run: "s-1", At: swept},
		{PR: 8, Issue: "ar-2", Kind: dispatch.ReworkChecks, Action: dispatch.SweepHeld, At: swept},
		{PR: 9, Kind: dispatch.ReworkConflict, Action: dispatch.SweepNamed, Rule: dispatch.SweepNoIssue, At: swept},
	}}}, false, "")
	for _, want := range []string{"last sweep: ", "main c0ffee, another due at the next wake",
		"PR 7  ar-1  conflict  resume  session s-1", "PR 9    conflict  named [no-issue]"} {
		if !strings.Contains(sb.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, sb.String())
		}
	}
	if strings.Contains(sb.String(), "PR 8") {
		t.Errorf("status shows a PR a live session holds before it is named:\n%s", sb.String())
	}
	sb.Reset()
	printDispatchStatus(&sb, &dispatch.State{PID: 9, RunsLock: "dispatch/runs/alice", Capacity: 4}, true, "")
	if want := "run slots: dispatch/runs/alice, 4 at once (this principal's)"; !strings.Contains(sb.String(), want) {
		t.Errorf("status lacks %q:\n%s", want, sb.String())
	}
	sb.Reset()
	printDispatchStatus(&sb, &dispatch.State{Models: f.Models}, false, "")
	if strings.Contains(sb.String(), "scope:") {
		t.Errorf("a stopped dispatcher's status shows a scope:\n%s", sb.String())
	}
	_, out, _ = e.run(t, "--json", "dispatch", "status")
	var doc struct {
		Running bool            `json:"running"`
		State   *dispatch.State `json:"state"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Running || len(doc.State.Runs) != 2 {
		t.Errorf("--json: %v %+v\n%s", err, doc, out)
	}
	code, out, _ = e.run(t, "dispatch", "stop", "--now")
	if code != ExitOK || !strings.Contains(out, "no dispatcher runs") || !strings.Contains(out, dispatch.PauseLock) {
		t.Errorf("stop: exit %d, %q", code, out)
	}
	if _, err := os.Stat(paths.Stop); err == nil {
		t.Error("stop left a request for a dispatcher that does not run")
	}
}

// standinAries is a shell script that answers as aries would for a
// dry run's reads, recording each command line, and refuses anything
// else.
const standinAries = `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in
    -C) shift 2 ;;
    --json|--no-queue) shift ;;
    *) break ;;
  esac
done
echo "$*" >> "$RECORD"
case "$1 $2" in
  "ready "*) echo '{"issues":[{"id":"ar-1","title":"a","status":"open","priority":1},{"id":"ar-2","title":"b","status":"open","priority":2}]}' ;;
  "show ar-1") echo '{"issue":{"id":"ar-1","title":"a","status":"open","type":"feature","priority":1,"labels":["model:opus"]}}' ;;
  "show ar-2") echo '{"issue":{"id":"ar-2","title":"b","status":"open","type":"bug","priority":2,"labels":["human","model:opus"]}}' ;;
  "cost "*) echo '{"by":"model","groups":[{"key":"claude-opus-5-5","output":12,"cost_usd":"0"}],"total":{"key":"","cost_usd":"0"}}' ;;
  "lock list") echo '{"locks":[]}' ;;
  "whoami ") echo '{"principal":"alice","project":"0f6e5c1a-1111-4222-8333-444455556666"}' ;;
  *) echo '{"error":{"code":"invalid","message":"the stand-in does not do that"}}'; exit 1 ;;
esac
`

// dispatch slot names the caller's run-slot lock with no dispatcher
// running, through whoami in the caller's own session, and takes nothing.
func TestDispatchSlot(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	e := newDispatchEnv(t)
	e.aries = filepath.Join(t.TempDir(), "aries")
	if err := exectest.WriteFile(e.aries, []byte(standinAries), 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(t.TempDir(), "record")
	e.environ = []string{"PATH=" + os.Getenv("PATH"), "RECORD=" + record, "ARIES_SESSION=desk-1"}
	code, out, errb := e.run(t, "dispatch", "slot")
	if code != ExitOK || out != "dispatch/runs/alice\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errb)
	}
	if want := "`aries lock acquire dispatch/runs/alice --capacity 4 --for 4h`"; !strings.Contains(errb, want) {
		t.Errorf("stderr lacks %q:\n%s", want, errb)
	}
	code, out, _ = e.run(t, "--json", "dispatch", "slot")
	var doc struct {
		Principal, Lock string
		Capacity        int
	}
	if err := json.Unmarshal([]byte(out), &doc); code != ExitOK || err != nil || doc != (struct {
		Principal, Lock string
		Capacity        int
	}{"alice", "dispatch/runs/alice", 4}) {
		t.Errorf("--json: exit %d, %v, %+v\n%s", code, err, doc, out)
	}
	b, err := os.ReadFile(record) //nolint:gosec // the stand-in's record, in the test's directory
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(b)); got != "whoami\nwhoami" {
		t.Errorf("dispatch slot ran aries %q; want whoami alone", got)
	}
	if code, _, _ := e.run(t, "dispatch", "slot", "extra"); code != ExitUsage {
		t.Errorf("dispatch slot extra: exit %d", code)
	}
}

// dispatch slot --hook, through aries's wiring: another tool gets no
// decision, and a worker's start that cannot read the locks (no
// .aries.yaml here) is refused, with exit 0 either way, as a hook. Its
// settings go with --hook alone. internal/dispatch's TestSlotHook has
// each decision.
func TestDispatchSlotHook(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the hook refuses every worker start off macOS and Linux")
	}
	start := `{"session_id":"s1","tool_name":"mcp__claude-code-remote__create_session","tool_input":{"tags":["aries-worker"]}}`
	tests := []struct {
		name  string
		args  []string
		stdin string
		// server: the .aries.yaml's server URL; "" writes no .aries.yaml.
		server string
		// config: the .aries.yaml's whole text, in place of server's.
		config string
		// deny: the reason holds it; "" is no output.
		deny string
	}{
		{name: "the locks cannot be read", args: []string{"--principal", "bob-worker"}, stdin: start,
			server: "https://127.0.0.1:1", deny: "could not read the lock dispatch/pause"},
		{name: "no project to count", args: []string{"--principal", "bob-worker"}, stdin: start,
			deny: "no project to count the starts of"},
		{name: "no principal", stdin: start, deny: "needs --principal"},
		{name: "a flag that does not parse", args: []string{"--principal", "bob-worker", "--windo", "5m"}, stdin: start,
			deny: "settings are wrong"},
		{name: "an argument", args: []string{"--principal", "bob-worker", "extra"}, stdin: start,
			deny: "takes no arguments"},
		{name: "a flag that does not parse passes a start with no tags", args: []string{"--principal", "bob-worker", "--windo", "5m"},
			stdin: `{"tool_name":"mcp__claude-code-remote__create_session","tool_input":{"title":"t"}}`},
		{name: "a tag after a flag that does not parse", args: []string{"--principal", "bob-worker", "--windo", "5m", "--tag", "my-worker"},
			stdin: `{"tool_name":"mcp__claude-code-remote__create_session","tool_input":{"tags":["my-worker"]}}`, deny: "settings are wrong"},
		{name: "a .aries.yaml that does not load", args: []string{"--principal", "bob-worker"}, stdin: start,
			config: "project: [\n", deny: ".aries.yaml"},
		{name: "input that is not JSON", args: []string{"--principal", "bob-worker"}, stdin: "{", deny: "not Claude Code's PreToolUse JSON"},
		{name: "another tool", args: []string{"--principal", "bob-worker"}, stdin: `{"tool_name":"Bash","tool_input":{"command":"ls"}}`},
		{name: "another start", args: []string{"--principal", "bob-worker"},
			stdin: `{"tool_name":"mcp__claude-code-remote__create_session","tool_input":{"tags":["frontend"]}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newDispatchEnv(t)
			e.dir = t.TempDir()
			switch {
			case tt.config != "":
				writeFile(t, filepath.Join(e.dir, ".aries.yaml"), tt.config)
			case tt.server != "": // a server that refuses every connection
				writeFile(t, filepath.Join(e.dir, ".aries.yaml"), "project: 0f6e5c1a-1111-4222-8333-444455556666\nserver:\n  url: "+tt.server+"\n")
			}
			if err := os.Chmod(e.data, 0o700); err != nil { //nolint:gosec // a directory: the data directory is the user's alone
				t.Fatal(err)
			}
			e.stdin = tt.stdin
			code, out, errb := e.run(t, append([]string{"dispatch", "slot", "--hook"}, tt.args...)...)
			if code != ExitOK {
				t.Fatalf("exit %d, stderr %q", code, errb)
			}
			if tt.deny == "" {
				if out != "" {
					t.Fatalf("stdout %q, want nothing", out)
				}
				return
			}
			var d struct {
				Specific struct {
					Decision string `json:"permissionDecision"`
					Reason   string `json:"permissionDecisionReason"`
				} `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal([]byte(out), &d); err != nil {
				t.Fatalf("stdout %q: %v", out, err)
			}
			if d.Specific.Decision != "deny" || !strings.Contains(d.Specific.Reason, tt.deny) || !strings.Contains(d.Specific.Reason, "\nfix: ") {
				t.Errorf("decision %+v, want a deny saying %q with a fix", d.Specific, tt.deny)
			}
		})
	}
	e := newDispatchEnv(t)
	if code, _, errb := e.run(t, "dispatch", "slot", "--principal", "bob-worker"); code != ExitUsage || !strings.Contains(errb, "go with --hook") {
		t.Errorf("--principal without --hook: exit %d, stderr %q", code, errb)
	}
	// --hook=false is no hook, so a flag error is a usage error.
	if code, out, errb := e.run(t, "dispatch", "slot", "--hook=false", "--windo", "5m"); code != ExitUsage || out != "" {
		t.Errorf("--hook=false with a bad flag: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

// A dry run, end to end through aries's wiring: it reads ready, each
// issue, the cost, the pause lock and the slots, says what it would
// start and skip and why, and claims, makes, writes and starts nothing,
// with no key.
func TestDispatchDryRun(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the loop does not run on Windows")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	e := newDispatchEnv(t)
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", e.dir}, args...)...).CombinedOutput(); err != nil { //nolint:gosec // git, with the test's arguments
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// publish commits the model labels and pushes that commit to origin's
	// main, which is where dispatch run reads them: from origin's server,
	// never a local ref.
	origin := filepath.Join(t.TempDir(), "origin.git")
	publish := func(msg string) {
		t.Helper()
		git("add", "--all")
		git("-c", "user.name=alice", "-c", "user.email=alice@example.com", "commit", "--quiet", "--allow-empty", "-m", msg)
		git("push", "--quiet", "origin", "HEAD:main")
	}
	git("init", "--quiet", "--initial-branch=main")
	git("init", "--quiet", "--bare", "--initial-branch=main", origin)
	git("remote", "add", "origin", origin)
	publish("first")
	// Without the brief template it refuses before it reads anything.
	if code, out, errb := e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure || !strings.Contains(out+errb, ".aries/brief.txt is missing") {
		t.Errorf("no template: exit %d, %q %q", code, out, errb)
	}
	tmpl, err := os.ReadFile(filepath.Join("..", "..", ".aries", "brief.txt"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(e.dir, ".aries", "brief.txt"), string(tmpl))
	// Without the guard's policy it refuses too (docs/design/guard.md,
	// decision 4), and with one it cannot load.
	if code, out, errb := e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure ||
		!strings.Contains(out+errb, ".aries/guard.yaml is missing") || !strings.Contains(out+errb, "fix: add .aries/guard.yaml") {
		t.Errorf("no policy: exit %d, %q %q", code, out, errb)
	}
	writeFile(t, filepath.Join(e.dir, ".aries", "guard.yaml"), "version: 1\nalow: []\n")
	if code, out, errb := e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure || !strings.Contains(out+errb, `unknown key "alow"`) {
		t.Errorf("a bad policy: exit %d, %q %q", code, out, errb)
	}
	pol, err := os.ReadFile(filepath.Join("..", "..", ".aries", "guard.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(e.dir, ".aries", "guard.yaml"), string(pol))
	// With no forge it refuses: it reads its runs' PRs from GitHub alone.
	e.noGH = true
	if code, out, errb := e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure ||
		!strings.Contains(out+errb, "has none: gh is not on PATH") || !strings.Contains(out+errb, "fix: install gh") {
		t.Errorf("no gh: exit %d, %q %q", code, out, errb)
	}
	e.noGH = false
	cfg := filepath.Join(e.dir, ".aries.yaml")
	plain, err := os.ReadFile(cfg) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, cfg, string(plain)+"forge:\n  kind: none\n")
	if code, out, errb := e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure || !strings.Contains(out+errb, "forge.kind is none") {
		t.Errorf("forge none: exit %d, %q %q", code, out, errb)
	}
	// GitLab is a forge, and not one the dispatcher reads yet: refused
	// as that, with glab on PATH or not.
	e.noGH = true
	writeFile(t, cfg, string(plain)+"forge:\n  kind: gitlab\n")
	if code, out, errb := e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure ||
		!strings.Contains(out+errb, "GitHub alone, and forge.kind is gitlab") {
		t.Errorf("forge gitlab, no glab: exit %d, %q %q", code, out, errb)
	}
	e.noGH = false
	if code, out, errb := e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure ||
		!strings.Contains(out+errb, "GitHub alone, and forge.kind is gitlab") || !strings.Contains(out+errb, "fix: ") {
		t.Errorf("forge gitlab: exit %d, %q %q", code, out, errb)
	}
	writeFile(t, cfg, string(plain))
	bin := t.TempDir()
	e.aries = filepath.Join(bin, "aries")
	if err := exectest.WriteFile(e.aries, []byte(standinAries), 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(t.TempDir(), "record")
	e.environ = []string{"PATH=" + os.Getenv("PATH"), "RECORD=" + record}
	code, out, errb := e.run(t, "dispatch", "run", "--dry-run", "--once")
	if code != ExitOK {
		t.Fatalf("exit %d\nstdout %s\nstderr %s", code, out, errb)
	}
	for _, want := range []string{"wake start", "would start ar-1 (model opus)", "skip ar-2 [human]: labeled human"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	// It names the principal's own run-slot lock, and counts its holders.
	if want := "runs take slots of dispatch/runs/alice, alice's own, 4 at once"; !strings.Contains(errb, want) {
		t.Errorf("stderr lacks %q:\n%s", want, errb)
	}
	// The filters skip with a rule of their own, and are named.
	code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once", "--models", "haiku,sonnet")
	if code != ExitOK || !strings.Contains(out, "only models haiku,sonnet") || !strings.Contains(out, "skip ar-1 [only-models]: ") || strings.Contains(out, "would start") {
		t.Errorf("--models: exit %d\nstdout %s\nstderr %s", code, out, errb)
	}
	code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once", "--labels", "trial")
	if code != ExitOK || !strings.Contains(out, "skip ar-1 [only-labels]: ") {
		t.Errorf("--labels: exit %d\nstdout %s\nstderr %s", code, out, errb)
	}
	code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once", "--models", "gpt")
	if code != ExitUsage || !strings.Contains(errb+out, "unknown model") || !strings.Contains(errb+out, "fix: use one of haiku, opus, sonnet") {
		t.Errorf("--models gpt: exit %d, %q %q", code, out, errb)
	}
	if code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once", "--labels", "a,,b"); code != ExitUsage || !strings.Contains(errb+out, "empty label") {
		t.Errorf("--labels a,,b: exit %d, %q %q", code, out, errb)
	}
	// Without .aries/models.yaml on origin's main it says it takes the
	// built-in labels, whatever the checkout or a local origin/main holds.
	writeFile(t, filepath.Join(e.dir, ".aries", "models.yaml"), "version: 1\nlabels:\n  big: {harness: claude-code, model: example-big-2}\n")
	git("add", "--all")
	git("-c", "user.name=alice", "-c", "user.email=alice@example.com", "commit", "--quiet", "-m", "local labels")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	git("branch", "origin/main", "HEAD")
	if _, _, errb = e.run(t, "dispatch", "run", "--dry-run", "--once"); !strings.Contains(errb, "model labels: the built-in model:haiku, model:opus, model:sonnet (no .aries/models.yaml at main@") {
		t.Errorf("stderr does not name the built-in labels:\n%s", errb)
	}
	if code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once", "--models", "big"); code != ExitUsage {
		t.Errorf("--models big, in the checkout and a local origin/main alone: exit %d, %q %q", code, out, errb)
	}
	git("branch", "-D", "origin/main")
	// Merged to origin's main, its labels are the ones picked and --models takes.
	writeFile(t, filepath.Join(e.dir, ".aries", "models.yaml"), "version: 1\nlabels:\n  opus: {harness: claude-code, model: example-opus-1}\n  big: {harness: claude-code, model: example-big-2}\n")
	publish("labels")
	code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once", "--models", "big")
	if code != ExitOK || !strings.Contains(out, "only models big") || strings.Contains(errb, "built-in") {
		t.Errorf("--models big: exit %d\nstdout %s\nstderr %s", code, out, errb)
	}
	if code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once", "--models", "haiku"); code != ExitUsage || !strings.Contains(errb+out, "fix: use one of big, opus") {
		t.Errorf("--models haiku, not in the file: exit %d, %q %q", code, out, errb)
	}
	// A malformed file on origin's main refuses the run, naming the file.
	writeFile(t, filepath.Join(e.dir, ".aries", "models.yaml"), "version: 1\nlabels:\n  big: {harness: other, model: example-big-2}\n")
	publish("bad labels")
	if code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure ||
		!strings.Contains(errb+out, modellabels.File) || !strings.Contains(errb+out, `harness "other"`) || !strings.Contains(errb+out, "(at main@") ||
		!strings.Contains(errb+out, "fix: correct it by pull request") {
		t.Errorf("a malformed models file: exit %d, %q %q", code, out, errb)
	}
	// One too large is refused with a fix of its own.
	writeFile(t, filepath.Join(e.dir, ".aries", "models.yaml"), "version: 1\n"+strings.Repeat("#\n", modellabels.MaxBytes))
	publish("large labels")
	if code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure ||
		!strings.Contains(errb+out, "larger than") || strings.Contains(errb+out, "correct it by pull request") || !strings.Contains(errb+out, "fix: make it at most 64 KiB") {
		t.Errorf("a large models file: exit %d, %q %q", code, out, errb)
	}
	if err := os.Remove(filepath.Join(e.dir, ".aries", "models.yaml")); err != nil {
		t.Fatal(err)
	}
	publish("no labels")
	// Without origin's server it cannot know what was merged, and says
	// so: no local ref stands in.
	git("remote", "set-url", "origin", "http://"+clienttest.DeadPort(t)+"/origin.git")
	if code, out, errb = e.run(t, "dispatch", "run", "--dry-run", "--once"); code != ExitFailure ||
		!strings.Contains(errb+out, "origin could not be reached") || !strings.Contains(errb+out, "fix: try again once origin answers") {
		t.Errorf("origin away: exit %d, %q %q", code, out, errb)
	}
	git("remote", "set-url", "origin", origin)
	b, err := os.ReadFile(record) //nolint:gosec // the stand-in's record, in the test's directory
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		cmd, _, _ := strings.Cut(line, " ")
		if cmd != "ready" && cmd != "show" && cmd != "cost" && cmd != "lock" && cmd != "whoami" {
			t.Errorf("a dry run ran aries %s", line)
		}
		if strings.HasPrefix(line, "lock ") && !strings.HasPrefix(line, "lock list ") {
			t.Errorf("a dry run ran aries %s", line)
		}
		if line == "lock list dispatch/runs" {
			t.Errorf("a dry run counted the shared lock's holders, not alice's: %s", line)
		}
	}
	paths := dispatch.PathsFor(e.data, "0f6e5c1a-1111-4222-8333-444455556666")
	if _, err := os.Stat(paths.State); err == nil {
		t.Error("a dry run wrote the state file")
	}
	if _, err := os.Stat(paths.Log); err == nil {
		t.Error("a dry run created the log")
	}
	if _, err := os.Stat(filepath.Join(e.dir, ".aries-dispatch")); err == nil {
		t.Error("a dry run made the worktrees' directory")
	}
	// Without --dry-run and with no key kept, it refuses, naming the fix.
	code, _, errb = e.run(t, "dispatch", "run", "--once")
	if code != ExitFailure || !strings.Contains(errb, "fix: keep one with `aries dispatch key set`") {
		t.Errorf("with no key: exit %d, %q", code, errb)
	}
}
