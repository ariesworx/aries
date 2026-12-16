package offline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/outbox"
	"github.com/ariesworx/aries/internal/proto"
)

// EnvNoQueue is the variable that, set to anything but "", "0" or "false", makes a write that
// does not reach the server fail as it did before there was an outbox:
// `aries --no-queue` for a script or a CI job that must know.
const EnvNoQueue = "ARIES_NO_QUEUE"

// NoQueue reports whether the environment turns queueing off.
func NoQueue(getenv func(string) string) bool {
	switch getenv(EnvNoQueue) {
	case "", "0", "false":
		return false
	}
	return true
}

// Client is one process's way to its outboxes: the checkout it runs in,
// its environment, and what it calls itself. The zero value is not
// usable: Dir, GOOS, Getenv and UserHomeDir must be set.
type Client struct {
	// Dir is where the search for .aries.yaml starts.
	Dir string
	// Config, when set, is the config in place of the one Dir's search
	// finds: one built from the command line (client.ServerConfig), so
	// that what is kept for it is its server's and project's, never
	// those of a repository the command happens to run in.
	Config *client.Config
	// GOOS, Getenv and UserHomeDir find the data directory ([DataDir])
	// and the keys the process would offer ([client.Offered]).
	GOOS   string
	Getenv func(string) string
	// LookupEnv says whether a variable is set, which Getenv cannot:
	// an empty ARIES_PRIVATE_KEY is not the same as one unset. Nil
	// cannot tell them apart. The CLI sets os.LookupEnv.
	LookupEnv   func(string) (string, bool)
	UserHomeDir func() (string, error)
	// Now is the client's clock; time.Now when nil.
	Now func() time.Time
	// Session and Machine are who makes the writes this client keeps.
	Session, Machine string
	// Outbox bounds the outboxes; the zero value takes the defaults.
	Outbox outbox.Options
}

// Local returns what this machine keeps for the server and project of
// the checkout's config, which it returns too. The config is read on
// every call, as a dial reads it.
func (c *Client) Local() (*Local, *client.Config, error) {
	cfg := c.Config
	if cfg == nil {
		var err error
		if cfg, err = client.LoadConfig(c.Dir); err != nil {
			return nil, nil, err
		}
	}
	root, err := DataDir(c.GOOS, c.Getenv, c.UserHomeDir)
	if err != nil {
		return nil, nil, err
	}
	return Find(root, cfg.ServerIDs(c.Getenv), cfg.Project, Options{Now: c.Now, Outbox: c.Outbox, Address: Address(cfg, c.Getenv)}), cfg, nil
}

// Whose returns the principal this process's writes belong to while the
// server cannot say ([Local.Principal], by the keys it would offer and
// whether one is configured), or "" when this machine does not know.
func (c *Client) Whose(l *Local, cfg *client.Config) string {
	// Over HTTPS a live sign-in is presented in place of a key, so its
	// principal is whose the writes are.
	if t, err := cfg.Transport(c.Getenv); err == nil && t == client.TransportHTTPS {
		if root, err := DataDir(c.GOOS, c.Getenv, c.UserHomeDir); err == nil {
			now := time.Now
			if c.Now != nil {
				now = c.Now
			}
			if s, err := client.LoadSignIn(root, cfg.Server.URL); err == nil && s != nil && s.Live(now()) {
				return s.Principal
			}
		}
	}
	o, err := client.OfferedKeys(cfg, c.Getenv, c.LookupEnv, c.UserHomeDir)
	if err != nil || len(o.Keys) == 0 {
		return ""
	}
	offered := make([]string, len(o.Keys))
	for i, k := range o.Keys {
		offered[i] = k.Fingerprint
	}
	// A configured key (ARIES_PRIVATE_KEY, ARIES_KEY_FILE or key:) is
	// offered alone.
	who, _ := l.Principal(offered, o.Keys[0].Configured())
	return who
}

