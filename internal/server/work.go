package server

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// Work tracking's handlers for taking and leaving work: start, finish,
// handoff, renew and claims, with the lease each asks for. The handlers
// for issues are in issues.go.

// lease parses the lease a start or a renew of one session's claims
// asks for. Empty means store.DefaultLease; anything else must be from
// store.MinLease to store.MaxClaimLease.
func lease(op, s string) (time.Duration, *proto.Error) {
	if s == "" {
		return store.DefaultLease, nil
	}
	d, err := proto.ParseDuration(s)
	if err != nil || d < store.MinLease || d > store.MaxClaimLease {
		return 0, proto.Errf(proto.CodeInvalid, fmt.Sprintf("give a lease from 1m to 24h; `aries %s -h` lists the options", command(op)),
			fmt.Sprintf("lease %q is not a duration from 1m to 24h", s))
	}
	return d, nil
}

// awayLease parses the duration of `aries away`, a renew with All: from
// store.MinLease to the store's AwayMax, the server's away_max.
func awayLease(s string, most time.Duration) (time.Duration, *proto.Error) {
	d, err := proto.ParseDuration(s)
	if err != nil || d < store.MinLease || d > most {
		upTo := store.LeaseText(most)
		return 0, proto.Errf(proto.CodeInvalid,
			fmt.Sprintf("give `aries away` a duration from 1m to at most %s, this server's away_max; a server admin can raise away_max under limits:", upTo),
			fmt.Sprintf("away %q is not a duration from 1m to %s", s, upTo))
	}
	return d, nil
}

func start(ctx context.Context, pr *served, a store.Actor, in proto.StartArgs) (any, *proto.Error) {
	d, perr := lease(proto.OpStart, in.Lease)
	if perr != nil {
		return nil, perr
	}
	actor := a
	if clientProto(ctx) >= courtesyProto {
		// A copy: the connection's actor is reused for the next request.
		actor.EnforceTake = true
		actor.TakeReason = strings.TrimSpace(in.Reason)
	}
	var is store.Issue
	var claim store.Claim
	var err error
	if in.Force {
		is, claim, err = pr.store.ForceStartIssue(ctx, actor, store.IssueID(in.ID), d, in.Take)
	} else {
		is, claim, err = pr.store.StartIssue(ctx, actor, store.IssueID(in.ID), d, in.Take)
	}
	if blocked, ok := errors.AsType[*store.BlockedError](err); ok {
		return nil, blockedErr(blocked, clientProto(ctx))
	}
	if refused, ok := errors.AsType[*store.ForceError](err); ok {
		return nil, forceErr(refused)
	}
	if errors.Is(err, store.ErrNothingReady) {
		return nil, proto.Errf(proto.CodeNotFound, proto.FixSeeBlocked+" with `aries blocked`, or create an issue",
			"nothing is ready to start")
	}
	if held, ok := errors.AsType[*store.HeldError](err); ok {
		return nil, pr.held(ctx, a, held)
	}
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpStart, in.ID, 0, err)
	}
	c := wireClaim(claim)
	out := proto.StartResult{Issue: wireIssue(is), Claim: &c}
	// The issue is taken: a failed read of its items or its handoff is
	// logged rather than failing the start.
	if out.Items, err = pr.items(ctx, is); err != nil {
		pr.log.ErrorContext(ctx, "read acceptance items", "event", logs.RequestPart, "issue", is.ID, "err", err)
	}
	h, err := pr.store.LastHandoff(ctx, is.ID)
	if err != nil {
		pr.log.ErrorContext(ctx, "read handoff", "event", logs.RequestPart, "issue", is.ID, "err", err)
	} else if h != nil {
		w := wireHandoff(*h, a)
		out.Handoff = &w
	}
	if l, err := pr.store.LastLapse(ctx, is.ID); err != nil {
		pr.log.ErrorContext(ctx, "read lapse", "event", logs.RequestPart, "issue", is.ID, "err", err)
	} else {
		out.Lapse = wireLapse(l)
	}
	out.Memories = pr.issueMemories(ctx, a, is.ID)
	return out, nil
}

func finish(ctx context.Context, pr *served, a store.Actor, in proto.FinishArgs) (any, *proto.Error) {
	f := store.Finish{Reason: in.Reason, Handoff: storeHandoff(in.Handoff, in.HandoffFields), IdempotencyKey: in.Idem,
		Accept: store.Acceptance{Tick: in.Ticked, Waive: in.Waived}, Paths: in.Paths}
	for _, d := range in.Discovered {
		n := store.NewIssue{Title: d.Title, Type: store.IssueType(d.Type)}
		if d.Priority != nil {
			p := store.Priority(*d.Priority)
			n.Priority = &p
		}
		f.Discovered = append(f.Discovered, n)
	}
	var done store.Finished
	var err error
	if in.Park {
		// A replay from an outbox: kept as a comment where the issue
		// moved on, rather than refused (design §18.6).
		done, err = pr.store.ReplayFinish(ctx, a, store.IssueID(in.ID), in.Epoch, f)
	} else {
		done.Issue, done.IDs, err = pr.store.FinishIssue(ctx, a, store.IssueID(in.ID), in.Epoch, f)
	}
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpFinish, in.ID, 0, err)
	}
	out := proto.FinishResult{ID: string(done.ID), Rev: int64(done.Rev), Lapsed: done.Lapsed, Comment: done.Comment}
	for _, id := range done.IDs {
		out.Created = append(out.Created, string(id))
	}
	if !done.Lapsed && done.Comment == "" {
		out.Closeout = pr.closeout(ctx, done.ID)
	}
	return out, nil
}

