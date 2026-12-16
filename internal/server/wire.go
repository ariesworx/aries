package server

import (
	"time"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// The wire forms of work tracking's rows, which its handlers (issues.go,
// work.go) and the other areas' share.

func wireClaim(c store.Claim) proto.Claim {
	return proto.Claim{Issue: string(c.Issue), By: c.Holder.Principal, Session: c.Holder.Session,
		Machine: c.Holder.Machine, Epoch: c.Epoch, ClaimedAt: c.ClaimedAt.UTC(), ExpiresAt: c.ExpiresAt.UTC()}
}

// wireLapse is l on the wire, nil for none.
func wireLapse(l *store.Lapse) *proto.Lapse {
	if l == nil {
		return nil
	}
	return &proto.Lapse{By: l.Holder.Principal, Session: l.Holder.Session, Epoch: l.Epoch, At: l.At.UTC(),
		Paths: l.Paths, PathsMore: l.PathsMore}
}

func wireComment(c store.Comment) proto.Comment {
	return proto.Comment{ID: c.ID, Author: c.Author, Session: c.Session, Kind: string(c.Kind), Body: c.Body,
		CreatedAt: c.CreatedAt.UTC()}
}

// summary is sm on the wire. The type, parent and children's counts are
// list's alone (store.Summary), so ready's and blocked's results stay
// the size they were; prime reads its in-progress issues with list and
// drops them.
func summary(sm store.Summary) proto.Summary {
	return proto.Summary{ID: string(sm.ID), Title: sm.Title, Status: string(sm.Status), Priority: int(sm.Priority),
		Type: string(sm.Type), Parent: string(sm.ParentID), OpenChildren: sm.OpenChildren, TotalChildren: sm.Children, Due: timeOrNil(sm.DueAt), DeferUntil: timeOrNil(sm.DeferUntil)}
}

// timeOrNil is t, or nil for the zero time.
func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func summaries(sms []store.Summary) []proto.Summary {
	out := make([]proto.Summary, 0, len(sms))
	for _, sm := range sms {
		out = append(out, summary(sm))
	}
	return out
}

func wireIssue(is store.Issue) proto.Issue {
	return proto.Issue{
		ID: string(is.ID), Parent: string(is.ParentID), Title: is.Title, Body: is.Body, Design: is.Design,
		Acceptance: is.Acceptance, Notes: is.Notes, Status: string(is.Status), Priority: int(is.Priority),
		Type: string(is.Type), Assignee: is.Assignee, Owner: is.Owner, Due: is.DueAt, DeferUntil: is.DeferUntil,
		CloseReason: is.CloseReason, CreatedBy: is.CreatedBy, CreatedAt: is.CreatedAt.UTC(),
		UpdatedAt: is.UpdatedAt.UTC(), ClosedAt: is.ClosedAt, Rev: int64(is.Rev), Labels: is.Labels,
		Account: is.Account,
	}
}
