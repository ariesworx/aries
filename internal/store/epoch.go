package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// epochSetting is the log's epoch's row in settings (migration 0013).
const epochSetting = "log_epoch"

// Epoch returns the log's epoch (docs/design/event-export.md §4.1): a
// random id of 32 lowercase hex digits, written when the schema was made
// and again by `ariesd control new-epoch` after a restore, so that
// project, epoch and seq name an event for good.
func (s *Store) Epoch(ctx context.Context) (string, error) {
	return readEpoch(ctx, s.r)
}

// LogTarget is the target of log.epoch events, which no issue id can
// be.
const LogTarget = "log"

// EpochChange is what [Store.NewEpoch] did: the epoch it replaced and
// the one it wrote.
type EpochChange struct {
	Previous string
	Epoch    string
}

// NewEpoch gives the log a new epoch, recording log.epoch. It is
// `ariesd control new-epoch`'s, after a restore: the restored log then
// numbers its next events with seqs a reader may already have seen, and
// a new epoch tells it that this is a new log.
func (s *Store) NewEpoch(ctx context.Context, actor Actor) (EpochChange, error) {
	var out EpochChange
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
		out = EpochChange{Previous: old, Epoch: e}
		return w.event(ctx, OpLogEpoch, LogTarget, map[string]any{"epoch": old}, map[string]any{"epoch": e})
	})
	if err != nil {
		return EpochChange{}, fmt.Errorf("new epoch: %w", err)
	}
	return out, nil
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
