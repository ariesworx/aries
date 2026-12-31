// Package doctor is `aries doctor` (docs/design/setup.md §3): one ordered
// check of what aries needs to work from here, stopping at the first that
// fails, and then of the agent's environment, each found with the fix that
// mends it, who carries the fix out and what comes after.
//
// It opens no write and prints no key, token, DSN or environment
// variable's value: a key appears by its fingerprint and its file's path,
// a sign-in by its id, a variable by its name.
package doctor

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/safetext"
)

// Version is the version of the JSON document, its "doctor" field.
const Version = 1

// Status is a step's outcome.
type Status string

// The statuses. Warn is for something to act on; a finding that needs
// nothing is a Note.
const (
	OK   Status = "ok"
	Fail Status = "fail"
	Warn Status = "warn"
	Skip Status = "skip"
	Note Status = "note"
)

// Who carries a fix out. An agent's fix is only a read-only command or a
// flag on its next aries call.
type Who string

// The actors.
const (
	WhoAgent  Who = "agent"
	WhoPerson Who = "person"
	WhoAdmin  Who = "admin"
)

// Then is what comes after a fix: a retry in this session, a new
// session, or nothing more for what the step serves until a person acts.
type Then string

// The next steps.
const (
	Retry   Then = "retry"
	Restart Then = "restart"
	Stop    Then = "stop"
)

// Fix is one way to mend what a step found.
type Fix struct {
	Fix  string `json:"fix"`
	Who  Who    `json:"who"`
	Then Then   `json:"then"`
}

// Result is one step's outcome: what it found and, for a failure or a
// warning, its fixes, the agent's first.
type Result struct {
	Step   string `json:"step"`
	Status Status `json:"status"`
	Found  string `json:"found"`
	Fixes  []Fix  `json:"fixes,omitempty"`
}

// Kind says whether a step is one aries needs, each needing the one
// before, or one of the agent's environment, each on its own.
type Kind int

// The kinds of step.
const (
	Chain Kind = iota
	Agent
)

// Step is one step of the check.
type Step struct {
	Name string
	Kind Kind
}

// steps are the steps in order. Their names are kept
// (testdata/names.golden): scripts and the docs key on them.
var steps = []Step{
	{"version", Chain}, {"harness", Chain}, {"config", Chain}, {"config-file", Chain}, {"transport", Chain},
	{"reach", Chain}, {"sign-in-methods", Chain}, {"credential", Chain}, {"access", Chain}, {"clock", Chain},
	{"mcp", Agent}, {"approval", Agent}, {"hook", Agent}, {"loaded", Agent}, {"guard", Agent},
	{"permissions", Agent}, {"git", Agent}, {"gh", Agent},
}

// Steps lists the steps in the order they run.
func Steps() []Step { return slices.Clone(steps) }

// Known reports whether name is a step's.
func Known(name string) bool {
	return slices.ContainsFunc(steps, func(s Step) bool { return s.Name == name })
}

// Access is what the server answered at the handshake.
type Access struct {
	Principal, Session string
	// Now is the server's time, where the connection read it (who's now,
	// over SSH); zero otherwise.
	Now time.Time
	// KeyExchange is the key exchange the connection negotiated, as
	// client.Conn.KeyExchange names it; empty when not known.
	KeyExchange string
}

