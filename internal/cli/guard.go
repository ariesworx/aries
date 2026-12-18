package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ariesworx/aries/internal/activity"
	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/proto"
)

const guardUsage = "guard --hook[=AGENT] | --check [--policy FILE] [--headless] [COMMAND...]"

// guardHooks are the harnesses `aries guard --hook=` runs as. Bare
// --hook is Claude Code's, as setup writes it.
var guardHooks = []string{"claude-code", "codex", "cursor", "gemini"}

// cmdGuard is aries guard (docs/design/guard.md): a harness's hook over
// the repository's policy, and the check of the policy and of commands
// against it.
func cmdGuard(ctx context.Context, r *runner, args []string) error {
	fs := r.newFlags("guard")
	hook := hookFlag{agents: guardHooks}
	var check, headless bool
	var policy string
	fs.Var(&hook, "hook", "run as AGENT's hook (bare: claude-code): the call's JSON on stdin, the decision as JSON; never fails")
	fs.BoolVar(&check, "check", false, "load the policy, and say whether each COMMAND is allowed; exits 1 when one is not")
	fs.StringVar(&policy, "policy", "", "with --check: the policy `FILE` (default: .aries/guard.yaml at the repository's top)")
	fs.BoolVar(&headless, "headless", false, "with --check: decide as for a headless run, which denies a command it cannot read")
	pos, err := parse(fs, args, guardUsage)
	if err != nil {
		return err
	}
	switch {
	case hook.agent != "" && check:
		return usagef(guardUsage, "guard needs --hook or --check")
	case hook.agent == "" && !check:
		return usagef(guardUsage, "guard needs --hook or --check")
	case hook.agent != "" && len(pos) > 0:
		return usagef(guardUsage, "guard --hook takes no arguments")
	case hook.agent != "":
		r.guardHook(ctx, hook.agent)
		return nil
	}
	return r.guardCheck(policy, headless, pos)
}

// guardHook decides the call on standard input. It always exits 0: what
// it cannot do, it says in its output (guard.Hook.Run). harness is
// claude-code, codex, cursor or gemini. Cursor's cloud agents do not
// run sessionStart, which is where a Desktop snapshot is taken, whether
// Gemini CLI runs SessionStart under -p is not documented, and a Codex
// session may not have run SessionStart either (a hook not yet trusted
// in /hooks), so a call of any of them with no snapshot yet takes one
// before it decides.
func (r *runner) guardHook(ctx context.Context, harness string) {
	data, err := offline.DataDir(r.env.GOOS, r.env.Getenv, r.env.UserHomeDir)
	if err != nil {
		data = ""
	}
	stdin := r.env.Stdin
	if f, ok := stdin.(*os.File); ok {
		if st, err := f.Stat(); err != nil || st.Mode()&os.ModeCharDevice != 0 {
			stdin = strings.NewReader("") // a person at a terminal: not left waiting
		}
	}
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	b, readErr := io.ReadAll(io.LimitReader(stdin, 1<<20+1))
	var src io.Reader = bytes.NewReader(b)
	if readErr != nil {
		src = errReader{readErr}
	}
	if (harness == "cursor" || harness == "gemini" || harness == "codex") && readErr == nil {
		r.ensureSnapshot(ctx, data, b)
	}
	project := func(dir string) bool {
		_, err := client.LoadConfig(dir)
		return !errors.Is(err, client.ErrNoConfig) // a file that does not load is still one
	}
	// -C, as setup --global --dir writes it, names the session's project.
	// src replays the payload already read for the snapshot.
	projectDir := ""
	// Codex names no project directory for a hook; it runs the hook in
	// the session's, so that is the one input it cannot read is judged by.
	if r.dir != "." || harness == "codex" {
		projectDir, _ = filepath.Abs(r.dir) // without a working directory, the harness's project directory
	}
	h := guard.Hook{Stdin: src, Getenv: r.env.Getenv, DataDir: data, Project: project, ProjectDir: projectDir}
	if harness != "claude-code" {
		h.Harness = harness
	}
	if out := h.Run(); out != nil {
		r.emit(json.RawMessage(out))
	}
	// After the decision, so a heartbeat that cannot be written never
	// holds it up: Claude Code's session is at work (internal/activity).
	// The guard alone creates the heartbeat: a session it sees has every
	// shell command and file edit mark it at work.
	if harness == "claude-code" && readErr == nil {
		var in struct {
			SessionID string `json:"session_id"`
			Cwd       string `json:"cwd"`
		}
		if json.Unmarshal(b, &in) == nil {
			// -C, as setup --global --dir writes it, names the session's
			// project, as it does for projectDir above.
			dir := cmp.Or(in.Cwd, r.dir)
			if r.dir != "." {
				dir = r.dir
			}
			r.touchHeartbeat(data, in.SessionID, dir, true)
		}
	}
}

// touchHeartbeat records that the harness's session is at work, for
// `aries mcp`'s idle window (docs/design/idle-claims.md), in a data
// directory that is the user's alone. create makes a heartbeat that is
// not there, and only in an aries project, whose sessions are the ones
// `aries mcp` renews for; outside one (a directory added to the session,
// /tmp) only a heartbeat already there is set, so work there still
// counts and nothing is made for a session aries never served. A
// failure is ignored: a hook's answer never waits on it.
func (r *runner) touchHeartbeat(data, session, dir string, create bool) {
	if data == "" || session == "" || dir == "" {
		return
	}
	if _, err := client.LoadConfig(dir); errors.Is(err, client.ErrNoConfig) {
		create = false
	}
	if offline.Private(data, activity.Dir(data)) != nil {
		return
	}
	if create {
		_ = activity.Touch(data, session, r.env.Now())
	} else {
		_ = activity.Mark(data, session, r.env.Now())
	}
}

