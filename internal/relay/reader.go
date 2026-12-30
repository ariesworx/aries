package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
	"github.com/ariesworx/aries/internal/proto"
)

// Source reads a project's log a page at a time: the op `events` on the
// project's connection.
type Source interface {
	Events(ctx context.Context, after int64, limit int) (proto.EventsResult, error)
}

// ErrCursorAhead is a log whose head is behind the reader's cursor under
// the same epoch: it went back without the restore renewing its epoch
// (event-export.md §4.1). The reader refuses to move until an operator
// renews the epoch or removes the cursor; it never skips or replays.
var ErrCursorAhead = errors.New("the log's head is behind the relay's cursor, under the same epoch")

// errNoEpoch is a page with no epoch: a server older than the op's
// release would have refused the op, so this is a server that is wrong.
var errNoEpoch = errors.New("the server's page of the log names no epoch")

// aheadEvery is how often a reader that refuses to move says so again.
const aheadEvery = 10 * time.Minute

// Reader delivers one project's log to an adapter, from its cursor.
// CatchUp is not to be called from two goroutines at once.
type Reader struct {
	project string
	source  string // the CloudEvents source
	page    int
	src     Source
	adapter Adapter
	cursors *Cursors
	metrics Metrics
	log     *slog.Logger
	// pace waits for the pages' limiter before each read; nil waits not.
	pace func(context.Context) error
	// publishTimeout bounds the adapter's taking a page; 0 bounds it not.
	publishTimeout time.Duration
	now            func() time.Time

	// ahead is when the reader last said it refuses to move, zero while
	// it moves.
	ahead time.Time
}

// ReaderConfig is what a Reader is made of.
type ReaderConfig struct {
	Project        string
	Source         string
	Page           int
	PublishTimeout time.Duration
	Src            Source
	Adapter        Adapter
	Cursors        *Cursors
	// Metrics and Logger may be nil; Pace may be nil.
	Metrics Metrics
	Logger  *slog.Logger
	Pace    func(context.Context) error
	// Now is the clock the refusal's log is paced by; nil is time.Now.
	Now func() time.Time
}

// NewReader makes a reader of rc.Project's log.
func NewReader(rc ReaderConfig) *Reader {
	m := rc.Metrics
	if m == nil {
		m = nopMetrics{}
	}
	log := rc.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	page := rc.Page
	if page <= 0 {
		page = DefaultPage
	}
	now := rc.Now
	if now == nil {
		now = time.Now
	}
	return &Reader{project: rc.Project, source: rc.Source, page: page, src: rc.Src, adapter: rc.Adapter, cursors: rc.Cursors,
		metrics: m, log: log, pace: rc.Pace, publishTimeout: rc.PublishTimeout, now: now}
}

// CatchUp delivers the log from the cursor to its head, a page at a
// time, moving the cursor after each page the adapter took. It returns
// nil at the head, ErrCursorAhead when it refuses to move, and the
// first failure otherwise, after which the cursor is the last page
// delivered: the next CatchUp resumes there.
func (r *Reader) CatchUp(ctx context.Context) error {
	cur, err := r.cursors.Load(r.project)
	if err != nil {
		return err
	}
	for {
		if r.pace != nil {
			if err := r.pace(ctx); err != nil {
				return err
			}
		}
		page, err := r.src.Events(ctx, cur.Seq, r.page)
		if err != nil {
			return &readError{op: OpEvents, err: err}
		}
		if page.Epoch == "" {
			return &readError{op: OpEvents, err: errNoEpoch}
		}
		switch {
		case cur.Epoch == "":
			// A log not read before: delivered from its first seq.
			cur.Epoch = page.Epoch
			if cur.Seq != 0 {
				cur.Seq = 0
				continue
			}
		case page.Epoch != cur.Epoch:
			// A restore renewed the epoch: the new log from its first seq,
			// under new ids; what the consumer makes of it is its own.
			r.metrics.EpochChanged(r.project)
			r.log.Warn("relay: the log's epoch is new, after a restore; its events are delivered again from the first", "event", EventEpochNew,
				"project", r.project, "epoch", page.Epoch, "was", cur.Epoch, "seq", cur.Seq)
			cur = Cursor{Epoch: page.Epoch}
			if err := r.cursors.Save(r.project, cur); err != nil {
				return err
			}
			continue
		}
		if page.Head < cur.Seq {
			r.refuseAhead(cur, page.Head)
			return ErrCursorAhead
		}
		r.moving()
		r.metrics.Lag(r.project, page.Head-cur.Seq)
		if len(page.Events) == 0 {
			return nil
		}
		r.metrics.Read(r.project, len(page.Events))
		msgs, last, err := r.messages(page)
		if err != nil {
			return err
		}
		if last <= cur.Seq {
			// A page that does not move is a server that is wrong; going
			// round would read it for ever.
			return &readError{op: OpEvents, err: fmt.Errorf("the server's page after seq %d ends at seq %d", cur.Seq, last)}
		}
		if err := r.publish(ctx, msgs); err != nil {
			r.metrics.PublishError(RouteLog)
			return &publishError{err: err}
		}
		r.metrics.Published(RouteLog, len(msgs))
		cur.Seq = last
		if err := r.cursors.Save(r.project, cur); err != nil {
			return err
		}
		r.metrics.Lag(r.project, max(page.Head-cur.Seq, 0))
		if cur.Seq >= page.Head {
			return nil
		}
	}
}