// Input is what doctor reads: the process's directory and environment,
// and the ways it reaches the server and runs programs. A func left nil
// takes the default its comment names.
type Input struct {
	// Dir is where the search for .aries.yaml starts: -C's, else ".".
	// DirGiven says -C named it.
	Dir      string
	DirGiven bool
	// Cwd is the absolute directory the process, and the harness's
	// session, started in. Default: the working directory.
	Cwd string
	// Version is this binary's version; GOOS its system, default
	// runtime.GOOS.
	Version, GOOS string
	// Getenv reads a variable. Default os.Getenv. LookupEnv says whether
	// a variable is set, which Getenv cannot: an empty ARIES_PRIVATE_KEY
	// is not the same as one unset. Default os.LookupEnv when Getenv is
	// also left nil; a caller that sets Getenv sets LookupEnv too when
	// the two must agree.
	Getenv    func(string) string
	LookupEnv func(string) (string, bool)
	// Home finds the home directory. Default os.UserHomeDir.
	Home func() (string, error)
	// Executable is this aries's path. Default os.Executable.
	Executable func() (string, error)
	// LookPath finds a program on PATH. Default exec.LookPath.
	LookPath func(string) (string, error)
	// Run runs a program and says only whether it exited 0; its output
	// is never read. Nil runs none, and the steps that need one say so.
	Run func(ctx context.Context, name string, args ...string) error
	// Now is this machine's time. Default time.Now.
	Now func() time.Time
	// LookupHost resolves a host name. Default net.DefaultResolver's.
	LookupHost func(ctx context.Context, host string) ([]string, error)
	// DialTCP opens a TCP connection. Default a net.Dialer's.
	DialTCP func(ctx context.Context, addr string) (net.Conn, error)
	// ServerInfo reads /.well-known/aries. Default client.FetchServerInfo.
	ServerInfo func(ctx context.Context, cfg *client.Config) (*client.ServerInfo, error)
	// Connect makes the handshake with the server cfg names and closes
	// the connection, sending no write. It must be set unless Setup.
	Connect func(ctx context.Context, cfg *client.Config) (Access, error)
	// Setup is --setup: the run of a setup script, which cannot see the
	// environment's variables, so credential and access are not checked.
	Setup bool
	// Step is --step: the one step reported, after the steps it needs,
	// and after the one of those that failed, if one did; "" reports all.
	// It must be Known.
	Step string
	// Harness is the agent's harness by setup's name where the caller
	// knows it, as a hook run with --hook=AGENT does; "" has doctor read
	// it from the environment.
	Harness string
	// Ancestry names the CLI agent harness among this process's
	// ancestors, "" for none (client.HarnessAncestor). Nil walks none.
	// It is called only when no variable names or signals a harness.
	Ancestry func() string
}

func (in Input) withDefaults() Input {
	if in.Getenv == nil {
		in.Getenv = os.Getenv
		if in.LookupEnv == nil {
			in.LookupEnv = os.LookupEnv
		}
	}
	if in.Home == nil {
		in.Home = os.UserHomeDir
	}
	if in.Executable == nil {
		in.Executable = os.Executable
	}
	if in.LookPath == nil {
		in.LookPath = exec.LookPath
	}
	if in.Now == nil {
		in.Now = time.Now
	}
	if in.LookupHost == nil {
		in.LookupHost = net.DefaultResolver.LookupHost
	}
	if in.DialTCP == nil {
		in.DialTCP = func(ctx context.Context, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr)
		}
	}
	if in.ServerInfo == nil {
		in.ServerInfo = client.FetchServerInfo
	}
	if in.GOOS == "" {
		in.GOOS = runtime.GOOS
	}
	if in.Dir == "" {
		in.Dir = "."
	}
	if in.Cwd == "" {
		in.Cwd, _ = filepath.Abs(".") // no working directory: the steps that read it find nothing
	}
	return in
}

// Report is the whole check, as --json prints it.
type Report struct {
	Doctor int      `json:"doctor"`
	Usable bool     `json:"usable"`
	Steps  []Result `json:"steps"`

	// agent says an agent's harness runs doctor, so a person's or an
	// admin's fix is printed for the user.
	agent bool
	// setup and only are Input's.
	setup bool
	only  string
	// noHarness says no harness was found and mcp or hook, which setup
	// mends, became a note, so the result line says how to set one up.
	noHarness bool
}