// errReader is a read that failed, so the hook reports it instead of
// deciding an empty call.
type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// ensureSnapshot takes the Desktop snapshot when a Cursor, Gemini CLI or
// Codex session has none yet. prime --hook=AGENT takes it at the
// session's start; a Cursor cloud agent does not run that hook, Gemini
// CLI under -p may not, nor a Codex session whose SessionStart is not
// trusted, and the guard would otherwise deny every shell command in a
// repository that uses it. The payloads name the session and the
// directory; Cursor's may name them conversation_id and workspace_roots.
// A snapshot already there is left as prime wrote it. A headless run
// names its own with ARIES_GUARD_POLICY.
func (r *runner) ensureSnapshot(ctx context.Context, data string, raw []byte) {
	if data == "" || r.env.Getenv(guard.EnvPolicy) != "" {
		return
	}
	var in struct {
		SessionID      string   `json:"session_id"`
		ConversationID string   `json:"conversation_id"`
		Cwd            string   `json:"cwd"`
		Roots          []string `json:"workspace_roots"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return
	}
	if in.SessionID == "" {
		in.SessionID = in.ConversationID
	}
	if in.Cwd == "" && len(in.Roots) > 0 {
		in.Cwd = in.Roots[0]
	}
	if in.SessionID == "" || in.Cwd == "" {
		return
	}
	path, err := guard.SnapshotPath(data, in.SessionID)
	if err != nil {
		return
	}
	if _, err := os.Lstat(path); err == nil {
		return
	}
	_ = r.guardSnapshot(ctx, hookInput{SessionID: in.SessionID, Cwd: in.Cwd})
}

// checked is one command's verdict, as --check prints it.
type checked struct {
	Command string `json:"command"`
	Answer  string `json:"answer"`
	Rule    string `json:"rule,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func (r *runner) guardCheck(policy string, headless bool, cmds []string) error {
	cwd, err := filepath.Abs(r.dir)
	if err != nil {
		return err
	}
	top := guard.Top(cwd)
	if policy == "" {
		if top == "" {
			return proto.Errf(proto.CodeInvalid, "run it in a repository, or name the file with --policy", cwd+" is not in a git repository")
		}
		policy = filepath.Join(top, guard.File)
	}
	b, err := os.ReadFile(policy) //nolint:gosec // the policy file the person named
	if errors.Is(err, os.ErrNotExist) {
		return proto.Errf(proto.CodeInvalid, "add "+guard.File+": docs/design/guard.md §4 has a starting one",
			policy+": no policy file")
	}
	if err != nil {
		return err
	}
	p, err := guard.Load(b)
	if err != nil {
		return proto.Errf(proto.CodeInvalid, "correct the file and run aries guard --check again", policy+": "+err.Error())
	}
	if len(cmds) == 0 {
		if r.json {
			r.emit(map[string]any{"policy": policy, "allow": len(p.Allow), "deny": len(p.Deny), "tools": len(p.Tools)})
			return nil
		}
		_, _ = fmt.Fprintf(r.env.Stdout, "ok: %s: %d allow rules, %d deny rules, %d tools\n", policy, len(p.Allow), len(p.Deny), len(p.Tools))
		return nil
	}
	mode := guard.Desktop
	if headless {
		mode = guard.Headless
	}
	var out []checked
	refused := 0
	repo, others, gitlab := guard.Origin(top), guard.OtherRemotes(top), guard.GitLabOrigin(top)
	// As the hook does: held to Claude Code's project directory's origin
	// when the variable names one. The session's pinned origin is the
	// hook's alone: --check has no session.
	push, pushDefault := guard.SessionPushOrigin(top, guard.Top(r.env.Getenv(guard.EnvProjectDir)), r.env.Getenv)
	for _, c := range cmds {
		v := p.Decide(guard.Call{Tool: "Bash", Command: c, Cwd: cwd, Top: top, Repo: repo, RepoOthers: others, GitLab: gitlab,
			Push: push, PushDefault: pushDefault, Getenv: r.env.Getenv}, mode)
		answer := string(v.Answer)
		if v.Answer == guard.None {
			answer = "none"
		}
		if v.Answer != guard.Allow {
			refused++
		}
		out = append(out, checked{Command: c, Answer: answer, Rule: v.Rule, Reason: v.Reason})
	}
	var refusal error
	if refused > 0 {
		refusal = proto.Errf(proto.CodeInvalid, "write the command in an allowed form, or change "+guard.File+" by pull request",
			fmt.Sprintf("%d of %d commands are not allowed", refused, len(cmds)))
	}
	if r.json {
		if refusal != nil {
			pe, _ := errors.AsType[*proto.Error](refusal)
			return &refusedWith{err: pe, key: "commands", value: out}
		}
		r.emit(map[string]any{"policy": policy, "commands": out})
		return nil
	}
	for _, c := range out {
		label := c.Answer
		switch {
		case c.Answer == "none":
			label = "no decision"
		case c.Rule != "":
			label += " (" + c.Rule + ")"
		}
		_, _ = fmt.Fprintf(r.env.Stdout, "%s: %s\n", label, esc(c.Command))
		for line := range strings.SplitSeq(c.Reason, "\n") {
			if line != "" {
				_, _ = fmt.Fprintf(r.env.Stdout, "  %s\n", line)
			}
		}
	}
	return refusal
}
