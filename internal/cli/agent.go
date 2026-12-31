package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ariesworx/aries/internal/activity"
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
	ConversationID      string `json:"conversation_id"`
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
// The session id comes from ARIES_SESSION, else Codex's
// CODEX_THREAD_ID, else the hook input's session id, else the
// environment, so the connection prime opens
// registers the harness's session in the agents registry (`aries who`).
func (r *runner) primeHook(ctx context.Context, agent agentsetup.Agent) {
	r.hook = true
	in := readHookInput(r.env.Stdin)
	r.takeHookSession(in.SessionID)
	if in.Cwd != "" && r.dir == "." {
		r.dir, r.dirFromHook = in.Cwd, true
	} else if r.primedByCheckout(agent, in) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	// The guard's line, when it could not apply the policy, is a second
	// line outside the note's 80 tokens (docs/design/setup.md §4, As
	// built): the session must hear of it whether or not aries connected.
	note := ""
	// Cursor's sessionStart, and Gemini CLI's and Codex's SessionStart,
	// take the same snapshot. A Cursor cloud agent does not run this hook,
	// Gemini CLI under -p may not, nor a Codex session whose hook is not
	// trusted; guard --hook=AGENT takes the snapshot then, once, when the
	// session has none.
	if agent.Name == "claude-code" || agent.Name == "cursor" || agent.Name == "gemini" || agent.Name == "codex" {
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
	var hookEnv map[string]string
	// Cursor's sessionStart output may carry env, which its shell tool
	// has been seen to receive. It is not a documented contract, it does
	// not reach subagents, and a cloud agent does not run this hook.
	// The run file is what a shell reads when the env does not arrive.
	if agent.Name == "cursor" && r.session != "" && r.env.Getenv("ARIES_SESSION") == "" {
		hookEnv = map[string]string{clientSessionEnv: r.session}
	}
	r.emit(agent.HookOutputEnv(text+note, hookEnv))
}

// clientSessionEnv is the variable a hook may publish for the shell.
const clientSessionEnv = "ARIES_SESSION"

// codexThreadEnv is the Codex thread's own id (docs/codex-cli-setup.md).
const codexThreadEnv = "CODEX_THREAD_ID"

// usableHookSession reports whether a hook may take id as its session:
// a session id that is neither cli nor ci.
func usableHookSession(id string) bool {
	return client.ValidSessionID(id) && id != client.CLISession && id != proto.CISession
}

// takeHookSession uses id as this command's session when it is a session
// id and ARIES_SESSION is unset, and stores it for the run so a later
// shell command of the same run reads it. cli and ci are not taken:
// only ARIES_SESSION names those. A Codex hook's id is the root
// session, which a thread's subagents share, so CODEX_THREAD_ID, the
// thread's own id that its shell commands and tool calls use, is taken
// first when the process has it.
func (r *runner) takeHookSession(id string) {
	if r.env.Getenv(clientSessionEnv) != "" {
		return
	}
	if thread := r.env.Getenv(codexThreadEnv); usableHookSession(thread) {
		id = thread
	}
	if !usableHookSession(id) {
		return
	}
	r.session = id
	home, err := r.env.UserHomeDir()
	if err != nil {
		return
	}
	_ = client.WriteRunSession(home, client.RunToken(), id)
}

// primedByCheckout reports whether a hook given -C, as `aries setup
// --global --dir` writes it, would prime a session a second time: the
// session's project directory is -C's, whose own settings run prime as
// the session starts (docs/design/setup.md §6). Claude Code reads a
// project's settings from the directory the session started in, which it
// gives a hook as CLAUDE_PROJECT_DIR, not from the repository's top: a
// session started in DIR/sub runs DIR/sub's settings, and so is primed
// here. Without the variable the hook input's cwd stands for it.
func (r *runner) primedByCheckout(agent agentsetup.Agent, in hookInput) bool {
	if r.dir == "." || agent.Hook == "" {
		return false
	}
	project := in.Cwd
	if agent.Name == "claude-code" {
		project = cmp.Or(r.env.Getenv(guard.EnvProjectDir), project)
	}
	dir, err := filepath.Abs(r.dir)
	if project == "" || err != nil || !sameDir(project, dir) {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(agent.Hook))) //nolint:gosec // the checkout's own settings, which the harness reads too
	return err == nil && agent.PrimesHere(b, dir)
}

