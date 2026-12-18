package dispatch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/agenttel"
)

// KillGrace is how long `aries lock run` gives the harness after the
// interrupt it passes on before it kills it. It is longer than the
// dispatcher's own wait from SIGINT to SIGTERM (Config.StopGrace, 30
// seconds), so that a harness flushing its transcript is not killed
// before that wait ends and the terminate is delivered.
const KillGrace = 40 * time.Second

// Claude launches headless Claude Code runs under the run-slot lock
// Spec.Lock names (dispatcher.md §5, §10, §11):
//
//	aries -C WORKTREE lock run dispatch/runs/PRINCIPAL --capacity N --for 10m --grace 40s -- \
//	  claude -p --session-id SESSION --model MODEL --output-format json \
//	  --permission-mode dontAsk --settings SETTINGS --allowedTools … --disallowedTools …
//
// without --wait, so a full lock is refused and the run never starts.
// The brief is the run's stdin; its output goes to the run's log file.
// Each run is a process group of its own, which outlives the dispatcher.
// The tool lists are the run's own, rendered from its snapshot of the
// policy (Spec.Allowed, Spec.Denied), and SETTINGS pins pinnedEnv empty,
// pins the telemetry variables to Spec.Telemetry (agenttel.Pins), and
// adds `aries guard --hook` as a PreToolUse hook that blocks the call
// when the guard fails (docs/design/guard.md §6, §8).
type Claude struct {
	// Aries is the aries binary, which takes the lock and is the guard;
	// Claude is the harness's binary ("claude" on PATH when empty).
	Aries, Claude string
	// MaxBudgetUSD, when set, is each run's --max-budget-usd.
	MaxBudgetUSD string
}

// GuardMatcher is the tools the guard's PreToolUse hook is run for, and
// GuardTimeout its timeout in seconds (docs/design/guard.md §3, §11).
const (
	GuardMatcher = "Bash|Edit|Write|NotebookEdit"
	GuardTimeout = 5
)

// pinnedEnv is each variable that chooses a run's provider, endpoint,
// credentials other than the dispatcher's key, request headers or model:
// a run's --settings pins each of them empty (ar-6ybdukuk). runEnv keeps
// them out of the run's environment, but Claude Code also takes env from
// its settings files, user (in CLAUDE_CONFIG_DIR), project and local,
// and those replace the environment's values; --settings outranks all
// three, and under an empty value Claude Code takes its default. Claude
// Code 2.1.337 was checked against loopback stand-ins: each file's
// ANTHROPIC_BASE_URL and ANTHROPIC_DEFAULT_OPUS_MODEL moved a run with
// --model opus, and with these pins the run went to the default endpoint
// with the built-in model ID. The list is the variables of that kind the
// 2.1.337 binary reads. ANTHROPIC_API_KEY is not among them: the key
// reaches a run in its environment alone, never its argv (rule 2). The
// pins outrank the process's environment too, so the routes slice
// (ar-yxlvp53v, docs/design/open-weight-models.md §4) must take a route's
// variables out of them: its endpoint and model may go in --settings,
// being no secret, but an empty ANTHROPIC_AUTH_TOKEN pin cannot stand
// while a route's token comes by the environment.
var pinnedEnv = []string{
	// The provider.
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_USE_MANTLE",
	"CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_USE_GATEWAY",
	// The endpoint.
	"ANTHROPIC_BASE_URL", "ANTHROPIC_API_HOST", "ANTHROPIC_UNIX_SOCKET", "ANTHROPIC_BEDROCK_BASE_URL",
	"ANTHROPIC_BEDROCK_MANTLE_BASE_URL", "ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_FOUNDRY_BASE_URL",
	"ANTHROPIC_FOUNDRY_RESOURCE", "ANTHROPIC_AWS_BASE_URL", "ANTHROPIC_GOOGLE_CLOUD_BASE_URL",
	// Credentials other than the dispatcher's key, and what selects them.
	"ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_PROFILE", "ANTHROPIC_CONFIG_DIR",
	"ANTHROPIC_IDENTITY_TOKEN", "ANTHROPIC_IDENTITY_TOKEN_FILE", "ANTHROPIC_FEDERATION_RULE_ID",
	"ANTHROPIC_ORGANIZATION_ID", "ANTHROPIC_WORKSPACE_ID", "ANTHROPIC_SERVICE_ACCOUNT_ID", "ANTHROPIC_SCOPE",
	"ANTHROPIC_FOUNDRY_API_KEY", "ANTHROPIC_FOUNDRY_AUTH_TOKEN", "ANTHROPIC_AWS_API_KEY",
	"ANTHROPIC_AWS_WORKSPACE_ID", "ANTHROPIC_GOOGLE_CLOUD_PROJECT", "ANTHROPIC_GOOGLE_CLOUD_WORKSPACE_ID",
	"ANTHROPIC_VERTEX_PROJECT_ID",
	// Headers sent with every request.
	"ANTHROPIC_CUSTOM_HEADERS", "ANTHROPIC_BETAS",
	// The model, and what an alias such as --model opus resolves to.
	"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_MODEL", "ANTHROPIC_SMALL_FAST_MODEL",
	"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL",
	"ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_CUSTOM_MODEL_OPTION", "CLAUDE_CODE_SUBAGENT_MODEL",
}

