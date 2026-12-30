package store

import (
	"context"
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
