package offline

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/dpop"
	"github.com/ariesworx/aries/internal/outbox"
	"github.com/ariesworx/aries/internal/proto"
)

// TestMain keeps every test here away from the real home directory,
// ssh-agent and data directory (clienttest).
func TestMain(m *testing.M) {
	restore := clienttest.Isolate()
	code := m.Run()
	restore()
	os.Exit(code)
}

// repo is a checkout whose .aries.yaml names a server nothing runs,
// with two key files: `key:` names the first.
type repo struct {
	dir        string
	mine, also string // the keys' fingerprints
}

func newRepo(t *testing.T) repo {
	t.Helper()
	r := repo{dir: t.TempDir()}
	write := func(name string) string {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		block, err := ssh.MarshalPrivateKey(priv, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.dir, name), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
		sp, err := ssh.NewPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		return ssh.FingerprintSHA256(sp)
	}
	r.mine, r.also = write("id_mine"), write("id_also")
	cfg := fmt.Sprintf("project: %s\nserver:\n  host: 127.0.0.1\n  port: 2222\n  host_key: %s\nkey: id_mine\n", project, hostKey)
	if err := os.WriteFile(filepath.Join(r.dir, client.ConfigFile), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return r
}

// newClient returns a Client in r with a data directory of its own and
// env as its environment.
func (r repo) newClient(t *testing.T, env map[string]string) *Client {
	t.Helper()
	all := map[string]string{EnvDataDir: ownDir(t)}
	for k, v := range env {
		all[k] = v
	}
	return &Client{Dir: r.dir, GOOS: "linux", Getenv: func(k string) string { return all[k] },
		UserHomeDir: func() (string, error) { return t.TempDir(), nil },
		Now:         func() time.Time { return t0 }, Session: "cli", Machine: "laptop"}
}

// keyedConn is a connection that says which key signed it in.
type keyedConn struct {
	fakeConn
	key string
}

func (c *keyedConn) Key() client.KeyInfo {
	return client.KeyInfo{Fingerprint: c.key, Source: "file", By: "key: in " + client.ConfigFile}
}

// A key the server gives to another principal no longer sends what the
// first one queued with it: the entries stay, and the person is told
// once, in one line with a fix.
func TestConnectedSaysWhenAKeyMoved(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	c := r.newClient(t, nil)
	if got := c.Connected(&keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine}); got != "" {
		t.Errorf("Connected at the first handshake = %q, want nothing to say", got)
	}
	args := proto.CommentArgs{ID: "ar-a", Body: "a note", Idem: proto.NewIdem("cli")}
	if _, err := c.Keep("", proto.OpComment, args, errReach); err != nil {
		t.Fatal(err)
	}
	bob := &keyedConn{fakeConn: fakeConn{who: "bob"}, key: r.mine}
	want := "outbox: the server now takes this key for bob, not alice, so 1 write queued as alice is not sent with it; " +
		"fix: sign in with a key of alice's to send them, or run `aries outbox --principal alice` to see or drop them"
	if got := c.Connected(bob); got != want {
		t.Errorf("Connected after the key moved = %q\nwant %q", got, want)
	}
	if rep, err := c.Replay(t.Context(), bob); err != nil || rep.Delivered != 0 || len(bob.calls) != 0 {
		t.Errorf("Replay as bob = %+v, %v, sending %v; want nothing of alice's sent", rep, err, bob.calls)
	}
	if got := c.Connected(bob); got != "" {
		t.Errorf("Connected again as bob = %q, want it said once", got)
	}
	l, _, err := c.Local()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := l.Waiting("alice"); err != nil || n.Pending != 1 {
		t.Errorf("Waiting(alice) = %+v, %v; want her entry left where it was", n, err)
	}
}