// Run runs the steps, those aries needs in order until one fails, then
// the agent's environment's, and reports them.
func Run(ctx context.Context, in Input) *Report {
	in = in.withDefaults()
	st := &state{in: in}
	st.detectHarness()
	rep := &Report{Doctor: Version, setup: in.Setup, only: in.Step}
	failed := ""
	ran := false
	for _, s := range steps {
		// --step runs the steps aries needs up to its own, or an agent's
		// step alone, which needs none of them.
		if in.Step != "" && (kindOf(in.Step) == Agent || s.Kind == Agent) && s.Name != in.Step {
			continue
		}
		var r Result
		switch {
		case s.Kind == Agent:
			r = stepFunc(s.Name)(ctx, st)
			if st.noAgent && in.Step == "" && readsHarness(s.Name) && (r.Status == Fail || r.Status == Warn) {
				// No harness runs here, so what its files lack keeps no
				// agent from aries: a person without one is told how to
				// set one up, on the result line, not that aries failed.
				// --step NAME is a recheck of NAME, which prints no result
				// line, so it reports the step as an agent's session would.
				r.Status = Note
				r.Found = noHarness + r.Found
				r.Fixes = nil
				rep.noHarness = rep.noHarness || s.Name == "mcp" || s.Name == "hook"
			}
		case failed != "":
			r = Result{Status: Skip, Found: "(needs " + failed + ")"}
		case in.Setup && (s.Name == "credential" || s.Name == "access"):
			r = Result{Status: Skip, Found: "(not checked with --setup: a setup script cannot see the environment's variables)"}
		case in.Setup && s.Name == "clock":
			r = Result{Status: Skip, Found: "(needs access)"}
		default:
			r = stepFunc(s.Name)(ctx, st)
			ran = true
			if r.Status == Fail {
				failed = s.Name
			}
		}
		r.Step = s.Name
		r.Found = capFound(safetext.Line(r.Found))
		for i := range r.Fixes {
			r.Fixes[i].Fix = safetext.Line(r.Fixes[i].Fix)
		}
		rep.Steps = append(rep.Steps, r)
		if s.Name == in.Step {
			break
		}
	}
	rep.agent = st.harness != ""
	// Usable only once the chain has run to its end: --step on an earlier
	// step has not checked what follows it.
	rep.Usable = ran && failed == "" && !in.Setup && (in.Step == "" || in.Step == "clock")
	if in.Step != "" {
		// The step that failed before --step's stays, with its fixes, so
		// that a recheck fails rather than printing a skip and exiting 0.
		rep.Steps = slices.DeleteFunc(rep.Steps, func(r Result) bool { return r.Step != in.Step && r.Step != failed })
	}
	return rep
}

// Exit is the exit code: 1 when a step failed, else 0.
func (r *Report) Exit() int {
	if slices.ContainsFunc(r.Steps, func(s Result) bool { return s.Status == Fail }) {
		return 1
	}
	return 0
}

// label is a status as text prints it: a failure in capitals.
func label(s Status) string {
	if s == Fail {
		return "FAIL"
	}
	return string(s)
}

// WriteText prints the report: a line a step, its fixes under it, and the
// result last, but for --step, which prints its step alone, after the
// step before it that failed, if one did.
func (r *Report) WriteText(w io.Writer) {
	for _, s := range r.Steps {
		_, _ = fmt.Fprintf(w, "%-5s %-16s %s\n", label(s.Status), s.Step, s.Found)
		for _, f := range s.Fixes {
			fix := f.Fix
			if r.agent && f.Who != WhoAgent {
				fix = "stop and tell the user: " + fix
			}
			_, _ = fmt.Fprintf(w, "      fix (%s): %s\n", f.Who, fix)
		}
	}
	if r.only == "" {
		_, _ = fmt.Fprintf(w, "%-22s %s\n", "result", r.result())
	}
}

// result is the last line's text: whether aries works from here, and
// what the harness is not set up with.
func (r *Report) result() string {
	var text string
	firstFail := ""
	for _, s := range r.Steps {
		if s.Status == Fail && kindOf(s.Step) == Chain && firstFail == "" {
			firstFail = s.Step
		}
	}
	switch {
	case r.Usable:
		text = "aries works from here"
	case r.setup && firstFail == "":
		text = "aries reaches its server from here; credential and access are checked in the session"
	default:
		text = "aries does not work from here: " + firstFail
	}
	var notSet []string
	for _, s := range r.Steps {
		if s.Status == Fail && kindOf(s.Step) == Agent {
			notSet = append(notSet, s.Step)
		}
	}
	if len(notSet) > 0 {
		text += "; not set up for this harness: " + strings.Join(notSet, ", ")
	}
	if r.noHarness {
		text += "; no agent harness found: to set one up, run aries setup AGENT --write in the checkout, as aries setup claude-code --write"
	}
	return text
}

