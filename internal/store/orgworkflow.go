package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ariesworx/aries/internal/proto"
)

// The server workflow is the floor (design §21.9). It is the settings
// row named workflow at the server scope key, the same key organization
// memory uses. An org admin or a server admin sets it, a person, from
// the session cli. A project may add to it and may not drop a required
// line; that check is proto.Floor, applied by the server when a project
// document is set. Create does not yet merge the two documents.

// SetServerWorkflow applies w as the server workflow and returns its rev
// and whether it changed. expected, when not 0, is the rev the caller
// read. A document equal to the one in force writes nothing.
func (c *Control) SetServerWorkflow(ctx context.Context, actor Actor, w proto.Workflow, expected int64) (int64, bool, error) {
	if expected < 0 {
		return 0, false, fmt.Errorf("%w: expected rev %d", ErrInvalid, expected)
	}
	doc, err := c.s.checkWorkflow(w)
	if err != nil {
		return 0, false, err
	}
	var (
		rev     int64
		changed bool
	)
	err = c.write(ctx, actor, func(tx *cwtx) error {
		changed = false
		if err := tx.allowOrg(ctx, OpWorkflowSet, OrgWrite); err != nil {
			return err
		}
		cur, curRev, err := readServerWorkflow(ctx, tx.tx)
		if err != nil {
			return err
		}
		if expected != 0 && expected != curRev {
			return fmt.Errorf("the server workflow is at rev %d, not %d: %w", curRev, expected, ErrConflict)
		}
		value, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		if cur != nil {
			if was, err := json.Marshal(cur); err == nil && bytes.Equal(was, value) {
				rev = curRev
				return nil
			}
		}
		rev, changed = curRev+1, true
		scope := ServerScope()
		if cur == nil {
			_, err = tx.exec(ctx, `INSERT INTO settings (scope_kind, scope_id, name, value, source, updated_at, rev)
  VALUES ($1, $2, $3, $4, 'workflow.set', $5, 1)`, scope.Kind, scope.ID, workflowSetting, value, tx.now)
		} else {
			var n int64
			n, err = tx.exec(ctx, `UPDATE settings SET value = $1, updated_at = $2, rev = rev + 1
  WHERE scope_kind = $3 AND scope_id = $4 AND name = $5 AND rev = $6`,
				value, tx.now, scope.Kind, scope.ID, workflowSetting, curRev)
			if err == nil && n != 1 {
				err = fmt.Errorf("the server workflow changed during the set: %w", ErrConflict)
			}
		}
		if err != nil {
			return fmt.Errorf("set the server workflow: %w", err)
		}
		var before any
		if cur != nil {
			before = map[string]any{"rev": curRev, "workflow": cur}
		}
		return tx.event(ctx, OpWorkflowSet, WorkflowTarget, before, map[string]any{"rev": rev, "workflow": doc})
	})
	if err != nil {
		return 0, false, err
	}
	return rev, changed, nil
}

// ServerWorkflow reads the server workflow. Rev 0 and a nil document
// mean none has been set. It does not apply the audience: the floor is
// every project's.
func (c *Control) ServerWorkflow(ctx context.Context) (WorkflowSetting, error) {
	tx, end, err := c.s.beginRead(ctx)
	if err != nil {
		return WorkflowSetting{}, fmt.Errorf("server workflow: %w", err)
	}
	defer end()
	w, rev, err := readServerWorkflow(ctx, tx)
	if err != nil || w == nil {
		return WorkflowSetting{}, err
	}
	return WorkflowSetting{Rev: rev, Workflow: w}, nil
}

func readServerWorkflow(ctx context.Context, q querier) (*proto.Workflow, int64, error) {
	scope := ServerScope()
	var (
		value []byte
		rev   int64
	)
	err := q.QueryRowContext(ctx, `SELECT value, rev FROM settings
  WHERE scope_kind = $1 AND scope_id = $2 AND name = $3`, scope.Kind, scope.ID, workflowSetting).Scan(&value, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("read the server workflow: %w", err)
	}
	var w proto.Workflow
	if err := json.Unmarshal(value, &w); err != nil {
		return nil, 0, fmt.Errorf("read the server workflow: %w", err)
	}
	return &w, rev, nil
}