// TestClientReplaysItsOwnKind: the server judges a replayed write by the
// session of the connection that sends it, so a person's terminal sends
// only what was queued at a person's terminal, and an agent's session
// only what was queued in a session that is not; the rest waits, in its
// place, for its own kind.
func TestClientReplaysItsOwnKind(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	person := r.newClient(t, nil) // the session cli
	person.Connected(&keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine})
	agent := &Client{}
	*agent = *person
	agent.Session = "cc-agent"
	keep := func(c *Client, id string) {
		t.Helper()
		if _, err := c.Keep("", proto.OpComment, proto.CommentArgs{ID: id, Body: "a note", Idem: proto.NewIdem("x")}, errReach); err != nil {
			t.Fatal(err)
		}
	}
	keep(agent, "ar-agent1")
	keep(person, "ar-person")
	keep(agent, "ar-agent2")

	term := &keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine}
	rep, err := person.Replay(t.Context(), term)
	if err != nil || rep.Delivered != 1 || rep.Elsewhere != 2 || rep.Pending != 2 {
		t.Errorf("the terminal's replay = %+v, %v; want its one entry sent and the agent's 2 left", rep, err)
	}
	if want := []string{"comment ar-person"}; !slices.Equal(term.calls, want) {
		t.Errorf("the terminal sent %q, want %q", term.calls, want)
	}
	mcp := &keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine}
	rep, err = agent.Replay(t.Context(), mcp)
	if err != nil || rep.Delivered != 2 || rep.Elsewhere != 0 || rep.Pending != 0 {
		t.Errorf("the agent's replay = %+v, %v; want its 2 entries sent", rep, err)
	}
	if want := []string{"comment ar-agent1", "comment ar-agent2"}; !slices.Equal(mcp.calls, want) {
		t.Errorf("the agent's session sent %q, want %q, in order", mcp.calls, want)
	}
}

// An agent entry queued after a cli entry on the same issue waits for
// it: a person's acceptance at the terminal, then the agent's finish,
// reach the server in that order, whichever session connects first.
// Entries about other issues, and those that name none, go on.
func TestOwnKindWaitsBehindTheOtherKind(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	person := r.newClient(t, nil)
	person.Connected(&keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine})
	agent := &Client{}
	*agent = *person
	agent.Session = "cc-agent"
	keep := func(c *Client, op string, args any) {
		t.Helper()
		if _, err := c.Keep("", op, args, errReach); err != nil {
			t.Fatal(err)
		}
	}
	keep(person, proto.OpComment, proto.CommentArgs{ID: "ar-x", Body: "accepted", Idem: proto.NewIdem("x")})
	keep(agent, proto.OpComment, proto.CommentArgs{ID: "ar-x", Body: "finished", Idem: proto.NewIdem("x")})
	keep(agent, proto.OpComment, proto.CommentArgs{ID: "ar-y", Body: "elsewhere", Idem: proto.NewIdem("x")})
	keep(agent, proto.OpRemember, proto.RememberArgs{Key: "ar-x", Body: "a memory, not the issue", Idem: proto.NewIdem("x")})

	mcp := &keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine}
	rep, err := agent.Replay(t.Context(), mcp)
	if err != nil || rep.Delivered != 2 || rep.Elsewhere != 2 || rep.Pending != 2 {
		t.Errorf("the agent's replay = %+v, %v; want ar-y and the memory sent, ar-x's two left", rep, err)
	}
	if want := []string{"comment ar-y", "remember ar-x"}; !slices.Equal(mcp.calls, want) {
		t.Errorf("the agent's session sent %q, want %q", mcp.calls, want)
	}
	term := &keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine}
	if rep, err := person.Replay(t.Context(), term); err != nil || rep.Delivered != 1 || rep.Pending != 1 {
		t.Errorf("the terminal's replay = %+v, %v; want its acceptance sent", rep, err)
	}
	mcp2 := &keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine}
	if rep, err := agent.Replay(t.Context(), mcp2); err != nil || rep.Delivered != 1 || rep.Pending != 0 {
		t.Errorf("the agent's next replay = %+v, %v; want the finish sent now", rep, err)
	}
	if want := []string{"comment ar-x"}; !slices.Equal(mcp2.calls, want) {
		t.Errorf("the agent's session then sent %q, want %q", mcp2.calls, want)
	}
}

