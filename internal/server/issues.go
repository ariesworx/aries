package server

import (
	"context"
	"unicode/utf8"

	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// Work tracking's handlers for issues: create, show and the reads across
// issues (list, ready, blocked), update, close, reopen, dependencies,
// labels, comments, history and acceptance. The handlers for claims and
// handoffs are in work.go, the table that routes to them in route.go, and
// the wire forms they share in wire.go.

func create(ctx context.Context, pr *served, a store.Actor, in proto.CreateArgs) (any, *proto.Error) {
	n := store.NewIssue{
		ID: store.IssueID(in.ID), IdempotencyKey: in.Idem, ParentID: store.IssueID(in.Parent),
		Title: in.Title, Body: in.Body, Design: in.Design, Acceptance: in.Acceptance, Notes: in.Notes,
		Status: store.Status(in.Status), Type: store.IssueType(in.Type),
		Assignee: in.Assignee, Owner: in.Owner, Labels: in.Labels, Account: in.Account, Paths: in.Paths,
	}
	if in.Priority != nil {
		p := store.Priority(*in.Priority)
		n.Priority = &p
	}
	var perr *proto.Error
	if n.DeferUntil, perr = issueDate("defer_until", in.DeferUntil); perr != nil {
		return nil, perr
	}
	if n.DueAt, perr = issueDate("due", in.Due); perr != nil {
		return nil, perr
	}
	c, err := pr.store.Create(ctx, a, n)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpCreate, in.ID, 0, err)
	}
	return proto.CreateResult{WriteResult: proto.WriteResult{ID: string(c.ID), Rev: int64(c.Rev)},
		Similar: pr.similar(ctx, c.Issue), Held: pr.gatesHolding(ctx, c.ID), Items: c.Items}, nil
}

// gatesHolding names the open gates that hold issue id, for the result of a write
// that may have put it under one. The write has been made, so a failed
// read is logged and names none.
func (pr *served) gatesHolding(ctx context.Context, id store.IssueID) []string {
	gs, err := pr.store.GatesHolding(ctx, id)
	if err != nil {
		pr.log.ErrorContext(ctx, "read the gates holding an issue", "event", logs.RequestPart, "issue", id, "err", err)
		return nil
	}
	var out []string
	for _, g := range gs {
		out = append(out, string(g.ID))
	}
	return out
}

// similar lists the closed issues like is, for create and show. A failure
// is logged and lists none: the request itself succeeded.
func (pr *served) similar(ctx context.Context, is store.Issue) []proto.Summary {
	sim, err := pr.store.SimilarClosed(ctx, is.Title, is.ID, store.MaxSimilar)
	if err != nil {
		pr.log.ErrorContext(ctx, "similar issues", "event", logs.RequestPart, "issue", is.ID, "err", err)
		return nil
	}
	var out []proto.Summary
	for _, x := range sim {
		out = append(out, proto.Summary{ID: string(x.ID), Title: x.Title, Status: string(store.StatusClosed), Priority: int(x.Priority)})
	}
	return out
}

// items reads is's acceptance items for start and show.
func (pr *served) items(ctx context.Context, is store.Issue) ([]proto.AcceptanceItem, error) {
	items, err := pr.store.AcceptanceItems(ctx, is.ID)
	if err != nil {
		return nil, err
	}
	return wireItems(items), nil
}

func wireItems(items []store.AcceptanceItem) []proto.AcceptanceItem {
	var out []proto.AcceptanceItem
	for _, it := range items {
		out = append(out, proto.AcceptanceItem{N: it.N, Text: it.Text, State: string(it.State), Reason: it.Reason,
			By: it.By, At: it.At})
	}
	return out
}

// compactText is how much of each long text field compact show returns.
const compactText = 500