// runSettings is the --settings of a run: pinnedEnv, each empty; gh's
// token variables (ghTokenVars), each empty, so that a settings file's
// env cannot hand a run the token runEnv keeps out of its environment
// (ar-qeuzucwc), and gh, which takes an empty one for unset, uses its
// stored sign-in; the
// telemetry variables of agenttel.Vars, each at its value in telemetry
// (agenttel.Env's for the run) or empty (agenttel.Pins, ar-i2fxody6), so
// that a settings file can neither turn the export on, route it, nor add
// content to it; and the guard as a PreToolUse hook, run by the aries
// binary at aries, which fails closed.
func runSettings(aries string, telemetry []string) string {
	type hook struct {
		Type      string `json:"type"`
		Command   string `json:"command"`
		Timeout   int    `json:"timeout"`
		OnFailure string `json:"onFailure"`
	}
	type group struct {
		Matcher string `json:"matcher"`
		Hooks   []hook `json:"hooks"`
	}
	env := agenttel.Pins(telemetry)
	for _, k := range pinnedEnv {
		env[k] = ""
	}
	for _, k := range ghTokenVars {
		env[k] = ""
	}
	b, _ := json.Marshal(map[string]any{"env": env, "hooks": map[string][]group{"PreToolUse": {{Matcher: GuardMatcher,
		Hooks: []hook{{Type: "command", Command: shellQuote(aries) + " guard --hook", Timeout: GuardTimeout, OnFailure: "block"}}}}}})
	return string(b) // plain strings: cannot fail
}

// shellQuote quotes s for the shell Claude Code runs a hook's command
// with: bare when it is plain, else in single quotes.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:@%+=,-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Argv is the command line of the run sp describes. It holds no brief
// and no key.
func (c *Claude) Argv(sp Spec) []string {
	claude := c.Claude
	if claude == "" {
		claude = "claude"
	}
	// A rework resumes the ended run's own session, in its worktree
	// (dispatcher.md §8, §10).
	sessionFlag := "--session-id"
	if sp.Resume {
		sessionFlag = "--resume"
	}
	argv := []string{c.Aries, "-C", sp.Dir, "lock", "run", sp.Lock,
		"--capacity", strconv.Itoa(sp.Capacity), "--for", sp.Lease.String(),
		"--grace", KillGrace.String(), "--",
		claude, "-p", sessionFlag, sp.Session, "--model", sp.Model,
		"--output-format", "json", "--permission-mode", "dontAsk"}
	if c.MaxBudgetUSD != "" {
		argv = append(argv, "--max-budget-usd", c.MaxBudgetUSD)
	}
	argv = append(argv, "--settings", runSettings(c.Aries, sp.Telemetry))
	argv = append(append(argv, "--allowedTools"), sp.Allowed...)
	return append(append(argv, "--disallowedTools"), sp.Denied...)
}

// Launch starts the run in its worktree, in a process group of its own,
// with the brief on stdin through a file that is gone once the run has
// it, and its output appended to sp.Log, 0600.
func (c *Claude) Launch(_ context.Context, sp Spec) (Process, error) {
	if err := os.MkdirAll(filepath.Dir(sp.Log), 0o700); err != nil {
		return nil, err
	}
	out, err := os.OpenFile(sp.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	in, err := briefFile(filepath.Dir(sp.Log), sp.Brief)
	if err != nil {
		_ = out.Close()
		return nil, err
	}
	defer func() { _ = in.Close() }()
	argv := c.Argv(sp)
	// Not CommandContext: the run outlives the dispatcher's context, and
	// is stopped by signal alone.
	cmd := exec.Command(argv[0], argv[1:]...) //nolint:gosec // aries and the harness, with arguments built here
	cmd.Dir, cmd.Env = sp.Dir, sp.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, out
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		_ = out.Close()
		return nil, err
	}
	p := &proc{pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		_ = out.Close()
		p.exit = Classify(exitCode(err), tail(sp.Log, 64<<10))
		close(p.done)
	}()
	return p, nil
}