// The notice tells each kind of session what it sends itself, and who
// sends what waits for the other kind.
func TestNoticeByKind(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	person := r.newClient(t, nil)
	conn := &keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine}
	person.Connected(conn)
	agent := &Client{}
	*agent = *person
	agent.Session = "cc-agent"
	keep := func(c *Client, id string) {
		t.Helper()
		if _, err := c.Keep("", proto.OpComment, proto.CommentArgs{ID: id, Body: "b", Idem: proto.NewIdem("x")}, errReach); err != nil {
			t.Fatal(err)
		}
	}
	keep(person, "ar-1")
	if got, want := agent.Notice(conn),
		"outbox: 1 write queued at the user's terminal while the server was away waits for a command there: tell the user to run any aries command"; got != want {
		t.Errorf("the agent's notice = %q, want %q", got, want)
	}
	keep(agent, "ar-2")
	keep(agent, "ar-3")
	if got, want := agent.Notice(conn),
		"outbox: 2 writes made while the server was away wait to be sent, which aries does by itself; 1 more, queued at the user's terminal, waits for a command there: tell the user to run any aries command"; got != want {
		t.Errorf("the agent's notice = %q, want %q", got, want)
	}
	if got, want := person.Notice(conn),
		"outbox: 1 write made while the server was away waits to be sent, which aries does by itself; 2 more, queued in an agent's session, wait for an agent's session of yours, which sends them by itself"; got != want {
		t.Errorf("the terminal's notice = %q, want %q", got, want)
	}
}