func show(ctx context.Context, pr *served, a store.Actor, in proto.ShowArgs) (any, *proto.Error) {
	v, err := pr.store.ShowIssue(ctx, a, store.IssueID(in.ID), proto.MaxShowPaths)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpShow, in.ID, 0, err)
	}
	deps := v.Deps
	out := proto.ShowResult{Issue: wireIssue(v.Issue), Items: wireItems(v.Items), Similar: pr.similar(ctx, v.Issue),
		Usage: pr.wireIssueUsage(v.Usage), Files: wireFiles(v.Files)}
	if v.Claim != nil {
		c := wireClaim(*v.Claim)
		out.Claim = &c
	}
	if v.Handoff != nil {
		w := wireHandoff(*v.Handoff, a)
		out.Handoff = &w
	}
	if v.Brief != nil {
		b := wireBrief(*v.Brief, in.Full)
		out.Brief = &b
	}
	out.Lapse = wireLapse(v.Lapse)
	if !in.Full {
		for _, f := range []*string{&out.Issue.Body, &out.Issue.Design, &out.Issue.Acceptance, &out.Issue.Notes} {
			if cut, ok := truncate(*f, compactText); ok {
				*f = cut
				out.Issue.Truncated = true
			}
		}
	}
	cs, _, err := pr.store.Conflicts(ctx, store.ConflictFilter{Issue: v.Issue.ID, Limit: proto.MaxShowConflicts})
	if err != nil {
		pr.log.ErrorContext(ctx, "read conflicts", "event", logs.RequestPart, "issue", v.Issue.ID, "err", err)
	}
	for _, c := range cs {
		out.Conflicts = append(out.Conflicts, wireConflict(c, !in.Full))
	}
	if v.Issue.Type == store.TypeGate {
		g, err := pr.store.GateOf(ctx, v.Issue.ID)
		if err != nil {
			return nil, pr.mapErr(ctx, proto.OpShow, in.ID, 0, err)
		}
		if g != nil {
			w := wireGate(*g)
			out.Gate = &w
		}
	}
	holding, err := pr.store.GatesHolding(ctx, v.Issue.ID)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpShow, in.ID, 0, err)
	}
	if len(holding) > 0 {
		out.Gates = wireGates(holding)
	}
	checks, err := pr.store.ChecksOf(ctx, v.Issue.ID)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpShow, in.ID, 0, err)
	}
	if len(checks) > 0 {
		out.Checks = wireGates(checks)
	}
	if len(deps) > proto.MaxShowDeps {
		deps, out.DepsMore = deps[:proto.MaxShowDeps], len(deps)-proto.MaxShowDeps
	}
	for _, d := range deps {
		out.Deps = append(out.Deps, proto.Dep{From: string(d.From), To: string(d.To), Type: string(d.Type),
			CreatedBy: d.CreatedBy, CreatedAt: d.CreatedAt.UTC()})
	}
	return out, nil
}

// truncate cuts s to at most n bytes, on a rune boundary, and appends "…".
// It reports whether it cut anything.
func truncate(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…", true
}

func list(ctx context.Context, pr *served, _ store.Actor, in proto.ListArgs) (any, *proto.Error) {
	f := store.Filter{Assignee: in.Assignee, ParentID: store.IssueID(in.Parent), Labels: in.Labels,
		Limit: in.Limit, Cursor: store.Cursor(in.Cursor)}
	for _, st := range in.Status {
		f.Statuses = append(f.Statuses, store.Status(st))
	}
	for _, t := range in.Type {
		f.Types = append(f.Types, store.IssueType(t))
	}
	for _, p := range in.Priority {
		f.Priorities = append(f.Priorities, store.Priority(p))
	}
	page, err := pr.store.ListSummaries(ctx, f)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpList, "", 0, err)
	}
	return proto.ListResult{Issues: summaries(page.Issues), Next: string(page.Next)}, nil
}

func ready(ctx context.Context, pr *served, a store.Actor, in proto.LimitArgs) (any, *proto.Error) {
	rs, err := pr.store.Ready(ctx, a, in.Limit)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpReady, "", 0, err)
	}
	out := proto.ListResult{Issues: make([]proto.Summary, 0, len(rs))}
	for _, r := range rs {
		sm := summary(r.Summary)
		for _, id := range r.Overlaps {
			sm.Overlaps = append(sm.Overlaps, string(id))
		}
		if !r.HandedOff.IsZero() {
			at := r.HandedOff.UTC()
			sm.HandedOff = &at
		}
		out.Issues = append(out.Issues, sm)
	}
	return out, nil
}

// wireFiles is show's files, or nil when the issue has no paths and
// overlaps nothing.
func wireFiles(f store.Files) *proto.Files {
	if len(f.Paths) == 0 && len(f.Overlaps) == 0 {
		return nil
	}
	out := &proto.Files{More: f.More}
	for _, p := range f.Paths {
		out.Paths = append(out.Paths, proto.FilePath{Path: p.Path, Source: string(p.Source)})
	}
	for _, o := range f.Overlaps {
		out.Overlaps = append(out.Overlaps, proto.Overlap{Issue: string(o.Issue), By: o.Holder.Principal, Session: o.Holder.Session})
	}
	return out
}

