package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/agentsetup"
	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/doctor"
	"github.com/ariesworx/aries/internal/gitx"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/mcpserver"
	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext"
)

func cmdPrime(ctx context.Context, r *runner, args []string) error {
	const usage = "prime [--hook[=AGENT]]"
	fs := r.newFlags("prime")
	hook := hookFlag{agents: agentsetup.Hooks()}
	fs.Var(&hook, "hook", "run as AGENT's SessionStart hook (bare: claude-code): JSON for the harness, and never fail")
	pos, err := parse(fs, args, usage)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef(usage, "prime takes no arguments")
	}
	if hook.agent != "" {
		r.primeHook(ctx, agentsetup.Agents[hook.agent])
		return nil
	}
	p, err := r.prime(ctx)
	if err != nil {
		return err
	}
	if r.json {
		r.emit(p)
		return nil
	}
	_, _ = io.WriteString(r.env.Stdout, p.Text())
	return nil
}

// hookTimeout bounds `prime --hook`, well inside the harness's own hook
// timeout, so a slow server costs the session a note, not its start.
const hookTimeout = 10 * time.Second

// hookFlag is --hook's value: the agent whose hook the command runs as,
// one of agents. Bare --hook is Claude Code's, since setup writes Claude
// Code's hooks that way.
type hookFlag struct {
	agent  string
	agents []string
}

func (h *hookFlag) String() string { return h.agent }

// IsBoolFlag lets --hook stand alone.
func (h *hookFlag) IsBoolFlag() bool { return true }

func (h *hookFlag) Set(s string) error {
	switch {
	case s == "true":
		h.agent = "claude-code"
	case s == "false":
		h.agent = ""
	case slices.Contains(h.agents, s):
		h.agent = s
	default:
		return fmt.Errorf("no hook for %q; agents with one: %s", s, strings.Join(h.agents, ", "))
	}
	return nil
}

// hookInput is the part of a hook's stdin that prime and usage use.
// Harnesses send session_id; VS Code may send sessionId instead. Claude
// Code sends transcript_path and hook_event_name to every hook, and
// agent_transcript_path, the subagent's own, on SubagentStop.
type hookInput struct {
	SessionID           string `json:"session_id"`
	SessionIDCamel      string `json:"sessionId"`
	Cwd                 string `json:"cwd"`
	TranscriptPath      string `json:"transcript_path"`
	AgentTranscriptPath string `json:"agent_transcript_path"`
	HookEventName       string `json:"hook_event_name"`
}

// primeHook prints prime as the agent's SessionStart hook output, whose
// context the harness adds to the session. It never fails: the agent's
// start must not depend on Aries. Outside an Aries repository it prints
// nothing, unless aries was wanted here, when it prints doctor's config
// line; when it cannot connect, and has no copy to show, the context is
// doctor's line for the step that failed, from the dial's own error and
// the local steps, with nothing dialed again (docs/design/setup.md §4);
// and when prime fails on a connection made, a one-line note quoting
// the server.
//
// The session id comes from ARIES_SESSION, else the hook input's
// session id, else the environment, so the connection prime opens
// registers the harness's session in the agents registry (`aries who`).
func (r *runner) primeHook(ctx context.Context, agent agentsetup.Agent) {
	r.hook = true
	in := readHookInput(r.env.Stdin)
	if in.SessionID != "" && r.env.Getenv("ARIES_SESSION") == "" {
		r.session = in.SessionID
	}
	if in.Cwd != "" && r.dir == "." {
		r.dir, r.dirFromHook = in.Cwd, true
	}
	ctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	// The guard's line, when it could not apply the policy, is a second
	// line outside the note's 80 tokens (docs/design/setup.md §4, As
	// built): the session must hear of it whether or not aries connected.
	note := ""
	if agent.Name == "claude-code" {
		note = r.guardSnapshot(ctx, in)
	}
	text, err := r.primeText(ctx)
	// The session's directory is the one the hook speaks for: the hook
	// input's, or -C's.
	cwd := ""
	if r.dir != "." {
		cwd, _ = filepath.Abs(r.dir) // no working directory: doctor finds its own
	}
	switch {
	case errors.Is(err, client.ErrNoConfig):
		text = doctor.Wanted(ctx, r.doctorInput(agent.Name, cwd))
		if text == "" {
			return // not an aries repository, nor one wanted here: nothing to say
		}
		text += "\n"
	case err != nil && r.conn == nil:
		text = doctor.NotConnected(ctx, r.doctorInput(agent.Name, cwd), err) + "\n"
	case err != nil:
		text = hookFailure(err)
	}
	r.emit(agent.HookOutput(text + note))
}

