package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// epochSetting is the log's epoch's row in settings (migration 0013).
const epochSetting = "log_epoch"

// LogEpoch returns the log's epoch (docs/design/event-export.md §4.1): a
// random id of 32 lowercase hex digits, written when the schema was made
// and again by `ariesd control new-epoch` after a restore, so that
// project, epoch and seq name an event for good.
func (s *Store) LogEpoch(ctx context.Context) (string, error) {
	return readEpoch(ctx, s.r)
}

// LogTarget is the target of log.epoch events, which no issue id can
// be.
const LogTarget = "log"

// LogEpochChange is what [Store.NewLogEpoch] did: the epoch it replaced and
// the one it wrote.
type LogEpochChange struct {
	Previous string
	Epoch    string
}

// NewLogEpoch gives the log a new epoch, recording log.epoch. It is
// `ariesd control new-epoch`'s, after a restore: the restored log then
// numbers its next events with seqs a reader may already have seen, and
// a new epoch tells it that this is a new log.
func (s *Store) NewLogEpoch(ctx context.Context, actor Actor) (LogEpochChange, error) {
	var out LogEpochChange
	err := s.write(ctx, actor, func(w *wtx) error {
		old, err := readEpoch(ctx, w.tx)
		if err != nil {
			return err
		}
		// A rerun makes another, which is as good: none was seen.
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return fmt.Errorf("make the log's epoch: %w", err)
		}
		e := hex.EncodeToString(b)
		v, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, err := w.exec(ctx, `UPDATE settings SET value = $1, source = 'new-epoch', updated_at = $2, rev = rev + 1 WHERE name = $3`,
			v, w.now, epochSetting); err != nil {
			return fmt.Errorf("write the log's epoch: %w", err)
		}
		out = LogEpochChange{Previous: old, Epoch: e}
		w.newEpoch = e
		return w.event(ctx, OpLogEpoch, LogTarget, map[string]any{"epoch": old}, map[string]any{"epoch": e})
	})
	if err != nil {
		return LogEpochChange{}, fmt.Errorf("new epoch: %w", err)
	}
	return out, nil
}

// LogPage is one page of the log as the op events serves it: the events
// after a seq, the log's epoch and its head, its last seq.
type LogPage struct {
	Events []Event
	Epoch  string
	Head   int64
}

// LogPage reads the events after seq after, as [Store.Events] does (limit
// 0 takes 100, and it is capped at 1,000), with the log's epoch and head,
// all in one read, so that the head is never behind the page.
func (s *Store) LogPage(ctx context.Context, after int64, limit int) (LogPage, error) {
	tx, err := s.r.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return LogPage{}, fmt.Errorf("events: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // read-only: nothing to keep
	var p LogPage
	if p.Epoch, err = readEpoch(ctx, tx); err != nil {
		return LogPage{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&p.Head); err != nil {
		return LogPage{}, fmt.Errorf("events: %w", err)
	}
	if p.Events, err = queryEvents(ctx, tx, s.names, eventsAfter, after, clampLimit(limit, 100, 1000)); err != nil {
		return LogPage{}, err
	}
	return p, nil
}

// epochOf sets the epoch the observer is told with w's events: the one
// NewLogEpoch wrote in w, else the store's, read once in w's transaction and
// kept. A schema with no epoch, which only an old one before migration
// 0013 is, is told none, and is not read again.
//
// NewLogEpoch's write forgets the kept one here, while it still holds the
// writer: a write that follows it, before or after its commit is told,
// or after a commit whose outcome was never found, reads the epoch again.
// Keeping the new one only once the commit is told would leave a window,
// between the writer's release and the telling, in which the next write
// is told the old one.
func (s *Store) epochOf(ctx context.Context, w *wtx) error {
	if w.newEpoch != "" {
		w.epoch = w.newEpoch
		s.logEpoch.Store(nil)
		return nil
	}
	if e := s.logEpoch.Load(); e != nil {
		w.epoch = *e
		return nil
	}
	e, err := readEpoch(ctx, w.tx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		e = ""
	case err != nil:
		return err
	}
	// Kept as read; a write that reads it beside this one keeps the same.
	s.logEpoch.CompareAndSwap(nil, &e)
	w.epoch = e
	return nil
}

func readEpoch(ctx context.Context, q querier) (string, error) {
	var value []byte
	if err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE name = $1`, epochSetting).Scan(&value); err != nil {
		return "", fmt.Errorf("read the log's epoch: %w", err)
	}
	var e string
	if err := json.Unmarshal(value, &e); err != nil {
		return "", fmt.Errorf("read the log's epoch: %w", err)
	}
	return e, nil
}