func handoff(ctx context.Context, pr *served, a store.Actor, in proto.HandoffArgs) (any, *proto.Error) {
	h := storeHandoff(in.Note, in.HandoffFields)
	h.Accept = store.Acceptance{Tick: in.Ticked, Waive: in.Waived}
	if in.Park {
		done, err := pr.store.ReplayHandoff(ctx, a, store.IssueID(in.ID), in.Epoch, h, in.Release, in.Idem, in.Paths)
		if err != nil {
			return nil, pr.mapErr(ctx, proto.OpHandoff, in.ID, 0, err)
		}
		out := proto.HandoffResult{WriteResult: proto.WriteResult{ID: string(done.ID), Rev: int64(done.Rev)},
			Lapsed: done.Lapsed, Comment: done.Comment}
		if in.State == string(store.HandoffDone) && !done.Lapsed && done.Comment == "" {
			out.Closeout = pr.closeout(ctx, done.ID)
		}
		return out, nil
	}
	is, err := pr.store.HandoffIssue(ctx, a, store.IssueID(in.ID), in.Epoch, h, in.Release, in.Idem, in.Paths)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpHandoff, in.ID, 0, err)
	}
	out := proto.HandoffResult{WriteResult: proto.WriteResult{ID: string(is.ID), Rev: int64(is.Rev)}}
	if in.State == string(store.HandoffDone) {
		out.Closeout = pr.closeout(ctx, is.ID)
	}
	return out, nil
}

func renew(ctx context.Context, pr *served, a store.Actor, in proto.RenewArgs) (any, *proto.Error) {
	var d time.Duration
	var perr *proto.Error
	if in.All {
		// Renewing every session's claims is a person's call before going
		// away (`aries away`), not an agent's: only a person ([store.PersonKind])
		// at their own terminal's session may ask (S-12). The session is
		// the client's word, so the principal's kind is checked first.
		if !store.PersonKind(a.Kind) {
			return nil, proto.Errf(proto.CodeForbidden,
				"ask a person to run `aries away` at their own terminal, with their own key; an agent renews only its own claims"+kindsFix(a.Kind, a.Principal),
				fmt.Sprintf("renewing every session's claims is a person's; %s is %s", a.Principal, gateKindPhrase(a.Kind)))
		}
		if a.Session != proto.CLISession {
			return nil, proto.Errf(proto.CodeInvalid,
				"run `aries away` from your own terminal, outside an agent session; an agent renews only its own claims",
				fmt.Sprintf("session %s may renew only its own claims", a.Session))
		}
		d, perr = awayLease(in.Lease, pr.store.AwayMax())
	} else {
		d, perr = lease(proto.OpRenew, in.Lease)
	}
	if perr != nil {
		return nil, perr
	}
	var paths map[store.IssueID][]string
	if len(in.Paths) > 0 {
		paths = make(map[store.IssueID][]string, len(in.Paths))
		for id, ps := range in.Paths {
			paths[store.IssueID(id)] = ps
		}
	}
	cs, err := pr.store.RenewClaims(ctx, a, d, in.All, paths)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpRenew, "", 0, err)
	}
	// A running agent renews every minute, which keeps it in `who`. The
	// client was recorded at the handshake; saying nothing keeps it.
	pr.touch(ctx, pr.log.With("principal", a.Principal, "session", a.Session), a, store.Client{})
	out := proto.ClaimsResult{Claims: []proto.Claim{}}
	if pr.mcpIdle > 0 {
		out.Idle = compactDuration(pr.mcpIdle) // aries mcp renews no longer than this for a session seen at no work
	}
	for _, c := range cs {
		out.Claims = append(out.Claims, wireClaim(c))
	}
	return out, nil
}

// compactDuration writes d as the config does and proto.ParseDuration
// reads it, whole: 30m, 2h, 1h30m, 1d. proto.Span is shorter but cuts
// (90m is 1h there), which a setting sent to clients must not.
func compactDuration(d time.Duration) string {
	if d > 0 && d%(24*time.Hour) == 0 {
		return strconv.FormatInt(int64(d/(24*time.Hour)), 10) + "d"
	}
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// claims lists every live claim, for a board of who holds what.
func claims(ctx context.Context, pr *served, _ store.Actor, in proto.LimitArgs) (any, *proto.Error) {
	now := pr.store.Now()
	cs, more, err := pr.store.ActiveClaims(ctx, in.Limit)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpClaims, "", 0, err)
	}
	out := proto.ClaimsResult{Claims: []proto.Claim{}, Now: now, More: more}
	for _, c := range cs {
		out.Claims = append(out.Claims, wireClaim(c))
	}
	return out, nil
}
