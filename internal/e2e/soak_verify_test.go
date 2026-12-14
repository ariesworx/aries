package e2e

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/ariesworx/aries/internal/mcpserver"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// querier is a *sql.Tx or *sql.DB.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// scan runs query and calls row for each result row.
func scan(ctx context.Context, q querier, query string, args []any, row func(*sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", query, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := row(rows); err != nil {
			return fmt.Errorf("%s: %w", query, err)
		}
	}
	return rows.Err()
}

// names is the world's control store as the store.Names its projects'
// logs are kept by, or nil in a world of one project.
func (w *world) names() store.Names {
	ctl := w.control()
	if ctl == nil {
		return nil // not a nil store.Names holding a nil *store.Control
	}
	return ctl
}

// stateHandle is a string of a state that is exactly a handle.
var stateHandle = regexp.MustCompile(`"(u:[0-9a-f]{16})"`)

// shownState is a state as the server reads it: each handle in it is
// its principal's name again (exit criterion I4).
func shownState(nm store.Names, b []byte) []byte {
	if nm == nil || len(b) == 0 {
		return b
	}
	return stateHandle.ReplaceAllFunc(b, func(q []byte) []byte {
		if name, ok := nm.HandleName(string(q[1 : len(q)-1])); ok {
			return []byte(`"` + name + `"`)
		}
		return q
	})
}

// readEvents reads the events after seq.
//
// The log keeps a principal's handle (exit criterion I4); nm, the
// world's control store, gives the name back, as the server does. A
// world of one project, which keeps names, passes nil.
func readEvents(ctx context.Context, q querier, nm store.Names, after int64) ([]sevent, error) {
	var out []sevent
	err := scan(ctx, q, `SELECT seq, at, principal, session, op, target, before_state, after_state, COALESCE(idem_key, '')
  FROM events WHERE seq > $1 ORDER BY seq`, []any{after}, func(rows *sql.Rows) error {
		var e sevent
		var before, after []byte
		if err := rows.Scan(&e.seq, &e.at, &e.actor.principal, &e.actor.session, &e.op, &e.target, &before, &after, &e.idem); err != nil {
			return err
		}
		e.at = e.at.UTC()
		if nm != nil && store.ValidHandle(e.actor.principal) {
			if name, ok := nm.HandleName(e.actor.principal); ok {
				e.actor.principal = name
			}
		}
		e.before, e.after = shownState(nm, before), shownState(nm, after)
		out = append(out, e)
		return nil
	})
	return out, err
}

// tIssue is an issues row, as far as the replay rebuilds it.
type tIssue struct {
	title, status, typ, assignee, parent, closeReason string
	priority                                          int
	rev                                               int64
}

// tables are the rows the replay is compared with, from one snapshot.
type tables struct {
	issues map[string]tIssue
	labels map[string]map[string]bool
	deps   map[depKey]bool
	claims map[string]rClaim
	agents map[string]int // registry rows by principal
	unread map[string]int // unread inbox items by principal
	paths  map[string]int // path rows by issue
	// locks is each lock's holds, by epoch, then its places, in order, as
	// compareLocks spells them.
	locks map[string]string
}

