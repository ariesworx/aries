package e2e

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ariesworx/aries/internal/mcpserver"
	"github.com/ariesworx/aries/internal/proto"
)

// clock is a test clock for the store, moved by hand.
type clock struct {
	mu sync.Mutex // guards t
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// lines is a buffer safe to read while the CLI writes to it.
type lines struct {
	mu sync.Mutex // guards b
	b  bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// waitFor polls f until it holds, or fails the test.
func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// content runs a tool and returns every text block of its result.
func (a *agent) content(name string, args map[string]any) []string {
	a.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := a.cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || res.IsError {
		a.t.Fatalf("%s: %v %+v", name, err, res)
	}
	var out []string
	for _, c := range res.Content {
		tc, ok := c.(*mcp.TextContent)
		if !ok {
			a.t.Fatalf("%s: content %T", name, c)
		}
		out = append(out, tc.Text)
	}
	return out
}

// Alice's agent loses its claim to bob after the lease runs out, and hears
// of it on its next tool result without asking; bob hands the issue back
// with a structured handoff, and alice's agent finds it in the inbox and
// on start.
func TestInboxLostClaimAndHandoff(t *testing.T) {
	t.Parallel()
	clk := &clock{t: time.Now().UTC()}
	w := newWorld(t, daemonOpts{now: clk.now})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-alice"
	ag := alice.mcp("v0.2.0")

	id := decode[proto.WriteResult](t, alice.ok("create", "Fix", "the", "parser", "--json")).ID
	ag.ok("start", map[string]any{"id": id})
	if got := ag.content("show", map[string]any{"id": id}); len(got) != 1 {
		t.Fatalf("an inbox line with nothing new: %q", got)
	}

	clk.add(16 * time.Minute) // past the agent's 15m lease, with no renewal
	bob.ok("start", id)

	got := ag.content("show", map[string]any{"id": id})
	if len(got) != 2 || got[1] != "inbox: 1 new (call inbox)" {
		t.Fatalf("next tool result after the takeover: %q", got)
	}
	if got := ag.content("ready", nil); len(got) != 1 {
		t.Fatalf("the line repeats: %q", got)
	}

	bob.ok("handoff", id, "parser half done", "--state", "partial", "--next", "write the tests",
		"--branch", "fix/"+id+"-parser", "--to", "alice", "--release")

	box := decode[mcpserver.Inbox](t, ag.content("inbox", nil)[0])
	if box.Unread != 2 || len(box.Items) != 2 {
		t.Fatalf("inbox: %+v", box)
	}
	handoff, lost := box.Items[0], box.Items[1] // newest first
	if lost.Kind != "claim.lost" || lost.Issue != id || lost.From != "bob" ||
		handoff.Kind != "issue.handoff" || handoff.Issue != id || handoff.Body != "write the tests" {
		t.Fatalf("items: %+v", box.Items)
	}
	box = decode[mcpserver.Inbox](t, ag.content("inbox", map[string]any{"ack": []int64{lost.ID, handoff.ID}})[0])
	if box.Acked != 2 || box.Unread != 0 || len(box.Items) != 0 {
		t.Fatalf("after ack: %+v", box)
	}

	show := decode[proto.ShowResult](t, alice.ok("show", id, "--json"))
	want := proto.HandoffFields{State: "partial", Next: "write the tests", Branch: "fix/" + id + "-parser", To: "alice"}
	if h := show.Handoff; h == nil || h.HandoffFields != want || h.Body != "parser half done" || h.Author != "bob" {
		t.Fatalf("show handoff: %+v", show.Handoff)
	}
	text := alice.ok("show", id)
	for _, s := range []string{"handoff from bob", "(partial, to alice)", "next: write the tests", "on branch: fix/" + id} {
		if !strings.Contains(text, s) {
			t.Errorf("show lacks %q:\n%s", s, text)
		}
	}

	st := decode[mcpserver.Started](t, ag.ok("start", map[string]any{"id": id}))
	if h := st.Handoff; h == nil || h.State != "partial" || h.Next != "write the tests" || h.To != "alice" || h.By != "bob" {
		t.Fatalf("start handoff: %+v", st.Handoff)
	}
}

// Two sessions of one person do not share an acknowledgement. The
// session that acks clears its own inbox; the other, started before the
// ack, still has the item. A session started after the ack counts it read.
func TestInboxAckIsPerSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	alice.env["ARIES_SESSION"] = "s-grok"
	alice.ok("ready") // s-grok has started before the ack below
	alice.env["ARIES_SESSION"] = "s-claude"
	alice.ok("ready") // alice is a known principal from here on
	id := decode[proto.WriteResult](t, bob.ok("create", "Shared", "worker", "--json")).ID
	bob.ok("comment", id, "@alice two harnesses")

	box := decode[proto.InboxResult](t, alice.ok("inbox", "--json"))
	if box.Unread != 1 || len(box.Items) != 1 || box.Items[0].Kind != "issue.mentioned" {
		t.Fatalf("inbox = %+v, want one mention", box)
	}
	if got := alice.ok("inbox", "--ack", strconv.FormatInt(box.Items[0].ID, 10)); got != "acked 1\n" {
		t.Fatalf("ack = %q", got)
	}
	if got := alice.ok("inbox"); got != "no unread items\n" {
		t.Fatalf("after ack = %q", got)
	}

	alice.env["ARIES_SESSION"] = "s-grok"
	other := decode[proto.InboxResult](t, alice.ok("inbox", "--json"))
	if other.Unread != 1 || len(other.Items) != 1 || other.Items[0].ID != box.Items[0].ID || other.Items[0].ReadAt != nil {
		t.Fatalf("other session = %+v, want the same mention unread", other)
	}
	alice.env["ARIES_SESSION"] = "s-claude"
	if got := alice.ok("inbox", "--ack-all"); got != "acked 0\n" {
		t.Fatalf("ack again = %q, want nothing new", got)
	}

	// A session that starts after the ack counts the mention read: it
	// was acted on before that session existed.
	alice.env["ARIES_SESSION"] = "s-later"
	later := decode[proto.InboxResult](t, alice.ok("inbox", "--all", "--json"))
	if later.Unread != 0 || len(later.Items) != 1 || later.Items[0].ID != box.Items[0].ID || later.Items[0].ReadAt == nil {
		t.Fatalf("later session = %+v, want the mention read", later)
	}
	if got := alice.ok("inbox", "--ack-all"); got != "acked 0\n" {
		t.Fatalf("later session's ack = %q, want nothing to ack", got)
	}
}

// A mention reaches a known principal's inbox, and `aries watch --json`
// prints it as it happens, one object per line, until interrupted.
func TestInboxMentionAndWatch(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	bob.ok("ready") // bob is a known principal from here on
	id := decode[proto.WriteResult](t, alice.ok("create", "Tidy", "the", "logs", "--json")).ID

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errb lines
	code := make(chan int, 1)
	go func() { code <- bob.runTo(ctx, &out, &errb, "v0.2.0", "watch", "--json") }()
	waitFor(t, "aries watch to start", func() bool { return strings.Contains(errb.String(), "watching your inbox") })

	alice.ok("comment", id, "@bob can you look at this?")
	waitFor(t, "the pushed mention", func() bool { return strings.Contains(out.String(), "\n") })
	cancel()
	if c := <-code; c != 0 {
		t.Fatalf("watch exit %d\n%s", c, errb.String())
	}
	first, _, _ := strings.Cut(out.String(), "\n")
	ev := decode[struct {
		Op   string          `json:"op"`
		Item proto.InboxItem `json:"item"`
	}](t, first)
	if ev.Op != "inbox" || ev.Item.Kind != "issue.mentioned" || ev.Item.Issue != id || ev.Item.From != "alice" ||
		ev.Item.Body != "@bob can you look at this?" {
		t.Fatalf("watch line: %s", first)
	}

	box := decode[proto.InboxResult](t, bob.ok("inbox", "--json"))
	if box.Unread != 1 || len(box.Items) != 1 || box.Items[0].ID != ev.Item.ID {
		t.Fatalf("inbox: %+v", box)
	}
	if got := bob.ok("inbox", "--ack", "#"+strconv.FormatInt(ev.Item.ID, 10)); got != "acked 1\n" {
		t.Fatalf("ack: %q", got)
	}
	if got := bob.ok("inbox"); got != "no unread items\n" {
		t.Fatalf("after ack: %q", got)
	}
	if got := alice.ok("inbox"); got != "no unread items\n" {
		t.Fatalf("alice mentioned no one: %q", got)
	}
}

// `aries watch --events --json` prints every issue event, the watching
// principal's own among them, which an inbox-only watch never shows.
func TestWatchEvents(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice := w.newUser("alice", "")
	alice.ok("ready")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errb, plainOut, plainErr lines
	code, plainCode := make(chan int, 1), make(chan int, 1)
	go func() { code <- alice.runTo(ctx, &out, &errb, "v0.2.0", "watch", "--events", "--json") }()
	go func() { plainCode <- alice.runTo(ctx, &plainOut, &plainErr, "v0.2.0", "watch", "--json") }()
	waitFor(t, "both watches to start", func() bool {
		return strings.Contains(errb.String(), "watching") && strings.Contains(plainErr.String(), "watching")
	})

	id := decode[proto.WriteResult](t, alice.ok("create", "Tidy", "the", "logs", "--json")).ID
	waitFor(t, "the pushed event", func() bool { return strings.Contains(out.String(), "\n") })
	cancel()
	if c := <-code; c != 0 {
		t.Fatalf("watch exit %d\n%s", c, errb.String())
	}
	<-plainCode
	first, _, _ := strings.Cut(out.String(), "\n")
	ev := decode[struct {
		Op    string      `json:"op"`
		Event proto.Event `json:"event"`
	}](t, first)
	if ev.Op != proto.EvEvent || ev.Event.Issue != id || ev.Event.Principal != "alice" {
		t.Fatalf("watch line: %s", first)
	}
	if plainOut.String() != "" {
		t.Fatalf("an inbox-only watch printed %q", plainOut.String())
	}
}