func TestSameKind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{proto.CLISession, proto.CLISession, true},
		{"cc-1", "cc-2", true},
		{proto.CISession, "cc-1", true},
		{"", "cc-1", true},
		{proto.CLISession, "cc-1", false},
		{proto.CISession, proto.CLISession, false},
		{"", proto.CLISession, false},
	} {
		if got := SameKind(tc.a, tc.b); got != tc.want {
			t.Errorf("SameKind(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// TestClientKeepsForWhoeverTheKeyWas pins the rule from the keys aries
// would offer to an outbox: nothing is queued until the server has taken
// one of them for someone, and the write then goes to that principal's
// outbox, whichever key the environment names now.
func TestClientKeepsForWhoeverTheKeyWas(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	args := proto.CommentArgs{ID: "ar-a", Body: "a note", Idem: proto.NewIdem("cli")}

	c := r.newClient(t, nil)
	_, err := c.Keep("", proto.OpComment, args, errReach)
	if pe, ok := errors.AsType[*proto.Error](err); !ok || !errors.Is(err, ErrNotQueued) || !strings.Contains(pe.Message, "never reached the server with this key") {
		t.Fatalf("Keep before any handshake = %v, want the refusal that says this machine never reached the server", err)
	}

	c.Connected(&keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine})
	kept, err := c.Keep("", proto.OpComment, args, errReach)
	if err != nil || kept.Principal != "alice" || kept.Entry.Session != "cli" || kept.Entry.Machine != "laptop" {
		t.Fatalf("Keep after alice's handshake = %+v, %v; want it in alice's outbox, with the session and machine", kept, err)
	}

	// Another key, which the server never took: nobody's write.
	also := filepath.Join(r.dir, "id_also")
	other := &Client{}
	*other = *c // the same machine and data directory
	other.Getenv = withEnv(c.Getenv, client.EnvKeyFile, also)
	if _, err := other.Keep("", proto.OpComment, args, errReach); !errors.Is(err, ErrNotQueued) {
		t.Errorf("Keep with a key the server never took = %v, want a refusal", err)
	}
	// The server took it for the agent's principal: its writes go to that
	// outbox and not alice's, and alice's key still means alice.
	other.Connected(&keyedConn{fakeConn: fakeConn{who: "alice-agent"}, key: r.also})
	if kept, err := other.Keep("", proto.OpComment, args, errReach); err != nil || kept.Principal != "alice-agent" {
		t.Errorf("Keep with the agent's key = %+v, %v; want it in alice-agent's outbox", kept, err)
	}
	if kept, err := c.Keep("", proto.OpComment, args, errReach); err != nil || kept.Principal != "alice" {
		t.Errorf("Keep with alice's key = %+v, %v; want it in alice's outbox", kept, err)
	}

	// Each connection delivers its own principal's outbox and no other.
	agent := &keyedConn{fakeConn: fakeConn{who: "alice-agent"}, key: r.also}
	if rep, err := other.Replay(t.Context(), agent); err != nil || rep.Delivered != 1 || len(agent.calls) != 1 {
		t.Errorf("Replay as alice-agent = %+v, %v, sending %v; want its one entry", rep, err, agent.calls)
	}
	l, _, err := c.Local()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := l.Waiting("alice"); err != nil || n.Pending != 2 {
		t.Errorf("Waiting(alice) after the agent's replay = %+v, %v; want her 2 entries untouched", n, err)
	}
}

// envKeyedConn is a connection signed in by the key ARIES_PRIVATE_KEY
// holds.
type envKeyedConn struct {
	fakeConn
	key string
}

func (c *envKeyedConn) Key() client.KeyInfo {
	return client.KeyInfo{Fingerprint: c.key, Source: "env", By: client.EnvPrivateKey}
}

// A key from ARIES_PRIVATE_KEY is the one key offered, as a key file is:
// what is queued with it goes to the outbox of whoever the server took
// it for, by its fingerprint, in either of its forms.
func TestClientKeepsForTheVariablesKey(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	text, err := os.ReadFile(filepath.Join(r.dir, "id_also"))
	if err != nil {
		t.Fatal(err)
	}
	// The same checkout with no key: in its .aries.yaml.
	bare := repo{dir: t.TempDir(), mine: r.mine, also: r.also}
	cfg := fmt.Sprintf("project: %s\nserver:\n  host: 127.0.0.1\n  port: 2222\n  host_key: %s\n", project, hostKey)
	if err := os.WriteFile(filepath.Join(bare.dir, client.ConfigFile), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	args := proto.CommentArgs{ID: "ar-a", Body: "a note", Idem: proto.NewIdem("cli")}
	for _, tc := range []struct {
		name  string
		r     repo
		value string
	}{
		{"its text, beside key:", r, string(text)},
		{"its base64, beside key:", r, base64.StdEncoding.EncodeToString(text)},
		{"its text, with no key:", bare, string(text)},
		{"its base64, with no key:", bare, base64.StdEncoding.EncodeToString(text)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := tc.r.newClient(t, map[string]string{client.EnvPrivateKey: tc.value})
			if _, err := c.Keep("", proto.OpComment, args, errReach); !errors.Is(err, ErrNotQueued) {
				t.Fatalf("Keep before any handshake = %v, want a refusal", err)
			}
			c.Connected(&envKeyedConn{fakeConn: fakeConn{who: "alice-agent"}, key: r.also})
			if kept, err := c.Keep("", proto.OpComment, args, errReach); err != nil || kept.Principal != "alice-agent" {
				t.Errorf("Keep with the variable's key = %+v, %v; want it in alice-agent's outbox", kept, err)
			}
			// Without the variable, key:'s key (alice's, which the server
			// never took) or none: nothing is queued.
			plain := &Client{}
			*plain = *c
			plain.Getenv = withEnv(c.Getenv, client.EnvPrivateKey, "")
			if _, err := plain.Keep("", proto.OpComment, args, errReach); !errors.Is(err, ErrNotQueued) {
				t.Errorf("Keep with key:'s key, never taken = %v, want a refusal", err)
			}
		})
	}
}

// The cache served offline is chosen as an outbox is: by the key this
// process would offer and whom the server last took it for. So a key the
// server took for someone else, or never took, is never shown alice's
// copy; and every handshake notes when the server was reached.
func TestClientCacheIsWhoeverTheKeyWas(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	c := r.newClient(t, nil)
	if c.Cached() != nil {
		t.Error("Cached before any handshake is someone's; want nobody's")
	}
	c.Connected(&keyedConn{fakeConn: fakeConn{who: "alice"}, key: r.mine})
	if got := c.LastReached(); !got.Equal(t0) {
		t.Errorf("LastReached after a handshake = %v, want %v", got, t0)
	}
	if err := c.CacheOf("alice").Keep(proto.OpShow, proto.ShowArgs{ID: "ar-a"}, shown("ar-a", "Alice's")); err != nil {
		t.Fatal(err)
	}
	var s proto.ShowResult
	if cache := c.Cached(); cache == nil {
		t.Fatal("Cached with alice's key = nil, want alice's cache")
	} else if _, ok := cache.Answer(proto.OpShow, proto.ShowArgs{ID: "ar-a"}, &s); !ok || s.Issue.Title != "Alice's" {
		t.Errorf("alice's cache answered %+v, %v; want her copy", s, ok)
	}

	other := &Client{}
	*other = *c // the same machine and data directory
	other.Getenv = withEnv(c.Getenv, client.EnvKeyFile, filepath.Join(r.dir, "id_also"))
	if other.Cached() != nil {
		t.Error("Cached with a key the server never took is someone's; want nobody's")
	}
	other.Connected(&keyedConn{fakeConn: fakeConn{who: "bob"}, key: r.also})
	if cache := other.Cached(); cache == nil {
		t.Fatal("Cached with bob's key = nil, want bob's cache")
	} else if _, ok := cache.Answer(proto.OpShow, proto.ShowArgs{ID: "ar-a"}, &s); ok {
		t.Error("bob's cache answered with alice's copy")
	}
}

// A write lost with its connection belongs to that connection's
// principal, which the server said: no guess is made.
func TestClientKeepsForTheConnectionsPrincipal(t *testing.T) {
	t.Parallel()
	c := newRepo(t).newClient(t, nil)
	kept, err := c.Keep("bob", proto.OpHandoff, proto.HandoffArgs{ID: "ar-a", Note: "n", Idem: proto.NewIdem("cli")}, errReach)
	if err != nil || kept.Principal != "bob" || kept.Entry.Seq != 1 {
		t.Errorf("Keep(bob) = %+v, %v; want entry 1 of bob's outbox", kept, err)
	}
}

func TestClientKeepWithoutADataDirectory(t *testing.T) {
	t.Parallel()
	c := newRepo(t).newClient(t, map[string]string{EnvDataDir: "relative"})
	_, err := c.Keep("alice", proto.OpComment, proto.CommentArgs{ID: "ar-a", Body: "b", Idem: "cli-1"}, errReach)
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok || !errors.Is(err, ErrNotQueued) || pe.Code != proto.CodeUnavailable || !strings.Contains(pe.Fix, EnvDataDir) ||
		!strings.Contains(pe.Message, "was not queued") {
		t.Errorf("Keep without a data directory = %v, want a refusal whose fix names %s", err, EnvDataDir)
	}
}

func TestNotice(t *testing.T) {
	t.Parallel()
	c := newRepo(t).newClient(t, nil)
	c.Outbox = outbox.Options{}
	conn := &fakeConn{who: "alice", answers: map[string]error{
		"ar-gone": proto.Errf(proto.CodeNotFound, "find the id with `aries list`", "issue ar-gone not found"),
		"ar-slow": proto.Errf(proto.CodeUnavailable, "retry", "the server could not complete comment"),
	}}
	if got := c.Notice(conn); got != "" {
		t.Errorf("Notice with nothing queued = %q, want none", got)
	}
	keep := func(id string) {
		t.Helper()
		if _, err := c.Keep("alice", proto.OpComment, proto.CommentArgs{ID: id, Body: "b", Idem: proto.NewIdem("cli")}, errReach); err != nil {
			t.Fatal(err)
		}
	}
	keep("ar-gone")
	if got, want := c.Notice(conn), "outbox: 1 write made while the server was away waits to be sent, which aries does by itself"; got != want {
		t.Errorf("Notice = %q, want %q", got, want)
	}
	keep("ar-slow")
	keep("ar-b")
	if _, err := c.Replay(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	want := "outbox: 1 write made while the server was away was refused and 2 wait to be sent: tell the user to run `aries outbox`"
	if got := c.Notice(conn); got != want {
		t.Errorf("Notice = %q, want %q", got, want)
	}
	if got := c.Notice(&fakeConn{who: "bob"}); got != "" {
		t.Errorf("Notice for bob = %q, want none: the outbox is alice's", got)
	}
}

// Lost is the line a cloud session's queued writes, and its prime's
// notice of them, carry, and only a cloud session's: the outbox is in
// the container, which goes when the session ends.
func TestLost(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	for v, want := range map[string]string{"true": CloudLost, "": "", "false": "", "1": ""} {
		if got := r.newClient(t, map[string]string{"CLAUDE_CODE_REMOTE": v}).Lost(); got != want {
			t.Errorf("Lost with CLAUDE_CODE_REMOTE=%q = %q, want %q", v, got, want)
		}
	}
	if !strings.Contains(CloudLost, "aries doctor") || !strings.Contains(CloudLost, "lost") {
		t.Errorf("CloudLost = %q, want it to say the writes are lost and how to reach the server", CloudLost)
	}
}

func TestNoQueue(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{"": false, "0": false, "false": false, "1": true, "true": true, "yes": true} {
		if got := NoQueue(func(k string) string { return map[string]string{EnvNoQueue: v}[k] }); got != want {
			t.Errorf("NoQueue with %s=%q = %v, want %v", EnvNoQueue, v, got, want)
		}
	}
}

func withEnv(getenv func(string) string, key, value string) func(string) string {
	return func(k string) string {
		if k == key {
			return value
		}
		return getenv(k)
	}
}

// TestWhoseSignedIn: with a live sign-in for the server's URL, the
// writes queued over HTTPS are the sign-in's principal's, whatever the
// keys would say; once it has ended, the keys say, as before.
func TestWhoseSignedIn(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	const server = "https://aries.example.com"
	cfg := fmt.Sprintf("project: %s\nserver:\n  url: %s\n", project, server)
	if err := os.WriteFile(filepath.Join(r.dir, client.ConfigFile), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	c := r.newClient(t, nil)
	k, err := dpop.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SaveSignIn(c.Getenv(EnvDataDir), &client.SignIn{Server: server, Token: "t", ExpiresAt: t0.Add(time.Hour),
		Scopes: []string{"cli", "mcp"}, Principal: "alice", Provider: "corp", Grant: "g-1", Key: k}); err != nil {
		t.Fatal(err)
	}
	l, cfgRead, err := c.Local()
	if err != nil {
		t.Fatal(err)
	}
	if who := c.Whose(l, cfgRead); who != "alice" {
		t.Errorf("Whose with alice's live sign-in = %q, want alice", who)
	}
	c.Now = func() time.Time { return t0.Add(2 * time.Hour) }
	if who := c.Whose(l, cfgRead); who == "alice" {
		t.Errorf("Whose with alice's sign-in ended = %q, want what the keys say", who)
	}
}

// A Client given a Config keeps what it keeps for that config's server
// and project, never for the .aries.yaml of the directory it runs in:
// `aries admin --server` run inside another project's checkout.
func TestClientConfigOverridesDir(t *testing.T) {
	t.Parallel()
	const (
		other  = "00000000-0000-4000-8000-0000000000b2"
		server = "https://aries.example.com"
	)
	tests := []struct {
		name string
		// repoServer is the server the checkout's .aries.yaml names, by
		// url; "" keeps newRepo's, an SSH one.
		repoServer string
		// project is the checkout's; the Config's is always other.
		project string
		// sameServer is whether the checkout's server and the Config's
		// are one server.
		sameServer bool
	}{
		{name: "another server and another project"},
		{name: "the same server and another project", repoServer: server, sameServer: true},
		{name: "another server and the same project", repoServer: "https://other.example.com", project: other},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			if tc.repoServer != "" {
				proj := project
				if tc.project != "" {
					proj = tc.project
				}
				cfg := fmt.Sprintf("project: %s\nserver:\n  url: %s\n", proj, tc.repoServer)
				if err := os.WriteFile(filepath.Join(r.dir, client.ConfigFile), []byte(cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			c := r.newClient(t, nil)
			inRepo, _, err := c.Local()
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := client.ServerConfig(server, other, "")
			if err != nil {
				t.Fatal(err)
			}
			c.Config = cfg
			l, got, err := c.Local()
			if err != nil {
				t.Fatal(err)
			}
			if got != cfg {
				t.Errorf("Local returned the config %+v, want the one given", got)
			}
			// What is kept is the Config's server's and project's, in its
			// own directory beside the checkout's, whichever of the two
			// differs from the checkout's.
			if l.project != other || (l.server == inRepo.server) != tc.sameServer || l.dir == inRepo.dir || filepath.Dir(l.dir) != filepath.Dir(inRepo.dir) {
				t.Errorf("Local with a Config is project %s, server %s, in %s; want project %s, the server of the checkout's (%s) being the same: %v, in a directory beside %s",
					l.project, l.server, l.dir, other, inRepo.server, tc.sameServer, inRepo.dir)
			}
		})
	}
}