// noHarness leads what a step that reads the harness's files found when
// no harness was found. Short, so that capFound keeps the path after it.
const noHarness = "no harness found, not needed: "

// readsHarness reports whether the agent's step named name checks the
// harness's own files or settings, which matter only to a harness: git
// and gh check the machine, and loaded is always a note.
func readsHarness(name string) bool {
	switch name {
	case "mcp", "approval", "hook", "guard", "permissions":
		return true
	}
	return false
}

func kindOf(name string) Kind {
	for _, s := range steps {
		if s.Name == name {
			return s.Kind
		}
	}
	return Agent
}

// maxFound caps what a step prints of what it found.
const maxFound = 200

// maxQuoted is the longest quoted string capFound keeps whole across the
// cap: a path, which is at most this long on any system aries runs on.
const maxQuoted = 4*maxFound + 2

// capFound cuts s, which safetext.Line has escaped, to about maxFound
// bytes, at a space outside any quoted string, so that no path is cut
// through and no quote is left open. A quoted path that leads, across the
// cap, is kept whole, with the words after it to a quarter of the cap.
// With no space to cut at, it cuts before a quoted string across the cap,
// or after one that begins s, which safetext.Outside caps, and before an
// escape that would not fit whole.
func capFound(s string) string {
	if len(s) <= maxFound {
		return s
	}
	qs := quotes(s)
	cut := lastBare(s[:maxFound], " ", qs)
	for _, q := range qs {
		if cut > 0 || q[1] <= maxFound {
			continue
		}
		if q[0] < maxFound && q[1]-q[0] <= maxQuoted {
			limit := q[1] + maxFound/4
			if len(s) <= limit {
				return s
			}
			cut = max(lastBare(s[:limit], " ", qs), q[1])
		}
		break
	}
	if cut <= 0 {
		cut = maxFound
		if i := strings.LastIndexByte(s[:cut], '\\'); i >= 0 && i+escapeLen(s[i:]) > cut {
			cut = i
		}
		for _, q := range qs {
			if q[0] < cut && cut < q[1] {
				cut = q[0]
				if cut == 0 {
					cut = q[1]
				}
				break
			}
		}
	}
	return strings.ToValidUTF8(strings.TrimRight(s[:cut], ",;:"), "") + "…"
}

// escapeLen is the length of the escape safetext.Line wrote at the start
// of s: \n, \xhh or \uhhhh.
func escapeLen(s string) int {
	switch {
	case strings.HasPrefix(s, `\x`):
		return 4
	case strings.HasPrefix(s, `\u`):
		return 6
	}
	return 2
}

// state is one run's: the input, and what earlier steps found that
// later ones read.
type state struct {
	in Input

	// harness is the agent's harness, by setup's name, "" for none;
	// cloud says a Claude Code cloud session.
	harness string
	cloud   bool
	// noAgent says nothing signals an agent: no harness was found, no
	// variable of client.HarnessSignal's is set and no ancestor is a
	// harness. Only then are the harness's files' steps notes.
	noAgent bool

	// cfg is the config config found, cfgErr why it was refused, and
	// cfgPath its file.
	cfg     *client.Config
	cfgErr  error
	cfgPath string
	// configNote, when config found none, is its failure as the hook's
	// note says it (NotConnected, Wanted).
	configNote *Result
	via        string
	info       *client.ServerInfo
	// access is what access's handshake answered.
	access Access
}

// fixes is a shorthand for a list of fixes.
func fixes(fs ...Fix) []Fix { return fs }

func person(then Then, format string, a ...any) Fix {
	return Fix{Fix: fmt.Sprintf(format, a...), Who: WhoPerson, Then: then}
}

func agent(format string, a ...any) Fix {
	return Fix{Fix: fmt.Sprintf(format, a...), Who: WhoAgent, Then: Retry}
}
