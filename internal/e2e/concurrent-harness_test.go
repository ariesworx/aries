package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ariesworx/aries/internal/cli"
	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/mcpserver"
	"github.com/ariesworx/aries/internal/proto"
)

// TestConcurrentClaudeAndGrokSessions is one principal with a key of its
// own for each run: two Claude Code sessions and two Cursor/Grok
// sessions, each on its own machine (its own home), working one project
// at the same time. No harness binary is started. A session is the
// harness's own id, from the environment a shell command has and from
// the SessionStart payload, and for Grok's MCP server from the
// cloud-session file a shell command records, which is the id that
// process does not receive. Each run's MCP server and its CLI commands
// are one session, claims stay with the session that took them, and
// who names the harness.
func TestConcurrentClaudeAndGrokSessions(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	const principal = "worker"
	observer := w.newUser("pat", "")

	seats := []*harnessSeat{
		{name: "claude-a", session: "cc-claude-a-0001", harness: "claude-code",
			shell: map[string]string{"CLAUDE_CODE_SESSION_ID": "cc-claude-a-0001"},
			stray: "bc-not-this-claude"},
		{name: "claude-b", session: "cc-claude-b-0002", harness: "claude-code",
			shell: map[string]string{"CLAUDE_CODE_SESSION_ID": "cc-claude-b-0002"}},
		{name: "grok-a", session: "bc-grok-a-0001", harness: "cursor", hook: "cursor",
			shell:   map[string]string{"CURSOR_CONVERSATION_ID": "bc-grok-a-0001", "CURSOR_AGENT": "1"},
			mcpOmit: []string{"CURSOR_CONVERSATION_ID", "CURSOR_AGENT"}},
		{name: "grok-b", session: "bc-grok-b-0002", harness: "cursor", hook: "cursor",
			shell:   map[string]string{"CURSOR_CONVERSATION_ID": "bc-grok-b-0002", "CURSOR_AGENT": "1"},
			mcpOmit: []string{"CURSOR_CONVERSATION_ID", "CURSOR_AGENT"}},
	}
	for _, s := range seats {
		s.u = w.newUser(principal, "")
		s.prepare(t)
		s.runHook(t)
		s.issue = strings.TrimSpace(s.u.ok("create", "Work for "+s.name))
		if got := eventSessions(t, s.u, s.issue, "issue.create"); !slices.Equal(got, []string{s.session}) {
			t.Fatalf("%s create recorded sessions %q, want %s", s.name, got, s.session)
		}
		if s.harness == "cursor" && client.ReadCloudSession(s.u.home) != s.session {
			t.Fatalf("%s cloud-session = %q, want %s", s.name, client.ReadCloudSession(s.u.home), s.session)
		}
		s.useMCP()
		s.openMCP(t)
		p := decode[mcpserver.Prime](t, s.tool(t, "prime", nil))
		if p.You != principal || p.Session != s.session {
			t.Fatalf("%s prime = you %q session %q, want %s %s", s.name, p.You, p.Session, principal, s.session)
		}
		if !strings.Contains(p.Key, s.u.fingerprint()) {
			t.Fatalf("%s prime key %q, want its own fingerprint %s", s.name, p.Key, s.u.fingerprint())
		}
		s.key = p.Key
		if s.stray != "" {
			if got := client.ReadCloudSession(s.u.home); got != s.stray {
				t.Fatalf("%s cloud-session = %q, want the planted %s left unread", s.name, got, s.stray)
			}
			if p.Session == s.stray {
				t.Fatalf("%s took the planted cloud-session %s", s.name, s.stray)
			}
		}
		st := decode[mcpserver.Started](t, s.tool(t, "start", map[string]any{"id": s.issue}))
		if st.ID != s.issue {
			t.Fatalf("%s start = %+v", s.name, st)
		}
		s.useShell()
		s.u.ok("comment", s.issue, "from "+s.name)
		claim := heldClaim(t, s.u, s.issue)
		if claim.By != principal || claim.Session != s.session || claim.Epoch != 1 {
			t.Fatalf("%s claim = %+v, want %s/%s epoch 1", s.name, claim, principal, s.session)
		}
		if got := eventSessions(t, s.u, s.issue, "comment.add"); !slices.Equal(got, []string{s.session}) {
			t.Fatalf("%s comment recorded sessions %q, want %s", s.name, got, s.session)
		}
	}
	keys := map[string]string{}
	sessions := map[string]*harnessSeat{}
	for _, s := range seats {
		if prev, ok := keys[s.key]; ok {
			t.Errorf("%s and %s signed in with one key %q", prev, s.name, s.key)
		}
		keys[s.key] = s.name
		if prev, ok := sessions[s.session]; ok {
			t.Errorf("%s and %s share session %s", prev.name, s.name, s.session)
		}
		sessions[s.session] = s
	}

	for _, holder := range seats {
		for _, other := range seats {
			if other == holder {
				continue
			}
			r := other.u.run("v0.2.0", "start", holder.issue)
			want := holder.issue + " is held by your session " + holder.session
			if r.code == 0 || !strings.Contains(r.stderr, want) {
				t.Errorf("%s start of %s's issue: exit %d\n%s%s\nwant a refusal containing %q",
					other.name, holder.name, r.code, r.stdout, r.stderr, want)
			}
		}
		claim := heldClaim(t, holder.u, holder.issue)
		if claim.Session != holder.session || claim.Epoch != 1 {
			t.Fatalf("after the refused starts, %s claim = %+v, want %s epoch 1", holder.name, claim, holder.session)
		}
	}

	var wg sync.WaitGroup
	errc := make(chan string, len(seats))
	for _, s := range seats {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := s.u.run("v0.2.0", "comment", s.issue, "concurrent "+s.name)
			if r.code != 0 {
				errc <- fmt.Sprintf("%s concurrent comment: exit %d\n%s%s", s.name, r.code, r.stdout, r.stderr)
			}
		}()
	}
	wg.Wait()
	close(errc)
	commentFailed := false
	for msg := range errc {
		t.Error(msg)
		commentFailed = true
	}
	if commentFailed {
		return
	}
	for _, s := range seats {
		got := eventSessions(t, s.u, s.issue, "comment.add")
		want := []string{s.session, s.session}
		if !slices.Equal(got, want) {
			t.Errorf("%s comments recorded sessions %q, want %q", s.name, got, want)
		}
	}

	who := decode[proto.WhoResult](t, observer.ok("who", "--json"))
	seen := map[string]proto.Agent{}
	for _, a := range who.Agents {
		if a.Principal != principal {
			continue
		}
		if _, ok := seen[a.Session]; ok {
			t.Errorf("who lists %s/%s twice", principal, a.Session)
		}
		seen[a.Session] = a
	}
	if len(seen) != len(seats) {
		t.Errorf("who lists %d sessions of %s, want %d: %+v", len(seen), principal, len(seats), seen)
	}
	for _, s := range seats {
		a, ok := seen[s.session]
		if !ok {
			t.Errorf("who has no %s/%s", s.name, s.session)
			continue
		}
		if a.Harness != s.harness || !slices.Equal(a.Claims, []string{s.issue}) {
			t.Errorf("who %s = harness %q claims %v, want %s holding %s", s.name, a.Harness, a.Claims, s.harness, s.issue)
		}
	}

	// A live session of another harness keeps the claim. --take --force
	// --reason is how this session takes it, and the session that lost
	// it is the one told.
	loser, taker := seats[0], seats[2]
	if r := taker.u.run("v0.2.0", "start", loser.issue, "--take", "--force", "--reason", "claude-a has stopped on this issue"); r.code != 0 {
		t.Fatalf("%s --take: exit %d\n%s%s", taker.name, r.code, r.stdout, r.stderr)
	}
	moved := heldClaim(t, observer, loser.issue)
	if moved.By != principal || moved.Session != taker.session || moved.Epoch != 2 {
		t.Fatalf("after --take, claim = %+v, want %s/%s epoch 2", moved, principal, taker.session)
	}
	for _, s := range seats {
		if s == loser {
			continue
		}
		claim := heldClaim(t, s.u, s.issue)
		if claim.Session != s.session || claim.Epoch != 1 {
			t.Fatalf("%s's own claim = %+v after the takeover", s.name, claim)
		}
	}
	lost := inboxItem(t, loser.u, "claim.lost", loser.issue)
	if lost.Session != loser.session || !strings.Contains(lost.Body, taker.session) {
		t.Fatalf("%s inbox claim.lost = %+v, want session %s naming %s", loser.name, lost, loser.session, taker.session)
	}
	takerBox := decode[proto.InboxResult](t, taker.u.ok("inbox", "--json"))
	for _, it := range takerBox.Items {
		if it.Kind == "claim.lost" && it.Issue == loser.issue {
			t.Fatalf("%s saw %s's claim.lost: %+v", taker.name, loser.name, it)
		}
	}
	taker.u.ok("inbox", "--ack-all")
	kept := inboxItem(t, loser.u, "claim.lost", loser.issue)
	if kept.ID != lost.ID || kept.Session != loser.session {
		t.Fatalf("after %s acked its inbox, %s's claim.lost = %+v, want it still %d", taker.name, loser.name, kept, lost.ID)
	}
}