// guardSnapshot takes the Desktop session's snapshot of the guard's
// policy (docs/design/guard.md §8): the default branch's .aries/guard.yaml
// as origin has it, never the worktree's, which the agent can edit, kept
// under the data directory by the hook's session id, where `aries guard
// --hook` finds it. Outside a git repository, or with no session id, it
// takes none. It returns a line for the session's context when the guard
// cannot apply what it took, or "": the guard says the same on each call
// (§6). A repository whose origin has no default branch gets the
// built-in denies, as one with no policy file does.
func (r *runner) guardSnapshot(ctx context.Context, in hookInput) string {
	dir := in.Cwd
	if dir == "" {
		dir = r.dir
	}
	abs, err := filepath.Abs(dir)
	if err != nil || in.SessionID == "" {
		return ""
	}
	top := guard.Top(abs)
	if top == "" {
		return ""
	}
	// Why the policy did not load may quote the file, which its author
	// wrote: escaped onto one line and capped, it cannot add a line to the
	// session's context.
	fail := func(why string) string { return "aries guard:" + guardLine(" policy not applied: "+why) + "\n" }
	data, err := offline.DataDir(r.env.GOOS, r.env.Getenv, r.env.UserHomeDir)
	if err != nil {
		return fail("aries has no data directory to keep the session's snapshot in")
	}
	path, err := guard.SnapshotPath(data, in.SessionID)
	if err != nil {
		return fail(err.Error())
	}
	base, _ := gitx.DefaultBranch(ctx, top)
	if base == "" {
		base = "main"
	}
	b, present, err := gitx.ShowFile(ctx, top, "origin/"+base, guard.File)
	note := ""
	if err != nil {
		b, present = nil, false
		note = "aries guard:" + guardLine(" "+safetext.From("origin/"+base).Quote()+" not found, so only the built-in denies apply; fetch origin and start a new session") + "\n"
	}
	snap := guard.Snapshot(guard.Desktop, b, present)
	guard.PruneSnapshots(data, r.env.Now().Add(-guard.SnapshotAge))
	if err := guard.WriteSnapshot(path, snap); err != nil {
		return fail("the session's snapshot could not be written")
	}
	if _, _, err := guard.ReadSnapshot(snap); err != nil {
		return fail(err.Error())
	}
	return note
}

// maxGuardNote is the most bytes of the guard's line on a policy it
// could not apply, after its "aries guard:".
const maxGuardNote = 240

// guardLine is s, escaped onto one line, cut at a space to at most
// maxGuardNote bytes and marked … where cut. A quoted string the cut
// falls within goes whole, so that the line leaves no quote open.
func guardLine(s string) string {
	s = safetext.Line(s)
	if len(s) <= maxGuardNote {
		return s
	}
	cut := strings.LastIndexByte(s[:maxGuardNote-len("…")], ' ')
	if cut <= 0 {
		cut = maxGuardNote - len("…")
	}
	for i := 0; i < cut; i++ {
		if s[i] != '"' {
			continue
		}
		q, err := strconv.QuotedPrefix(s[i:])
		if err != nil || i+len(q) > cut {
			cut = i
			break
		}
		i += len(q) - 1
	}
	return strings.ToValidUTF8(strings.TrimRight(s[:cut], " :"), "") + "…"
}

// hookFailure is the hook's one-line note on a prime that failed on a
// connection made, whose error is the server's answer: its message and
// fix quoted, within the note's 80 tokens (doctor.PrimeFailed; C-2,
// C-4).
func hookFailure(err error) string {
	return doctor.PrimeFailed(err) + "\n"
}

// primeText connects, builds prime and renders it as text; with the
// server away, this machine's copy, which says it is one (runner.prime).
func (r *runner) primeText(ctx context.Context) (string, error) {
	p, err := r.prime(ctx)
	if err != nil {
		return "", err
	}
	return p.Text(), nil
}

// readHookInput reads the hook's JSON from stdin. A terminal is not read,
// so a person trying the hook by hand is not left waiting; input that is
// not hook JSON is ignored.
func readHookInput(stdin io.Reader) hookInput {
	var in hookInput
	if f, ok := stdin.(*os.File); ok {
		if st, err := f.Stat(); err != nil || st.Mode()&os.ModeCharDevice != 0 {
			return in
		}
	}
	b, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
	if err == nil {
		_ = json.Unmarshal(b, &in) // not hook JSON: no session id or cwd from it
	}
	if in.SessionID == "" {
		in.SessionID = in.SessionIDCamel
	}
	return in
}

// cmdMCP serves MCP on stdin and stdout until the agent disconnects. It
// connects to ariesd on the first tool call, not at start, so a broken
// config shows up as a tool error the agent can relay rather than as a
// server that failed to start.
func cmdMCP(ctx context.Context, r *runner, args []string) error {
	const usage = "mcp"
	fs := r.newFlags("mcp")
	pos, err := parse(fs, args, usage)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef(usage, "mcp takes no arguments")
	}
	opts := r.clientOptions()
	if client.SessionFromEnv(r.env.Getenv) == "" {
		// No harness session id: pick one for this process, so a reconnect
		// keeps the session's history under one id.
		opts.Session = client.NewSessionID()
	}
	// The server pushes inbox items on the connection's reader goroutine;
	// srv counts them for the next tool result. srv is assigned before
	// Serve can dial, so a push never finds it nil.
	var srv *mcpserver.Server
	opts.OnPush = func(p proto.Push) { srv.Push(p) }
	off := r.away()
	off.Session = opts.Session
	if r.noQueue || offline.NoQueue(r.env.Getenv) {
		off = nil // writes that do not reach the server fail, as before there was an outbox
	}
	cache := r.away()
	cache.Session = opts.Session
	srv = mcpserver.New(mcpserver.Options{Version: r.env.Version, Dir: r.dir, Offline: off, Cache: cache,
		Dial: func(ctx context.Context) (mcpserver.Conn, error) {
			return mcpserver.DialRepo(ctx, r.dir, opts)
		}})
	return srv.Serve(ctx, io.NopCloser(r.env.Stdin), nopWriteCloser{r.mcpOut()})
}

// nopWriteCloser gives aries mcp's output the Close the SDK calls when the
// session ends, without closing the caller's Stdout.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