// Connected notes, after a handshake, who the server took the
// connection's key for. Failing to note it is not the caller's failure:
// it costs a later write its place in the outbox, which that write's
// refusal then says.
//
// It returns one line, with its fix, when the server took the key for
// someone else than it did before and that principal's outbox holds
// entries: this connection does not send them (doc.go, "Whose"), and a
// person should hear of it. Otherwise it returns "".
func (c *Client) Connected(conn Conn) (moved string) {
	l, _, err := c.Local()
	if err != nil {
		return ""
	}
	l.Touch()
	k, ok := conn.(interface{ Key() client.KeyInfo })
	if !ok || conn.Principal() == "" {
		return ""
	}
	was, _ := l.Reached(conn.Principal(), k.Key().Fingerprint, k.Key().Configured())
	if was == "" {
		return ""
	}
	n, err := l.Waiting(was)
	if err != nil || n.Pending+n.Refused == 0 {
		return ""
	}
	return fmt.Sprintf("outbox: the server now takes this key for %s, not %s, so %s queued as %s %s not sent with it; "+
		"fix: sign in with a key of %s's to send them, or run `aries outbox --principal %s` to see or drop them",
		conn.Principal(), was, writes(n.Pending+n.Refused), was, was2(n.Pending+n.Refused), was, was)
}

// Missed notes that the server was not reached just now, for `aries
// outbox` to show.
func (c *Client) Missed() {
	if l, _, err := c.Local(); err == nil {
		l.Missed()
	}
}

// Ended notes err, a dial's refusal, when it is the server's word that a
// principal's access to this project has ended ([client.AccessEnded]):
// what that principal queued for it is refused with the server's
// refusal ([Local.Ended]). It returns one line saying so, or "" when
// err is no such word or nothing waited. A failure to note it leaves
// the entries waiting, as they were.
func (c *Client) Ended(err error) string {
	who, ok := client.AccessEnded(err)
	if !ok {
		return ""
	}
	pe, _ := errors.AsType[*proto.Error](err) // AccessEnded says it is one
	l, _, lerr := c.Local()
	if lerr != nil {
		return ""
	}
	n, _ := l.Ended(who, pe)
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("outbox: %s queued as %s %s refused with it, and kept: `aries outbox` lists %s, to retry once access is back or drop",
		writes(n), who, was(n), them(n))
}

// CacheOf is the cache of principal, the principal of a connection the
// server let in, for what it reads to be kept; nil when this machine has
// nowhere to keep it.
func (c *Client) CacheOf(principal string) *Cache {
	l, _, err := c.Local()
	if err != nil || principal == "" {
		return nil
	}
	return l.Cache(principal)
}

// Cached is the cache of the principal this process's requests belong to
// while the server cannot say ([Client.Whose]), by the same rule as an
// outbox's, so that one principal's copy is never shown to another; nil
// when this machine does not know whose they are.
func (c *Client) Cached() *Cache {
	l, cfg, err := c.Local()
	if err != nil {
		return nil
	}
	who := c.Whose(l, cfg)
	if who == "" {
		return nil
	}
	return l.Cache(who)
}

// Forget removes, when err is the server's word that a principal's access
// to this project has ended ([client.AccessEnded]), that principal's
// cache of the project from this machine (design §18.6). It returns one
// line saying so, or "" when err is no such word or nothing was cached.
func (c *Client) Forget(err error) string {
	who, ok := client.AccessEnded(err)
	if !ok {
		return ""
	}
	l, _, lerr := c.Local()
	if lerr != nil {
		return ""
	}
	n, _ := l.Cache(who).Forget()
	if n == 0 {
		return ""
	}
	answers := "answers"
	if n == 1 {
		answers = "answer"
	}
	return fmt.Sprintf("cache: %d %s %s read from this project %s deleted from this machine", n, answers, who, was(n))
}