// sameDir reports whether a and b, absolute, are one directory once their
// links are resolved.
func sameDir(a, b string) bool {
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	return err == nil && ra == rb
}

// guardSnapshot takes the Desktop session's snapshot of the guard's
// policy (docs/design/guard.md §8): the default branch's .aries/guard.yaml
// as origin has it, never the worktree's, which the agent can edit, kept
// under the data directory by the hook's session id, where `aries guard
// --hook` finds it. Outside a git repository, or with no session id, it
// takes none. It returns a line for the session's context when the guard
// cannot apply what it took, or "": the guard says the same on each call
// (§6). The file is read from origin's server, never a local ref, and
// where origin cannot be reached the checkout's verified copy or the
// built-in denies stand in, with a line saying so (originPolicy). The repository is
// the hook input's directory's, and -C's only when that directory is in
// none: the snapshot is the session's alone, and a session started in
// another repository runs that repository's own prime hook beside the
// user-scope `aries -C DIR prime --hook`, so both must take the same
// policy, the session's repository's, whichever writes first. A session
// takes its snapshot once: one already there is left as it is.
func (r *runner) guardSnapshot(ctx context.Context, in hookInput) string {
	if in.SessionID == "" {
		return ""
	}
	top := guard.Top(in.Cwd)
	if top == "" {
		abs, err := filepath.Abs(r.dir)
		if err != nil {
			return ""
		}
		top = guard.Top(abs)
	}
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
	// A session's snapshot, once taken, is its policy until it ends: a
	// second prime --hook in the session (a resume, or the agent running
	// it after moving refs/remotes/origin/main, which it can) leaves it as
	// it is, as guard --hook's fallback does (ensureSnapshot). Anything
	// at the path counts, a link that leads nowhere included; one that
	// cannot be read is kept too, and the guard fails closed on it. Its
	// time is set to now: SnapshotAge is counted from the session's last
	// start, so another session's prune does not take it mid-session.
	if _, err := os.Lstat(path); err == nil {
		now := r.env.Now()
		_ = os.Chtimes(path, now, now)
		kept, err := os.ReadFile(path) //nolint:gosec // the session's own snapshot, in aries's data directory
		if err != nil {
			return fail("the session's snapshot cannot be read")
		}
		if _, _, err := guard.ReadSnapshot(kept); err != nil {
			return fail(err.Error())
		}
		return ""
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail("the session's snapshot cannot be read")
	}
	b, present, note := r.originPolicy(ctx, data, top)
	snap := guard.PinOrigin(guard.Snapshot(guard.Desktop, b, present), top, r.env.Getenv)
	guard.PruneSnapshots(data, r.env.Now().Add(-guard.SnapshotAge))
	if err := guard.WriteSnapshot(path, snap); err != nil {
		return fail("the session's snapshot could not be written")
	}
	if _, _, err := guard.ReadSnapshot(snap); err != nil {
		return fail(err.Error())
	}
	return note
}

// originTimeout is the time a session's start gives asking origin for
// its policy, well inside hookTimeout (docs/design/guard.md §11, As
// built: the snapshot read from origin): the read through the
// checkout's configuration has originReadTimeout, and the read with
// none (gitx.Classify's probe), when the first fails, a time of its own,
// originProbeTimeout, room for a connection and TLS to a forge, taken
// from the hook's context and not from what the first left, which a
// git's WaitDelay could have spent. Each git killed at its bound has up
// to a further second (gitx's WaitDelay) to give up its output, so the
// start spends about 6 s at worst.
const (
	originTimeout      = originReadTimeout + originProbeTimeout
	originReadTimeout  = 2500 * time.Millisecond
	originProbeTimeout = 1500 * time.Millisecond
)