// harnessSeat is one agent run: its own key and home, the harness's
// environment, and the MCP server that run's process would start.
type harnessSeat struct {
	name, session, harness, hook string
	shell                        map[string]string
	mcpOmit                      []string
	// stray is a cloud-session file planted in this home. A harness
	// that is not Cursor must not take it.
	stray string

	u     *user
	issue string
	cs    *mcp.ClientSession
	key   string
}

// prepare plants a stray cloud-session file and sets the shell's
// environment. The data directory newUser put in the environment stays.
func (s *harnessSeat) prepare(t *testing.T) {
	t.Helper()
	if s.stray != "" {
		if err := client.WriteCloudSession(s.u.home, s.stray); err != nil {
			t.Fatal(err)
		}
	}
	s.useShell()
}

func (s *harnessSeat) useShell() {
	for k, v := range s.shell {
		s.u.env[k] = v
	}
}

// useMCP is the MCP process's environment: the shell's, without the
// variables that process is not given. Grok's MCP server has no
// CURSOR_CONVERSATION_ID; it reads the file the shell recorded.
func (s *harnessSeat) useMCP() {
	s.useShell()
	for _, k := range s.mcpOmit {
		delete(s.u.env, k)
	}
}

// runHook is the harness's session-start hook, with that harness's payload.
func (s *harnessSeat) runHook(t *testing.T) {
	t.Helper()
	payload := map[string]string{
		"session_id":      s.session,
		"cwd":             filepath.Join(s.u.repo, "src"),
		"hook_event_name": "SessionStart",
	}
	args := []string{"prime", "--hook"}
	if s.hook != "" {
		payload = map[string]string{
			"conversation_id": s.session,
			"cwd":             filepath.Join(s.u.repo, "src"),
			"hook_event_name": "sessionStart",
		}
		args = []string{"prime", "--hook=" + s.hook}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	s.u.stdin = string(body)
	out := s.u.ok(args...)
	s.u.stdin = ""
	if strings.Contains(out, "prime failed") || !strings.Contains(out, "session "+s.session) {
		t.Fatalf("%s hook:\n%s", s.name, out)
	}
}

// openMCP runs `aries mcp` as this seat, over pipes, the way the harness
// starts it. The process's environment is whatever useMCP left.
func (s *harnessSeat) openMCP(t *testing.T) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- cli.Run(context.Background(), []string{"-C", s.u.repo, "mcp"}, cli.Env{
			Stdin: inR, Stdout: outW, Stderr: &errb,
			Getenv:      func(k string) string { return s.u.env[k] },
			UserHomeDir: func() (string, error) { return s.u.home, nil },
			Hostname:    func() (string, error) { return "laptop-test", nil },
			Version:     "v0.2.0",
		})
		_ = outW.Close()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e-" + s.name}, nil).Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		_ = inW.Close()
		_ = outR.Close()
		t.Fatalf("%s: aries mcp: %v", s.name, err)
	}
	s.cs = cs
	t.Cleanup(func() {
		_ = cs.Close()
		_ = inW.Close()
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("%s: aries mcp exited %d\n%s", s.name, code, errb.String())
			}
		case <-time.After(patience):
			t.Errorf("%s: aries mcp did not exit", s.name)
		}
	})
}

