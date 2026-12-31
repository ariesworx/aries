package relay

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// The headers of every message the NATS adapter publishes.
const (
	// headerMsgID is JetStream's: a stream drops a message whose id it
	// holds within its duplicate window.
	headerMsgID = "Nats-Msg-Id"
	// headerContentType names the message as a structured CloudEvent,
	// as CloudEvents' NATS binding has it.
	headerContentType = "Content-Type"
	contentTypeEvent  = "application/cloudevents+json"
)

// errNoStream is a PubAck that names no stream.
var errNoStream = errors.New("JetStream's acknowledgment names no stream")

// natsConn is what the adapter needs of a connection: core NATS or
// JetStream, behind the same two calls, so that its tests stand in for
// the server.
type natsConn interface {
	// publish returns nil only once every message is the server's: for
	// core NATS once the server answered a flush after them, for
	// JetStream once each has its PubAck.
	publish(ctx context.Context, msgs []*nats.Msg) error
	close(ctx context.Context) error
}

// NATS is the adapter that publishes each event to
// PREFIX.v1.PROJECT.KIND (event-export.md §4.3), with its id as
// Nats-Msg-Id, over core NATS or JetStream.
type NATS struct {
	prefix string
	conn   natsConn
}

// NewNATS connects to cfg's server. A server that is down is not an
// error: the connection keeps trying, and each publish fails until it
// is back, so the log reader holds its cursor and the receiver answers
// 503. timeout bounds a JetStream publish's wait for its stall and its
// acknowledgment, as limits.publish_timeout bounds a page.
func NewNATS(cfg *NATSConfig, version string, timeout time.Duration) (*NATS, error) {
	refused := new(atomic.Uint64)
	opts, err := natsOptions(cfg, version, refused)
	if err != nil {
		return nil, err
	}
	nc, err := nats.Connect(cfg.URL, opts...)
	if err != nil {
		return nil, fmt.Errorf("relay: connect to NATS at %s: %w", cfg.URL, err)
	}
	var conn natsConn = &coreConn{nc: nc, refused: refused}
	if cfg.JetStream {
		js, err := jetstream.New(nc, jetstream.WithPublishAsyncTimeout(timeout))
		if err != nil {
			nc.Close()
			return nil, fmt.Errorf("relay: JetStream: %w", err)
		}
		conn = &jsConn{nc: nc, js: js, stall: timeout}
	}
	return &NATS{prefix: cfg.SubjectPrefix, conn: conn}, nil
}

// natsOptions are the connection's options from cfg. refused counts the
// server's refusals of a publish, which core NATS reports only here.
func natsOptions(cfg *NATSConfig, version string, refused *atomic.Uint64) ([]nats.Option, error) {
	opts := []nats.Option{
		nats.Name("aries-relay/" + version),
		// Start while the server is down, and never give up on it.
		nats.RetryOnFailedConnect(true),
		nats.MaxReconnects(-1),
		// Buffer nothing while reconnecting: a publish then fails at once,
		// rather than seeming taken and being lost with the buffer.
		nats.ReconnectBufSize(-1),
		// The relay logs what fails through its publishes; nats.go's own
		// handler would print to standard error.
		nats.ErrorHandler(countRefused(refused)),
	}
	switch {
	case cfg.user != "":
		opts = append(opts, nats.UserInfo(cfg.user, cfg.password))
	case cfg.token != "":
		opts = append(opts, nats.Token(cfg.token))
	case cfg.CredsFile != "":
		opts = append(opts, nats.UserCredentials(cfg.CredsFile))
	case cfg.NKeyFile != "":
		o, err := nats.NkeyOptionFromSeed(cfg.NKeyFile)
		if err != nil {
			return nil, refuse("nats.nkey_file holds no NKey seed: %v", "write the user's seed (SU…) in the file, as nsc or nk makes it", err)
		}
		opts = append(opts, o)
	}
	if cfg.TLSCAFile != "" {
		opts = append(opts, nats.RootCAs(cfg.TLSCAFile))
	}
	if cfg.TLSCertFile != "" {
		opts = append(opts, nats.ClientCert(cfg.TLSCertFile, cfg.TLSKeyFile))
	}
	return opts, nil
}

// Publish publishes msgs in order and returns once the server took them
// all: a JetStream publish's PubAck for each, or core NATS's flush.
func (n *NATS) Publish(ctx context.Context, msgs []Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	out := make([]*nats.Msg, 0, len(msgs))
	for _, m := range msgs {
		subj, err := n.subject(m)
		if err != nil {
			return err
		}
		h := nats.Header{}
		h.Set(headerMsgID, m.ID)
		h.Set(headerContentType, contentTypeEvent)
		out = append(out, &nats.Msg{Subject: subj, Header: h, Data: m.Event})
	}
	return n.conn.publish(ctx, out)
}

// Close sends what is left and closes the connection, within ctx.
func (n *NATS) Close(ctx context.Context) error { return n.conn.close(ctx) }