// originPolicy is the policy file a new session's snapshot holds, and the
// line for the session's context when it is not origin's as origin's
// server has it now. It trusts no local name of origin/main or
// origin/HEAD, which an agent can move or shadow with git commands a
// policy allows: it asks the server, at the url ReadOrigin trusts, for
// its default branch's commit and reads the file by that commit
// (gitx.ReadRemoteFile), and keeps what it read as the checkout's
// verified copy, tied to that url.
//
// Every other failure takes no copy: the session gets
// guard.RefusedPolicy, which denies writes and pushes, and a line saying
// why (gitx.Classify). ReadOrigin refused the configuration (a setting
// that could send origin elsewhere), naming it; or the read failed and
// origin answers a read with no configuration at all (Broken), so the
// configuration broke it, and git is quoted; or origin answered the
// ls-remote and the fetch ran out of time (Slow), which a configuration
// could cause on purpose, though the line does not blame it; or origin
// answered what cannot be used (Unusable). A command an agent may run
// causes any of them, so the verified copy, which an older policy may
// be, is not taken. Only where origin cannot be reached with no
// configuration either (Unreached) does the session take that copy, if
// read from the same url, and say when it was read, or, with none, only
// the built-in denies, and say so. Never the local ref, since an agent
// that can break origin could then choose the policy.
func (r *runner) originPolicy(ctx context.Context, data, top string) ([]byte, bool, string) {
	// What is denied comes first: the cap on the line cuts at its end,
	// and fitQuote cuts git's words to fit before quoting them.
	const fix = " writes and pushes denied until git's configuration is fixed and a new session starts; "
	refused := func(line string) ([]byte, bool, string) {
		return guard.RefusedPolicy(), true, "aries guard:" + guardLine(line) + "\n"
	}
	url, bad := guard.ReadOrigin(top, r.env.Getenv)
	if url == "" {
		return refused(fitQuote(fix+"not trusted: ", bad))
	}
	verified, haveVerified := guard.VerifiedPath(data, top)
	rctx, rcancel := context.WithTimeout(ctx, originReadTimeout)
	f, err := gitx.ReadRemoteFile(rctx, top, url, "", guard.File)
	rcancel()
	if err == nil {
		if haveVerified {
			_ = guard.WriteSnapshot(verified, guard.Verified(r.env.Now(), url, f.Commit, f.Data, f.Present))
		}
		return f.Data, f.Present, ""
	}
	pctx, pcancel := context.WithTimeout(ctx, originProbeTimeout)
	defer pcancel()
	switch gitx.Classify(pctx, url, err) {
	case gitx.Broken:
		return refused(fitQuote(fix+"it broke the read of origin: ", err.Error()))
	case gitx.Slow:
		return refused(" writes and pushes denied: origin answered too slowly to read the policy; start a new session")
	case gitx.Unusable:
		return refused(fitQuote(" writes and pushes denied: origin's answer could not be used; start a new session: ", err.Error()))
	}
	if haveVerified {
		if kept, rerr := os.ReadFile(verified); rerr == nil { //nolint:gosec // aries's own data directory, which no call may write
			if b, present, at, verr := guard.ReadVerified(kept, url); verr == nil {
				return b, present, "aries guard:" + guardLine(fitQuote(" origin not reached, so the policy verified from it at "+
					at.UTC().Format("2006-01-02 15:04 UTC")+" applies; start a new session once it can be: ", err.Error())) + "\n"
			}
		}
	}
	return nil, false, "aries guard:" + guardLine(fitQuote(" origin not reached and no policy verified from it here, so only the built-in denies apply; start a new session once it can be: ", err.Error())) + "\n"
}