// briefFile writes the brief to a file of its own in dir, 0600, removes
// its name and returns it open at its start: the run reads it as stdin,
// and nothing is left on disk.
func briefFile(dir, brief string) (*os.File, error) {
	f, err := os.CreateTemp(dir, ".brief-*")
	if err != nil {
		return nil, err
	}
	_ = os.Remove(f.Name())
	if _, err := io.WriteString(f, brief); err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// Adopt finds pid running with session in its command line, and watches
// it until it ends; how it ended is unknown.
func (c *Claude) Adopt(pid int, session string) (Process, bool) {
	if !alive(pid, session) {
		return nil, false
	}
	p := &proc{pid: pid, done: make(chan struct{}), exit: Exit{Code: -1, Outcome: OutcomeUnknown}}
	go func() {
		for alive(pid, session) {
			time.Sleep(5 * time.Second)
		}
		close(p.done)
	}()
	return p, true
}

// proc is a run's process group.
type proc struct {
	pid  int
	done chan struct{}
	exit Exit
}

func (p *proc) PID() int              { return p.pid }
func (p *proc) Done() <-chan struct{} { return p.done }
func (p *proc) Exit() Exit            { return p.exit }
func (p *proc) Interrupt() error      { return signalGroup(p.pid, false) }
func (p *proc) Terminate() error      { return signalGroup(p.pid, true) }

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		if c := ee.ExitCode(); c >= 0 {
			return c
		}
	}
	return 1
}

// tail is the last n bytes of the file at path.
func tail(path string, n int64) []byte {
	f, err := os.Open(path) //nolint:gosec // the run's own log, in the dispatcher's directory
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err == nil && fi.Size() > n {
		_, _ = f.Seek(-n, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	return b
}

// authWords are what an authentication or billing failure of the model
// says: every later run would fail the same way. keyWords name the
// model's key or billing alone; the rest are general, and a line that
// names the forge's host (forgeWords) or its CLI, gh, as a word of its
// own (namesGH) is the forge refusing gh, which is no reason to stop
// every run.
var (
	keyWords   = []string{"invalid api key", "/login", "credit balance is too low", "x-api-key"}
	authWords  = []string{"authentication", "oauth", "401", "unauthorized"}
	forgeWords = []string{"github", "http 401", "bad credentials"}
)

// Classify says how a run ended from its exit code and output: Claude
// Code's JSON result, when it printed one, else what aries printed
// before the harness started.
func Classify(code int, out []byte) Exit {
	type result struct {
		Type    string `json:"type"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	var res result
	found := false
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var r result
		if json.Unmarshal(line, &r) == nil && r.Type == "result" {
			res, found = r, true
		}
	}
	switch {
	case found && !res.IsError && code == 0:
		return Exit{Code: code, Outcome: OutcomeOK}
	case found && authish(res.Result):
		return Exit{Code: code, Outcome: OutcomeAuth}
	case found:
		return Exit{Code: code, Outcome: OutcomeFailed}
	case authish(string(out)):
		return Exit{Code: code, Outcome: OutcomeAuth}
	case code == 0:
		return Exit{Code: code, Outcome: OutcomeOK}
	case refusedByAries(out):
		return Exit{Code: code, Outcome: OutcomeRefused}
	}
	return Exit{Code: code, Outcome: OutcomeFailed}
}

func authish(s string) bool {
	s = strings.ToLower(s)
	if containsAny(s, keyWords) {
		return true
	}
	for line := range strings.SplitSeq(s, "\n") {
		if containsAny(line, authWords) && !containsAny(line, forgeWords) && !namesGH(line) {
			return true
		}
	}
	return false
}

// namesGH reports whether line names gh, the forge's CLI, as a word of
// its own: "gh auth login", "gh: HTTP 401", not "high:" or "through".
func namesGH(line string) bool {
	for i := 0; ; {
		j := strings.Index(line[i:], "gh")
		if j < 0 {
			return false
		}
		at := i + j
		if (at == 0 || !wordByte(line[at-1])) && (at+2 == len(line) || !wordByte(line[at+2])) {
			return true
		}
		i = at + 2
	}
}

func wordByte(c byte) bool {
	return c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func containsAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// refusedByAries reports whether aries refused before the harness ran:
// its output is aries's lines alone, and no lock was lost mid-run.
func refusedByAries(out []byte) bool {
	s := strings.TrimSpace(string(out))
	if s == "" || strings.Contains(s, "lost lock") {
		return false
	}
	for line := range strings.SplitSeq(s, "\n") {
		if !strings.HasPrefix(line, "aries: ") && !strings.HasPrefix(line, "fix: ") && !strings.HasPrefix(line, "req: ") {
			return false
		}
	}
	return true
}