func readTables(ctx context.Context, q querier) (tables, error) {
	tb := tables{issues: map[string]tIssue{}, labels: map[string]map[string]bool{}, deps: map[depKey]bool{},
		claims: map[string]rClaim{}, agents: map[string]int{}, unread: map[string]int{}, paths: map[string]int{}, locks: map[string]string{}}
	lockPart := func(name, part string) {
		if tb.locks[name] != "" {
			part = " " + part
		}
		tb.locks[name] += part
	}
	reads := []struct {
		query string
		row   func(*sql.Rows) error
	}{
		{`SELECT id, title, status, priority, type, COALESCE(assignee, ''), COALESCE(parent_id, ''), COALESCE(close_reason, ''), rev FROM issues`,
			func(rows *sql.Rows) error {
				var id string
				var is tIssue
				err := rows.Scan(&id, &is.title, &is.status, &is.priority, &is.typ, &is.assignee, &is.parent, &is.closeReason, &is.rev)
				tb.issues[id] = is
				return err
			}},
		{`SELECT issue_id, label FROM labels`, func(rows *sql.Rows) error {
			var id, l string
			err := rows.Scan(&id, &l)
			if tb.labels[id] == nil {
				tb.labels[id] = map[string]bool{}
			}
			tb.labels[id][l] = true
			return err
		}},
		{`SELECT from_id, to_id, type FROM deps`, func(rows *sql.Rows) error {
			var k depKey
			err := rows.Scan(&k.from, &k.to, &k.typ)
			tb.deps[k] = true
			return err
		}},
		{`SELECT issue_id, COALESCE(principal, ''), COALESCE(session, ''), epoch FROM claims`, func(rows *sql.Rows) error {
			var id string
			var c rClaim
			err := rows.Scan(&id, &c.holder.principal, &c.holder.session, &c.epoch)
			tb.claims[id] = c
			return err
		}},
		{`SELECT principal, COUNT(*) FROM agents GROUP BY principal`, func(rows *sql.Rows) error {
			var p string
			var n int
			err := rows.Scan(&p, &n)
			tb.agents[p] = n
			return err
		}},
		{`SELECT i.to_principal, COUNT(*) FROM inbox i WHERE i.read_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM inbox_acks a WHERE a.inbox_id = i.id) GROUP BY i.to_principal`, func(rows *sql.Rows) error {
			var p string
			var n int
			err := rows.Scan(&p, &n)
			tb.unread[p] = n
			return err
		}},
		{`SELECT issue_id, COUNT(*) FROM issue_paths GROUP BY issue_id`, func(rows *sql.Rows) error {
			var id string
			var n int
			err := rows.Scan(&id, &n)
			tb.paths[id] = n
			return err
		}},
		// Holds before places, each lock's in order.
		{`SELECT name, epoch, principal, session FROM lock_holders ORDER BY name, epoch`, func(rows *sql.Rows) error {
			var name string
			var epoch int64
			var k sessKey
			err := rows.Scan(&name, &epoch, &k.principal, &k.session)
			lockPart(name, fmt.Sprintf("%d:%s", epoch, k))
			return err
		}},
		{`SELECT name, principal, session FROM lock_waiters ORDER BY name, seq`, func(rows *sql.Rows) error {
			var name string
			var k sessKey
			err := rows.Scan(&name, &k.principal, &k.session)
			lockPart(name, "w:"+k.String())
			return err
		}},
	}
	for _, rd := range reads {
		if err := scan(ctx, q, rd.query, nil, rd.row); err != nil {
			return tables{}, err
		}
	}
	return tb, nil
}

// snapshot compares every project's event log with its tables, each in
// a snapshot of its own, and then the control store's: last, so that the
// control log read holds every change a project's event answered to.
func (s *soak) snapshot() error {
	var errs []error
	for _, p := range s.projs {
		errs = append(errs, s.snapshotOf(p))
	}
	errs = append(errs, s.snapshotControl())
	if err := errors.Join(errs...); err != nil {
		return err
	}
	s.stats.snapshots.Add(1)
	return nil
}

// snapshotOf reads p's events since the last snapshot and its tables in
// one read-only transaction, replays the events and compares.
func (s *soak) snapshotOf(p *sproj) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	r := p.rep
	r.mu.Lock()
	defer r.mu.Unlock()
	evs, err := readEvents(ctx, tx, s.w.names(), r.seq)
	if err != nil {
		return err
	}
	r.feed(evs)
	r.flush()
	tb, err := readTables(ctx, tx)
	if err != nil {
		return err
	}
	r.compare(tb)
	r.compareLocks(tb)
	s.checkCaps(tb)
	r.openCount = 0
	for _, is := range r.issues {
		if is.status != "closed" {
			r.openCount++
		}
	}
	return nil
}