// fitQuote is prefix and s, quoted and escaped (safetext.Outside), with
// s cut first so that the whole is at most maxGuardNote bytes, which
// guardLine would otherwise meet by dropping the quote whole.
func fitQuote(prefix, s string) string {
	room := maxGuardNote - len(prefix)
	for n := room; n > 0; n -= 8 {
		if q := safetext.From(s).Cut(n).Quote(); len(prefix)+len(q) <= maxGuardNote {
			return prefix + q
		}
	}
	return strings.TrimSuffix(prefix, ": ")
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
	if in.SessionID == "" {
		in.SessionID = in.ConversationID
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
	home, _ := r.env.UserHomeDir()
	var fallback string
	var once sync.Once
	var cur atomic.Pointer[mcpPick]
	// choose is the session of one tool call. It is read again on each
	// call: a cloud shell records the conversation id when it runs, and
	// this process, which does not see that variable, picks it up then.
	// A person's terminal has no marker and no recorded id, and stays a
	// fresh m- id for the process, as a desktop app's server does.
	choose := func(meta string) string {
		id := client.LoadIdentity(r.env.Getenv, home, client.LoadOptions{AllowRecorded: true, Meta: meta})
		session := id.Session
		if session == "" || session == client.CLISession {
			once.Do(func() { fallback = client.NewSessionID() })
			session = fallback
		}
		cur.Store(&mcpPick{session: session, harness: id.Harness})
		return session
	}
	opts := r.clientOptions()
	// One agent session, one warning on its stderr, whatever was shown
	// that day; prime's notices carry it every time.
	opts.Warn = client.OnceWarn(r.env.Stderr)
	opts.Session = choose("")
	if p := cur.Load(); p != nil && p.harness != "" {
		opts.Harness = p.harness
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
	// The session's heartbeat, which Claude Code's hooks touch, says
	// whether it is still at work (docs/design/idle-claims.md). Without a
	// data directory there is none, and claims renew as before.
	heartbeat := r.mcpHeartbeat(func() string {
		if p := cur.Load(); p != nil {
			return p.session
		}
		return ""
	})
	srv = mcpserver.New(mcpserver.Options{Version: r.env.Version, Dir: r.dir, Offline: off, Cache: cache, Heartbeat: heartbeat,
		Align: func(meta map[string]any) string { return choose(metaThread(meta)) },
		Dial: func(ctx context.Context) (mcpserver.Conn, error) {
			o := opts
			if p := cur.Load(); p != nil {
				o.Session = p.session
				if p.harness != "" {
					o.Harness = p.harness
				}
			}
			return client.DialRepo(ctx, r.dir, o)
		}})
	return srv.Serve(ctx, io.NopCloser(r.env.Stdin), nopWriteCloser{r.mcpOut()})
}

// mcpHeartbeat is `aries mcp`'s reading of its session's heartbeat
// (mcpserver.Options.Heartbeat): the heartbeat of the session session
// names now, in the data directory, read only while that directory and
// the heartbeats' are the user's alone. It prunes old heartbeats once.
// Without a data directory it is nil, and claims renew as before.
func (r *runner) mcpHeartbeat(session func() string) func() (time.Time, bool) {
	data, err := offline.DataDir(r.env.GOOS, r.env.Getenv, r.env.UserHomeDir)
	if err != nil {
		return nil
	}
	if offline.Private(data, activity.Dir(data)) == nil {
		activity.Prune(data, r.env.Now().Add(-activity.Age))
	}
	var ahead futureBeat
	return func() (time.Time, bool) {
		if offline.Private(data, activity.Dir(data)) != nil {
			return time.Time{}, false
		}
		t, ok := activity.Last(data, session())
		if !ok {
			return time.Time{}, false
		}
		return ahead.at(t, r.env.Now()), true
	}
}

// futureBeat reads a heartbeat dated after now (a clock stepped back, a
// file set ahead) as touched when this process first saw that date: a
// stall then costs at most one window from there, rather than lasting
// until the clock passes the date. A touch since gives a new date.
type futureBeat struct {
	mu          sync.Mutex
	mod, seenAt time.Time // guarded by mu
}

func (f *futureBeat) at(mod, now time.Time) time.Time {
	if !mod.After(now) {
		return mod
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !mod.Equal(f.mod) {
		f.mod, f.seenAt = mod, now
	}
	return f.seenAt
}

// mcpPick is the session and harness the next dial should use.
type mcpPick struct {
	session, harness string
}

// metaThread is Codex's thread id on a tool call's _meta, when the
// server sent one. Anything else is ignored: the field is the harness's
// and is not a session id until it parses as one.
func metaThread(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	s, _ := meta["threadId"].(string)
	return s
}

// nopWriteCloser gives aries mcp's output the Close the SDK calls when the
// session ends, without closing the caller's Stdout.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