func blocked(ctx context.Context, pr *served, _ store.Actor, in proto.LimitArgs) (any, *proto.Error) {
	bs, err := pr.store.Blocked(ctx, in.Limit)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpBlocked, "", 0, err)
	}
	out := proto.BlockedResult{Issues: []proto.BlockedIssue{}}
	var blockers []store.IssueID
	for _, b := range bs {
		blockers = append(blockers, b.BlockedBy...)
	}
	gs, err := pr.gatesOf(ctx, blockers)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpBlocked, "", 0, err)
	}
	if len(gs) > 0 {
		out.Gates = gs
	}
	for _, b := range bs {
		bi := proto.BlockedIssue{Summary: summary(b.Summary), Via: string(b.Via), BlockedBy: []string{}, Children: b.Children}
		if len(b.BlockedBy) > proto.MaxBlockers {
			b.BlockedBy, bi.More = b.BlockedBy[:proto.MaxBlockers], len(b.BlockedBy)-proto.MaxBlockers
		}
		for _, id := range b.BlockedBy {
			bi.BlockedBy = append(bi.BlockedBy, string(id))
		}
		out.Issues = append(out.Issues, bi)
	}
	return out, nil
}

func update(ctx context.Context, pr *served, a store.Actor, in proto.UpdateArgs) (any, *proto.Error) {
	p := store.IssuePatch{Title: in.Title, Body: in.Body, Design: in.Design, Acceptance: in.Acceptance,
		Notes: in.Notes, Assignee: in.Assignee, Owner: in.Owner, Account: in.Account, IdempotencyKey: in.Idem}
	if in.Status != nil {
		st := store.Status(*in.Status)
		p.Status = &st
	}
	if in.Priority != nil {
		prio := store.Priority(*in.Priority)
		p.Priority = &prio
	}
	if in.Type != nil {
		t := store.IssueType(*in.Type)
		p.Type = &t
	}
	if in.Parent != nil {
		pid := store.IssueID(*in.Parent)
		p.ParentID = &pid
	}
	p.Paths = in.Paths
	var perr *proto.Error
	if in.DeferUntil != nil {
		if p.DeferUntil, perr = issueDate("defer_until", *in.DeferUntil); perr != nil {
			return nil, perr
		}
	}
	if in.Due != nil {
		if p.DueAt, perr = issueDate("due", *in.Due); perr != nil {
			return nil, perr
		}
	}
	if !in.Park {
		// An update holds a field with an open conflict unless a person
		// makes it at their own terminal, and names it in parked
		// (design §18.7).
		m, err := pr.store.UpdateIssueParked(ctx, a, store.IssueID(in.ID), store.Rev(in.Rev), p)
		if err != nil {
			return nil, pr.mapErr(ctx, proto.OpUpdate, in.ID, in.Rev, err)
		}
		if in.Parent == nil && len(m.Parked) == 0 {
			return proto.WriteResult{ID: string(m.ID), Rev: int64(m.Rev)}, nil
		}
		out := proto.UpdateResult{WriteResult: proto.WriteResult{ID: string(m.ID), Rev: int64(m.Rev)},
			Parked: wireParked(m.Parked)}
		if in.Parent != nil {
			out.Held = pr.gatesHolding(ctx, m.ID)
		}
		return out, nil
	}
	m, err := pr.store.MergeIssue(ctx, a, store.IssueID(in.ID), store.Rev(in.Rev), p)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpUpdate, in.ID, in.Rev, err)
	}
	return proto.UpdateResult{WriteResult: proto.WriteResult{ID: string(m.ID), Rev: int64(m.Rev)},
		Dropped: m.Dropped, Comment: m.Comment, Parked: wireParked(m.Parked)}, nil
}

// wireParked is parked on the wire.
func wireParked(parked []store.Parked) []proto.ParkedField {
	var out []proto.ParkedField
	for _, pk := range parked {
		out = append(out, proto.ParkedField{Field: pk.Field, Conflict: pk.Conflict})
	}
	return out
}

func closeIssue(ctx context.Context, pr *served, a store.Actor, in proto.CloseArgs) (any, *proto.Error) {
	closer := pr.store.CloseIssue
	if in.Force {
		closer = pr.store.ForceClose
	}
	is, err := closer(ctx, a, store.IssueID(in.ID), store.Rev(in.Rev), in.Reason)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpClose, in.ID, in.Rev, err)
	}
	out := proto.CloseResult{WriteResult: proto.WriteResult{ID: string(is.ID), Rev: int64(is.Rev)}}
	if is.Type == store.TypeEpic {
		out.Closeout = pr.closeout(ctx, is.ID)
	}
	return out, nil
}

// closeout returns the close-out lines of issue id's workflow profiles
// (design §21.7). They are shown, not tracked, so a failed read is logged
// and leaves the result without them rather than failing a write that
// has been made.
func (pr *served) closeout(ctx context.Context, id store.IssueID) []string {
	lines, err := pr.store.Closeout(ctx, id)
	if err != nil {
		pr.log.ErrorContext(ctx, "read close-out", "event", logs.RequestPart, "issue", id, "err", err)
		return nil
	}
	return lines
}