func (s *harnessSeat) tool(t *testing.T, name string, args map[string]any) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := s.cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s %s: %v", s.name, name, err)
	}
	if res.IsError || len(res.Content) == 0 {
		t.Fatalf("%s %s: %+v", s.name, name, res)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("%s %s: content %T", s.name, name, res.Content[0])
	}
	return text.Text
}

func eventSessions(t *testing.T, u *user, id, op string) []string {
	t.Helper()
	h := decode[proto.HistoryResult](t, u.ok("history", id, "--json"))
	var got []string
	for _, e := range h.Events {
		if e.Op == op {
			got = append(got, e.Session)
		}
	}
	return got
}

func heldClaim(t *testing.T, u *user, id string) proto.Claim {
	t.Helper()
	sh := decode[proto.ShowResult](t, u.ok("show", id, "--json"))
	if sh.Claim == nil {
		t.Fatalf("%s has no claim", id)
	}
	return *sh.Claim
}

func inboxItem(t *testing.T, u *user, kind, issue string) proto.InboxItem {
	t.Helper()
	box := decode[proto.InboxResult](t, u.ok("inbox", "--json"))
	for _, it := range box.Items {
		if it.Kind == kind && it.Issue == issue {
			return it
		}
	}
	t.Fatalf("inbox has no %s for %s: %+v", kind, issue, box.Items)
	return proto.InboxItem{}
}