// compare checks the replayed state against the tables.
func (r *replay) compare(tb tables) {
	for id, is := range r.issues {
		t, ok := tb.issues[id]
		if !ok {
			r.fail(id, "issue %s is in the event log but not in the issues table", id)
			continue
		}
		want := tIssue{title: is.title, status: is.status, typ: is.typ, assignee: is.assignee, parent: is.parent,
			closeReason: is.closeReason, priority: is.priority, rev: is.rev}
		if t != want {
			r.fail(id, "issue %s: the table has %+v, the event log rebuilds %+v", id, t, want)
		}
		if !maps.Equal(is.labels, tb.labels[id]) {
			r.fail(id, "issue %s: labels %v in the table, %v from the event log", id, slices.Sorted(maps.Keys(tb.labels[id])), slices.Sorted(maps.Keys(is.labels)))
		}
	}
	for id := range tb.issues {
		if _, ok := r.issues[id]; !ok {
			r.fail(id, "issue %s is in the issues table, but no event created it", id)
		}
	}
	for k := range tb.deps {
		if !r.deps[k] {
			r.fail(k.from, "edge %v is in the deps table but not in the event log", k)
		}
	}
	for k := range r.deps {
		if !tb.deps[k] {
			r.fail(k.from, "edge %v is in the event log but not in the deps table", k)
		}
	}
	for id, c := range r.claims {
		t := tb.claims[id]
		if c.epoch == 0 && t.epoch == 0 {
			continue
		}
		switch {
		case t.epoch != c.epoch:
			r.fail(id, "claim on %s: epoch %d in the table, %d from the event log", id, t.epoch, c.epoch)
		case t.holder == c.holder:
		default:
			r.fail(id, "claim on %s: held by %q in the table, by %q from the event log", id, t.holder, c.holder)
		}
	}
	for id, t := range tb.claims {
		if _, ok := r.claims[id]; !ok && t.epoch > 0 {
			r.fail(id, "claim on %s (epoch %d) is in the table, but no event took it", id, t.epoch)
		}
	}
}

// checkCaps checks that no row count a principal can grow passed its
// limit (rule 18).
func (s *soak) checkCaps(tb tables) {
	l := s.cfg.limits
	for id, ls := range tb.labels {
		if len(ls) > l.Labels {
			s.mon.fail(id, "issue %s has %d labels, past the limit of %d", id, len(ls), l.Labels)
		}
	}
	out := map[string]int{}
	for k := range tb.deps {
		out[k.from]++
	}
	for id, n := range out {
		if n > l.Deps {
			s.mon.fail(id, "issue %s has %d edges out, past the limit of %d", id, n, l.Deps)
		}
	}
	for p, n := range tb.agents {
		if n > l.Sessions {
			s.mon.fail("", "%s has %d registry rows, past the limit of %d", p, n, l.Sessions)
		}
	}
	for p, n := range tb.unread {
		if n > l.InboxUnread {
			s.mon.fail("", "%s has %d unread inbox items, past the limit of %d", p, n, l.InboxUnread)
		}
	}
	for id, n := range tb.paths {
		if n > l.Paths {
			s.mon.fail(id, "issue %s has %d paths, past the limit of %d", id, n, l.Paths)
		}
	}
}

// awaitReaped waits for every lease in p to lapse and the reaper to end
// it.
func (s *soak) awaitReaped(p *sproj) {
	deadline := time.Now().Add(s.clock.real(15*time.Minute) + 30*time.Second)
	for {
		var held []string
		err := scan(context.Background(), p.db, `SELECT issue_id FROM claims WHERE principal IS NOT NULL`, nil,
			func(rows *sql.Rows) error {
				var id string
				held = append(held, id)
				return rows.Scan(&held[len(held)-1])
			})
		if err != nil {
			s.t.Errorf("read claims: %v", err)
			return
		}
		if len(held) == 0 {
			return
		}
		if time.Now().After(deadline) {
			for _, id := range held {
				s.mon.fail(id, "%s is still claimed after every lease ran out: the reaper did not end it", id)
			}
			return
		}
		pause(context.Background(), 50*time.Millisecond)
	}
}