func reopen(ctx context.Context, pr *served, a store.Actor, in proto.ReopenArgs) (any, *proto.Error) {
	is, err := pr.store.ReopenIssue(ctx, a, store.IssueID(in.ID), store.Rev(in.Rev))
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpReopen, in.ID, in.Rev, err)
	}
	return proto.WriteResult{ID: string(is.ID), Rev: int64(is.Rev)}, nil
}

// depType is a request's dependency type, blocks when it gives none.
func depType(t string) store.DepType {
	if t == "" {
		return store.DepBlocks
	}
	return store.DepType(t)
}

func depAdd(ctx context.Context, pr *served, a store.Actor, in proto.DepArgs) (any, *proto.Error) {
	if err := pr.store.AddDep(ctx, a, store.IssueID(in.From), store.IssueID(in.To), depType(in.Type), in.Idem); err != nil {
		return nil, pr.mapErr(ctx, proto.OpDepAdd, in.From, 0, err)
	}
	return proto.Empty{}, nil
}

func depRm(ctx context.Context, pr *served, a store.Actor, in proto.DepArgs) (any, *proto.Error) {
	if err := pr.store.RemoveDep(ctx, a, store.IssueID(in.From), store.IssueID(in.To), depType(in.Type), in.Idem); err != nil {
		return nil, pr.mapErr(ctx, proto.OpDepRm, in.From, 0, err)
	}
	return proto.Empty{}, nil
}

func labelAdd(ctx context.Context, pr *served, a store.Actor, in proto.LabelArgs) (any, *proto.Error) {
	if err := pr.store.AddLabel(ctx, a, store.IssueID(in.ID), in.Label, in.Idem); err != nil {
		return nil, pr.mapErr(ctx, proto.OpLabelAdd, in.ID, 0, err)
	}
	return proto.Empty{}, nil
}

func labelRm(ctx context.Context, pr *served, a store.Actor, in proto.LabelArgs) (any, *proto.Error) {
	if err := pr.store.RemoveLabel(ctx, a, store.IssueID(in.ID), in.Label, in.Idem); err != nil {
		return nil, pr.mapErr(ctx, proto.OpLabelRm, in.ID, 0, err)
	}
	return proto.Empty{}, nil
}

func comment(ctx context.Context, pr *served, a store.Actor, in proto.CommentArgs) (any, *proto.Error) {
	c, err := pr.store.AddComment(ctx, a, store.IssueID(in.ID), in.Body, in.Idem)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpComment, in.ID, 0, err)
	}
	return proto.CommentResult{ID: c.ID}, nil
}

func comments(ctx context.Context, pr *served, _ store.Actor, in proto.PageArgs) (any, *proto.Error) {
	id := store.IssueID(in.ID)
	page, err := pr.store.CommentsPage(ctx, id, store.Cursor(in.Before), in.Limit)
	if err == nil && page.Total == 0 {
		_, err = pr.store.GetIssue(ctx, id) // no comments, or no issue?
	}
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpComments, in.ID, 0, err)
	}
	out := proto.CommentsResult{Comments: []proto.Comment{}, Earlier: string(page.Earlier), Total: page.Total}
	for _, c := range page.Comments {
		out.Comments = append(out.Comments, wireComment(c))
	}
	return out, nil
}

func history(ctx context.Context, pr *served, a store.Actor, in proto.PageArgs) (any, *proto.Error) {
	page, err := pr.store.HistoryPage(ctx, store.IssueID(in.ID), store.Cursor(in.Before), in.Limit)
	if err == nil && page.Total == 0 {
		_, err = pr.store.GetIssue(ctx, store.IssueID(in.ID))
	}
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpHistory, in.ID, 0, err)
	}
	out := proto.HistoryResult{Events: []proto.Event{}, Earlier: string(page.Earlier), Total: page.Total}
	for _, e := range page.Events {
		var kind string
		if pr.kind != nil {
			kind = pr.kind(e.Actor.Principal)
		}
		out.Events = append(out.Events, proto.Event{Seq: e.Seq, At: e.At.UTC(), Principal: e.Actor.Principal, Kind: kind,
			Session: e.Actor.Session, Machine: e.Actor.Machine, Op: string(e.Op),
			Before: eventState(e, e.Before, a), After: eventState(e, e.After, a)})
	}
	return out, nil
}

func accept(ctx context.Context, pr *served, a store.Actor, in proto.AcceptArgs) (any, *proto.Error) {
	items, err := pr.store.Accept(ctx, a, store.IssueID(in.ID), store.Acceptance{Tick: in.Tick, Untick: in.Untick, Waive: in.Waive, IdempotencyKey: in.Idem})
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpAccept, in.ID, 0, err)
	}
	out := proto.AcceptResult{ID: in.ID, Items: wireItems(items)}
	for _, it := range items {
		if it.State == store.ItemOpen {
			out.Open = append(out.Open, it.N)
		}
	}
	return out, nil
}