// publish hands msgs to the adapter, bounded by the publish timeout.
func (r *Reader) publish(ctx context.Context, msgs []Message) error {
	if r.publishTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.publishTimeout)
		defer cancel()
	}
	return r.adapter.Publish(ctx, msgs)
}

// refuseAhead counts and says that the reader refuses to move.
func (r *Reader) refuseAhead(cur Cursor, head int64) {
	r.metrics.CursorAhead(r.project, true)
	now := r.now()
	if !r.ahead.IsZero() && now.Sub(r.ahead) < aheadEvery {
		return
	}
	r.ahead = now
	r.log.Error("relay: the log's head is behind the relay's cursor under the same epoch; the relay delivers nothing of it until an operator acts",
		"event", EventCursorAhead, "project", r.project, "epoch", cur.Epoch, "seq", cur.Seq, "head", head,
		"fix", "if the project was restored from a dump, run `ariesd control new-epoch` on the server; otherwise remove the project's cursor to deliver its log from the first seq")
}

// moving clears what refuseAhead set.
func (r *Reader) moving() {
	if r.ahead.IsZero() {
		return
	}
	r.ahead = time.Time{}
	r.metrics.CursorAhead(r.project, false)
	r.log.Info("relay: the log moves again", "event", EventCursorMoves, "project", r.project)
}

// logCloudEvent is a log's event as a CloudEvent: the sink's log.event,
// so that a consumer sees one shape whichever route an event took. A
// stub, an event the relay's principal may not see whole, has no time.
type logCloudEvent struct {
	SpecVersion     string            `json:"specversion"`
	ID              string            `json:"id"`
	Source          string            `json:"source"`
	Type            string            `json:"type"`
	Subject         string            `json:"subject"`
	Time            string            `json:"time,omitempty"`
	DataContentType string            `json:"datacontenttype"`
	Data            eventbus.LogEvent `json:"data"`
}

// messages are page's events as the adapter takes them, and the last
// seq among them.
func (r *Reader) messages(page proto.EventsResult) ([]Message, int64, error) {
	msgs := make([]Message, 0, len(page.Events))
	var last int64
	for _, e := range page.Events {
		id := eventbus.LogEventID(r.project, page.Epoch, e.Seq)
		ce := logCloudEvent{SpecVersion: "1.0", ID: id, Source: r.source, Type: typePrefix + KindLogEvent, Subject: r.project,
			DataContentType: "application/json",
			Data: eventbus.LogEvent{Seq: e.Seq, Epoch: page.Epoch, Op: e.Op, TargetKind: e.TargetKind, Issue: e.Issue,
				Principal: e.Principal, Session: e.Session}}
		if e.At != nil {
			ce.Time = e.At.UTC().Format(time.RFC3339Nano)
		}
		b, err := json.Marshal(ce)
		if err != nil {
			return nil, 0, err
		}
		msgs = append(msgs, Message{ID: id, Project: r.project, Kind: KindLogEvent, Event: b})
		last = max(last, e.Seq)
	}
	return msgs, last, nil
}

// readError is a failure to read the log at op.
type readError struct {
	op  string
	err error
}

func (e *readError) Error() string { return e.err.Error() }
func (e *readError) Unwrap() error { return e.err }

// publishError is the adapter's failure.
type publishError struct{ err error }

func (e *publishError) Error() string { return "the adapter: " + e.err.Error() }
func (e *publishError) Unwrap() error { return e.err }