// LastReached is when this machine last reached the server, or the zero
// time when it has no record of it.
func (c *Client) LastReached() time.Time {
	l, _, err := c.Local()
	if err != nil {
		return time.Time{}
	}
	return l.LastReached()
}

func them(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// Keep queues the write op with args, which did not reach the server;
// reach is the error that says so. principal is who the connection it
// was lost on belonged to, or "" when there was none, and the keys this
// process would offer decide ([Client.Whose]). A refusal is as
// [Local.Keep]'s.
func (c *Client) Keep(principal, op string, args any, reach error) (Kept, error) {
	b, err := json.Marshal(args)
	if err != nil {
		return Kept{}, fmt.Errorf("queue %s: %w", op, err)
	}
	l, cfg, err := c.Local()
	if err != nil {
		pe, ok := errors.AsType[*proto.Error](err)
		if !ok {
			pe = proto.Errf(proto.CodeUnavailable, rerun, err.Error())
		}
		was := reach.Error()
		if rp, ok := errors.AsType[*proto.Error](reach); ok {
			was = rp.Message
		}
		return Kept{}, &notQueued{pe: proto.Errf(pe.Code, pe.Fix, fmt.Sprintf("%s, and this %s was not queued: %s", was, op, pe.Message))}
	}
	if principal == "" {
		principal = c.Whose(l, cfg)
	}
	return l.Keep(principal, outbox.Entry{Op: op, Args: b, Session: c.Session, Machine: c.Machine}, reach)
}

// Replay sends what waits for conn's principal on conn ([Local.Replay]),
// of the entries made in a session of the same kind as c's ([SameKind]):
// the server judges a replayed write by the session of the connection
// that sends it, and a person's terminal (the session cli) decides what
// an agent's session only proposes (design §18.7). So a person's command
// sends only what was queued at a person's terminal, and `aries mcp`
// only what was queued elsewhere; the rest waits for its own kind, and
// the report counts it in Elsewhere ([OwnKind]).
func (c *Client) Replay(ctx context.Context, conn Conn) (outbox.Report, error) {
	l, _, err := c.Local()
	if err != nil {
		return outbox.Report{}, err
	}
	return l.ReplayFor(ctx, conn, OwnKind(c.Session))
}

// OwnKind is the replay filter of a client in session: it takes the
// entries queued in a session of the same kind ([SameKind]), in order,
// except one about an issue (or a memory) that an entry of the other
// kind queued before it is also about. That entry waits for the other
// kind, and the later ones wait behind it, so that the writes on one
// issue reach the server in the order they were made: a person's
// acceptance queued at the terminal before an agent's finish is sent
// before it, rather than the finish arriving first and being refused.
// An entry that names nothing, a create, waits for nothing. The filter
// keeps what it has passed over across a replay's rounds: an entry it
// held back stays pending, and so holds the later ones in every round.
func OwnKind(session string) func(outbox.Entry) bool {
	behind := map[string]bool{}
	return func(e outbox.Entry) bool {
		about := targetKey(e)
		if !SameKind(e.Session, session) {
			if about != "" {
				behind[about] = true
			}
			return false
		}
		return about == "" || !behind[about]
	}
}

// targetKey is what e is about, as a key that tells an issue's id from
// a memory's key, or "" when it names neither.
func targetKey(e outbox.Entry) string {
	t := Target(e)
	switch {
	case t == "":
		return ""
	case e.Op == proto.OpRemember:
		return "memory " + t
	}
	return "issue " + t
}

// SameKind reports whether sessions a and b are of one kind for a
// replay: both a person's terminal (proto.CLISession), or neither.
func SameKind(a, b string) bool {
	return (a == proto.CLISession) == (b == proto.CLISession)
}

// CloudLost is the line a write queued in a cloud session, and prime's
// notice of what waits there, add: the outbox is a folder in the
// session's container, which goes when the session ends, and what is in
// it with it.
const CloudLost = "cloud session: this container's outbox is lost when the session ends; " +
	"reach the server before then (`aries doctor` says what fails), or redo the queued writes"

// Lost is [CloudLost] when the harness says c's session runs in an
// ephemeral cloud container ([client.CloudSession]), and "" otherwise.
func (c *Client) Lost() string {
	if client.CloudSession(c.Getenv) {
		return CloudLost
	}
	return ""
}

// Notice is the one line a session's start says of the outbox of conn's
// principal, or "" when nothing waits in it: how many writes wait for
// the server, and how many it refused, which only a person settles; and
// how many wait for the other kind of session, which this one does not
// send ([Client.Replay]).
func (c *Client) Notice(conn Conn) string {
	return c.NoticeFor(conn.Principal())
}

// NoticeFor is [Client.Notice] for principal's outbox, when there is no
// connection to say whose it is.
func (c *Client) NoticeFor(principal string) string {
	l, _, err := c.Local()
	if err != nil {
		return ""
	}
	n, err := l.WaitingFor(principal, c.Session)
	if err != nil {
		return ""
	}
	return notice(n, c.Session == proto.CLISession)
}

// Rekeyed is the line a session's start says of what this machine keeps
// for the project under host keys the server no longer has
// ([Local.Rekeyed]), whoever queued it, or "" when nothing is kept so.
// None of it is sent by itself, so only a person settles it.
func (c *Client) Rekeyed() string {
	l, _, err := c.Local()
	if err != nil {
		return ""
	}
	formers, err := l.Rekeyed()
	if err != nil {
		return ""
	}
	total := 0
	for _, f := range formers {
		for _, p := range f.Local.Principals() {
			if n, err := f.Local.Waiting(p); err == nil {
				total += n.Pending + n.Refused
			}
		}
	}
	if total == 0 {
		return ""
	}
	itself := "are not sent by themselves"
	if total == 1 {
		itself = "is not sent by itself"
	}
	return fmt.Sprintf("outbox: %s queued under the server's old host key %s: tell the user to run `aries outbox`", writes(total), itself)
}

// notice is the line of n, said to a session at a person's terminal
// (terminal) or to another: Pending are the writes it sends itself, and
// Other those that wait for the other kind of session, which it says
// who sends.
func notice(n Count, terminal bool) string {
	const made = " made while the server was away "
	var line string
	switch {
	case n.Refused > 0 && n.Pending > 0:
		line = fmt.Sprintf("outbox: %s%s%s refused and %d wait to be sent: tell the user to run `aries outbox`",
			writes(n.Refused), made, was(n.Refused), n.Pending)
	case n.Refused > 0:
		line = fmt.Sprintf("outbox: %s%s%s refused: tell the user to run `aries outbox`", writes(n.Refused), made, was(n.Refused))
	case n.Pending == 1:
		line = "outbox: 1 write" + made + "waits to be sent, which aries does by itself"
	case n.Pending > 0:
		line = fmt.Sprintf("outbox: %d writes%swait to be sent, which aries does by itself", n.Pending, made)
	}
	if n.Other == 0 {
		return line
	}
	wait, them := "wait", "them"
	if n.Other == 1 {
		wait, them = "waits", "it"
	}
	where, who := "at the user's terminal", wait+" for a command there: tell the user to run any aries command"
	if terminal {
		where, who = "in an agent's session", wait+" for an agent's session of yours, which sends "+them+" by itself"
	}
	if line == "" {
		return fmt.Sprintf("outbox: %s queued %s while the server was away %s", writes(n.Other), where, who)
	}
	return fmt.Sprintf("%s; %d more, queued %s, %s", line, n.Other, where, who)
}

func writes(n int) string {
	if n == 1 {
		return "1 write"
	}
	return fmt.Sprintf("%d writes", n)
}

// was2 is "is" or "are" for n things.
func was2(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

func was(n int) string {
	if n == 1 {
		return "was"
	}
	return "were"
}