// subject is m's subject: PREFIX.v1.PROJECT.KIND, the project sanitized
// and the kind one of the fixed list, so a subject has five tokens.
func (n *NATS) subject(m Message) (string, error) {
	if !slices.Contains(kinds, m.Kind) {
		return "", fmt.Errorf("relay: an event of kind %q has no subject", m.Kind)
	}
	p := sanitizeToken(m.Project)
	if p == "" {
		return "", fmt.Errorf("relay: an event names no project")
	}
	return n.prefix + ".v1." + p + "." + m.Kind, nil
}

// sanitizeToken keeps of s what a subject's token may hold here:
// letters, digits, _ and -.
func sanitizeToken(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			return r
		}
		return -1
	}, s)
}

// countRefused is the connection's error handler: it counts the
// server's refusals of a publish (a permissions violation, which leaves
// the connection up) and drops the rest, which a publish's own error or
// the reconnect count reports.
func countRefused(refused *atomic.Uint64) nats.ErrHandler {
	return func(_ *nats.Conn, _ *nats.Subscription, err error) {
		if errors.Is(err, nats.ErrPermissionViolation) {
			refused.Add(1)
		}
	}
}

// coreClient is what coreConn needs of a *nats.Conn.
type coreClient interface {
	PublishMsg(*nats.Msg) error
	FlushWithContext(context.Context) error
	Stats() nats.Statistics
	IsConnected() bool
	Close()
}

// coreConn publishes over core NATS: in order, then a flush, whose
// answer says the server read every message before it. "Taken" is read
// by the server, not delivered to a subscriber: nothing is stored by
// it, and a JetStream stream on the subjects stores what it captures.
type coreConn struct {
	nc      coreClient
	refused *atomic.Uint64
}

// publish fails the page if the connection reconnected, or the server
// refused a publish, between its first publish and the flush's answer.
// A reconnect drops what the old connection had buffered, while the
// flush's PING goes out on the new one and is answered, so the flush's
// answer alone would take a page the server never read.
func (c *coreConn) publish(ctx context.Context, msgs []*nats.Msg) error {
	reconnects, refused := c.nc.Stats().Reconnects, c.refused.Load()
	for _, m := range msgs {
		if err := c.nc.PublishMsg(m); err != nil {
			return fmt.Errorf("NATS: %w", err)
		}
	}
	if !c.nc.IsConnected() {
		return fmt.Errorf("NATS: %w: the connection is not connected", nats.ErrConnectionReconnecting)
	}
	if err := c.nc.FlushWithContext(ctx); err != nil {
		return fmt.Errorf("NATS: %w", err)
	}
	if c.nc.Stats().Reconnects != reconnects {
		return errors.New("NATS: the connection reconnected during the page, which may have lost what it held")
	}
	if c.refused.Load() != refused {
		return errors.New("NATS: the server refused a publish during the page (a permissions violation): give the relay's NATS user publish on the subjects")
	}
	return nil
}

func (c *coreConn) close(ctx context.Context) error {
	defer c.nc.Close()
	if !c.nc.IsConnected() {
		return nil
	}
	if err := c.nc.FlushWithContext(ctx); err != nil {
		return fmt.Errorf("NATS: %w", err)
	}
	return nil
}

// jsConn publishes with JetStream: every message at once, in order,
// then each one's PubAck awaited.
type jsConn struct {
	nc    *nats.Conn
	js    jetstream.JetStream
	stall time.Duration
}

func (c *jsConn) publish(ctx context.Context, msgs []*nats.Msg) error {
	acks := make([]pubAck, 0, len(msgs))
	for _, m := range msgs {
		f, err := c.js.PublishMsgAsync(m, jetstream.WithMsgID(m.Header.Get(headerMsgID)), jetstream.WithStallWait(c.stall))
		if err != nil {
			return fmt.Errorf("JetStream: %w", err)
		}
		acks = append(acks, f)
	}
	return awaitAcks(ctx, acks)
}

func (c *jsConn) close(ctx context.Context) error {
	defer c.nc.Close()
	select {
	case <-c.js.PublishAsyncComplete():
		return nil
	case <-ctx.Done():
		return fmt.Errorf("JetStream: %d publishes not acknowledged: %w", c.js.PublishAsyncPending(), ctx.Err())
	}
}

// pubAck is what awaitAcks reads of a jetstream.PubAckFuture.
type pubAck interface {
	Ok() <-chan *jetstream.PubAck
	Err() <-chan error
}

// awaitAcks waits for every future's PubAck, and returns the first
// failure: an error, an acknowledgment naming no stream, or ctx's end.
// A duplicate's acknowledgment is a success: the stream holds it.
func awaitAcks(ctx context.Context, acks []pubAck) error {
	for i, f := range acks {
		select {
		case a := <-f.Ok():
			if a == nil || a.Stream == "" {
				return fmt.Errorf("JetStream: message %d of %d: %w", i+1, len(acks), errNoStream)
			}
		case err := <-f.Err():
			return fmt.Errorf("JetStream: message %d of %d: %w", i+1, len(acks), err)
		case <-ctx.Done():
			return fmt.Errorf("JetStream: %d of %d messages acknowledged: %w", i, len(acks), ctx.Err())
		}
	}
	return nil
}