// checkWindow, before a session closes its connection on purpose, waits
// for every inbox item and issue event committed so far that its watch is
// owed.
func (s *soak) checkWindow(ss *session, ln *line, c *mcpserver.RepoConn) {
	top, err := topIDs(context.Background(), ss.p.db)
	if err != nil {
		s.t.Errorf("read inbox: %v", err)
		return
	}
	s.awaitWindow(ss, ln, c, top)
}

// topIDs returns the highest inbox id and event seq, 0 for none: the
// maxima are read as they are, and the NULL of an empty table taken as 0.
func topIDs(ctx context.Context, q querier) (bound, error) {
	var item, seq sql.NullInt64
	err := scan(ctx, q, `SELECT (SELECT MAX(id) FROM inbox), (SELECT MAX(seq) FROM events)`, nil,
		func(rows *sql.Rows) error { return rows.Scan(&item, &seq) })
	return bound{item: item.Int64, seq: seq.Int64}, err
}

// bound is how far a check of a window reaches: inbox items up to id
// item, events up to seq; zero reaches everything.
type bound struct{ item, seq int64 }

// awaitWindow waits until every inbox item for ss committed after ln's
// window began, and every issue event if the watch asked for events, up
// to upTo, has been pushed to it: unless the window was resynced, or its
// connection broke, which ends what it is owed. Pushed events are owed in
// any order, so they are compared as a set.
func (s *soak) awaitWindow(ss *session, ln *line, c *mcpserver.RepoConn, upTo bound) {
	w := ln.live()
	if w == nil {
		return
	}
	ctx := context.Background()
	query := `SELECT id FROM inbox WHERE to_principal = $1 AND (to_session IS NULL OR to_session = $2) AND at > $3`
	args := []any{ss.key.principal, ss.key.session, w.start}
	if upTo.item > 0 {
		query += ` AND id <= $4`
		args = append(args, upTo.item)
	}
	var owed []int64
	err := scan(ctx, ss.p.db, query, args, func(rows *sql.Rows) error {
		var id int64
		owed = append(owed, id)
		return rows.Scan(&owed[len(owed)-1])
	})
	if err != nil {
		s.t.Errorf("read inbox: %v", err)
		return
	}
	var owedEvents []int64
	if w.events {
		query, args := `SELECT seq, target FROM events WHERE at > $1`, []any{w.start}
		if upTo.seq > 0 {
			query += ` AND seq <= $2`
			args = append(args, upTo.seq)
		}
		err := scan(ctx, ss.p.db, query, args, func(rows *sql.Rows) error {
			var seq int64
			var target string
			if err := rows.Scan(&seq, &target); err != nil {
				return err
			}
			if store.IssueID(target).Validate() == nil { // only issue events are pushed
				owedEvents = append(owedEvents, seq)
			}
			return nil
		})
		if err != nil {
			s.t.Errorf("read events: %v", err)
			return
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		missing, resync := ss.inbox.delivered(w, owed)
		missingEvents, _ := ss.inbox.eventsDelivered(w, owedEvents)
		switch {
		case resync:
			s.stats.windowsResynced.Add(1)
			return
		case len(missing) == 0 && len(missingEvents) == 0:
			s.stats.windowsChecked.Add(1)
			if w.events {
				s.stats.eventWindowsChecked.Add(1)
				s.stats.eventsChecked.Add(int64(len(owedEvents)))
			}
			return
		case c.Err() != nil || ln.live() != w:
			return // the connection broke: what was owed ends with it
		case time.Now().After(deadline):
			if len(missing) > 0 {
				s.mon.fail("", "%s: inbox items %v were committed for its live watch (from %s) and never pushed",
					ss.key, missing, stamp(w.start))
			}
			if len(missingEvents) > 0 {
				s.mon.fail("", "%s: events %v were committed on issues after its watch for events began (%s) and never pushed",
					ss.key, missingEvents[:min(len(missingEvents), 20)], stamp(w.start))
			}
			return
		}
		pause(ctx, 10*time.Millisecond)
	}
}

// claimRow is a held claims row, times in microseconds so rows compare
// with ==.
type claimRow struct {
	issue, principal, session, machine string
	epoch, claimedAt, expiresAt        int64
}

func readClaimRows(ctx context.Context, q querier) (map[string]claimRow, error) {
	out := map[string]claimRow{}
	err := scan(ctx, q, `SELECT issue_id, principal, session, machine, epoch, claimed_at, expires_at FROM claims WHERE principal IS NOT NULL`, nil,
		func(rows *sql.Rows) error {
			var c claimRow
			var at, exp time.Time
			if err := rows.Scan(&c.issue, &c.principal, &c.session, &c.machine, &c.epoch, &at, &exp); err != nil {
				return err
			}
			c.claimedAt, c.expiresAt = at.UnixMicro(), exp.UnixMicro()
			out[c.issue] = c
			return nil
		})
	return out, err
}

// checkClaimsOp checks what the claims op lists in p against its claims
// table, once the sessions have stopped renewing, so that only the reaper
// still changes claims. The table is read before and after the op; when
// the two reads agree, they are what the op read too.
func (s *soak) checkClaimsOp(ctx context.Context, p *sproj) {
	c, err := mcpserver.DialRepo(ctx, s.eve[p].repo, s.eveOptions("eve-claims"))
	if err != nil {
		s.t.Errorf("dial as eve: %v", err)
		return
	}
	defer func() { _ = c.Close() }()
	// The op reads the clock for Now and again for its query, so a lease
	// that runs out between the two may be listed or not.
	slack := time.Duration(float64(500*time.Millisecond) * s.cfg.speed).Microseconds()
	for range 50 {
		before, err := readClaimRows(ctx, p.db)
		if err != nil {
			s.t.Errorf("read claims: %v", err)
			return
		}
		var r proto.ClaimsResult
		if err := c.Call(ctx, proto.OpClaims, proto.LimitArgs{Limit: 500}, &r); err != nil {
			s.t.Errorf("claims: %v", err)
			return
		}
		after, err := readClaimRows(ctx, p.db)
		if err != nil {
			s.t.Errorf("read claims: %v", err)
			return
		}
		if !maps.Equal(before, after) {
			continue
		}
		now := r.Now.UnixMicro()
		listed := map[string]bool{}
		for i, got := range r.Claims {
			listed[got.Issue] = true
			row, ok := after[got.Issue]
			want := proto.Claim{Issue: row.issue, By: row.principal, Session: row.session, Machine: row.machine, Epoch: row.epoch,
				ClaimedAt: time.UnixMicro(row.claimedAt).UTC(), ExpiresAt: time.UnixMicro(row.expiresAt).UTC()}
			switch {
			case !ok:
				s.mon.fail(got.Issue, "claims lists %s held by %s/%s (epoch %d), which the claims table does not", got.Issue, got.By, got.Session, got.Epoch)
			case got != want:
				s.mon.fail(got.Issue, "claims lists %+v; the claims table holds %+v", got, want)
			case row.expiresAt <= now:
				s.mon.fail(got.Issue, "claims lists %s, whose lease ran out at %s, before its now %s", got.Issue, stamp(got.ExpiresAt), stamp(r.Now))
			}
			if i > 0 {
				prev := r.Claims[i-1]
				if c := prev.ClaimedAt.Compare(got.ClaimedAt); c > 0 || c == 0 && prev.Issue > got.Issue {
					s.mon.fail(got.Issue, "claims lists %s (taken %s) after %s (taken %s): not longest held first",
						got.Issue, stamp(got.ClaimedAt), prev.Issue, stamp(prev.ClaimedAt))
				}
			}
		}
		for id, row := range after {
			if !listed[id] && row.expiresAt > now+slack {
				s.mon.fail(id, "claims leaves out %s, held by %s/%s until %s, live at its now %s", id, row.principal, row.session,
					stamp(time.UnixMicro(row.expiresAt)), stamp(r.Now))
			}
		}
		if r.More != 0 {
			s.mon.fail("", "claims says %d more past a limit of 500, with %d held", r.More, len(after))
		}
		s.stats.claimsChecked.Add(int64(len(r.Claims)))
		return
	}
	s.t.Logf("soak: the claims table of project %s kept changing; claims was not checked", p.name)
}
