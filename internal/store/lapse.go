package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// Lapses. When a claim's lease runs out, its holder is told (ReapClaims,
// takeClaim), and the session that next starts the issue would hear
// nothing: it might start a fresh branch beside pushed work. LastLapse
// tells start and show, read from the event log and the issue's
// comments and paths when asked, and stored nowhere.
//
// The last claim to end ended by lapsing when the newest of the issue's
// claim.take, claim.expire and claim.release events, passing over one
// claim.take that took a free issue (the claim held now, or since ended
// unrecorded), is the reaper's claim.expire, or a claim.take that
// replaced a claim whose lease had run out. A claim.release (a releasing
// handoff, a close or finish, an import, a lost access) or a takeover of
// a live claim is no lapse, and neither is anything older than two
// claims ago. It is told only while no handoff was made since the lapsed
// claim was taken: a handoff by its holder before or after the lease ran
// out, or by a later claim, says where the work stands.

// Lapse is an issue's last claim that lapsed with no handoff since, as
// proto.Lapse.
type Lapse struct {
	// Holder held it under Epoch until At, when its lease ran out.
	Holder Actor
	Epoch  int64
	At     time.Time
	// Paths are the issue's commit paths, most recently recorded first,
	// at most proto.MaxLapsePaths; PathsMore counts the rest.
	Paths     []string
	PathsMore int
}

// LastLapse returns the issue's last claim when it lapsed and no handoff
// followed, or nil. An issue that does not exist has none.
func (s *Store) LastLapse(ctx context.Context, id IssueID) (*Lapse, error) {
	if err := id.Validate(); err != nil {
		return nil, err
	}
	q, end, err := s.beginRead(ctx)
	if err != nil {
		return nil, fmt.Errorf("lapse of %s: %w", id, err)
	}
	defer end()
	return lastLapse(ctx, q, id)
}

// lastLapse is LastLapse on q.
func lastLapse(ctx context.Context, q querier, id IssueID) (*Lapse, error) {
	l, endSeq, err := lapsedClaim(ctx, q, id)
	if err != nil || l == nil {
		return nil, err
	}
	// The lapsed claim's take is the issue's last claim.take before the
	// event that ended it; a log with none counts every handoff.
	var since sql.NullTime
	err = q.QueryRowContext(ctx, `SELECT at FROM events WHERE target = $1 AND op = $2 AND seq < $3
  ORDER BY seq DESC LIMIT 1`, string(id), string(OpClaimTake), endSeq).Scan(&since)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("lapse of %s: %w", id, err)
	}
	var handed bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM comments
  WHERE issue_id = $1 AND kind = $2 AND created_at >= $3)`,
		string(id), string(CommentHandoff), since.Time).Scan(&handed); err != nil {
		return nil, fmt.Errorf("lapse of %s: %w", id, err)
	}
	if handed {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT path FROM issue_paths WHERE issue_id = $1 AND source = $2
  ORDER BY last_at DESC, path LIMIT $3`, string(id), string(PathCommit), proto.MaxLapsePaths)
	if err != nil {
		return nil, fmt.Errorf("lapse of %s: %w", id, err)
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("lapse of %s: %w", id, err)
		}
		l.Paths = append(l.Paths, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("lapse of %s: %w", id, err)
	}
	if len(l.Paths) == proto.MaxLapsePaths {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM issue_paths WHERE issue_id = $1 AND source = $2`,
			string(id), string(PathCommit)).Scan(&n); err != nil {
			return nil, fmt.Errorf("lapse of %s: %w", id, err)
		}
		l.PathsMore = n - len(l.Paths)
	}
	return l, nil
}

// lapsedClaim finds the issue's last claim to end when it ended by
// lapsing, and the seq of the event that ended it; nil when it ended
// otherwise, or no claim ended.
func lapsedClaim(ctx context.Context, q querier, id IssueID) (*Lapse, int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT seq, at, op, before_state FROM events
  WHERE target = $1 AND op IN ($2, $3, $4) ORDER BY seq DESC LIMIT 2`,
		string(id), string(OpClaimTake), string(OpClaimExpire), string(OpClaimRelease))
	if err != nil {
		return nil, 0, fmt.Errorf("claims of %s: %w", id, err)
	}
	type event struct {
		seq    int64
		at     time.Time
		op     Op
		before []byte
	}
	var evs []event
	for rows.Next() {
		var e event
		var op string
		if err := rows.Scan(&e.seq, &e.at, &op, &e.before); err != nil {
			_ = rows.Close()
			return nil, 0, fmt.Errorf("claims of %s: %w", id, err)
		}
		e.op, e.at = Op(op), e.at.UTC()
		evs = append(evs, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, 0, fmt.Errorf("claims of %s: %w", id, err)
	}
	for i, e := range evs {
		var b struct {
			Holder    Actor     `json:"holder"`
			Epoch     int64     `json:"epoch"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		if len(e.before) > 0 {
			if err := json.Unmarshal(e.before, &b); err != nil {
				return nil, 0, fmt.Errorf("claims of %s: event %d: %w", id, e.seq, err)
			}
		}
		lapse := &Lapse{Holder: b.Holder, Epoch: b.Epoch, At: b.ExpiresAt.UTC()}
		switch {
		case e.op == OpClaimExpire:
			return lapse, e.seq, nil
		case e.op != OpClaimTake:
			return nil, 0, nil // a release
		case b.Holder.Principal == "":
			// A take of a free issue: the claim before it ended earlier,
			// unless this one too is older than the newest claim.
			if i == 0 {
				continue
			}
			return nil, 0, nil
		case b.ExpiresAt.After(e.at):
			return nil, 0, nil // a takeover of a live claim
		default:
			return lapse, e.seq, nil
		}
	}
	return nil, 0, nil
}
