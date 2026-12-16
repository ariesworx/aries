package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// startMemories is how many relevant memories start returns with the
// issue it takes.
const startMemories = 5

func remember(ctx context.Context, pr *served, a store.Actor, in proto.RememberArgs) (any, *proto.Error) {
	if in.Scope == "server" {
		return orgRemember(ctx, pr, a, in)
	}
	nm := store.NewMemory{Scope: store.Scope(in.Scope), Key: in.Key, Body: in.Body, Tags: in.Tags,
		Pinned: in.Pinned, Rev: store.Rev(in.Rev), IdempotencyKey: in.Idem}
	var issue string
	if in.Issue != nil {
		issue = *in.Issue
		id := store.IssueID(issue)
		nm.Issue = &id
	}
	m, err := pr.store.Remember(ctx, a, nm)
	if err != nil {
		return nil, pr.memoryErr(ctx, proto.OpRemember, issue, err)
	}
	return proto.WriteResult{ID: m.ID, Rev: int64(m.Rev)}, nil
}

func recall(ctx context.Context, pr *served, a store.Actor, in proto.RecallArgs) (any, *proto.Error) {
	if in.Scope == "server" {
		return nil, proto.Errf(proto.CodeInvalid, "search organization memory with `aries org`",
			"recall does not read organization memory")
	}
	if in.Prime {
		if in.Scope != "" || in.Key != "" || in.Tag != "" || len(in.Tags) > 0 || in.Text != "" {
			return nil, proto.Errf(proto.CodeInvalid, "send prime with only a limit, or recall without prime",
				"prime ranks every memory, so it takes no scope, key, tag or text")
		}
		ms, err := pr.primeMemories(ctx, a, in.Limit)
		if err != nil {
			return nil, pr.memoryErr(ctx, proto.OpRecall, "", err)
		}
		return proto.RecallResult{Memories: ms}, nil
	}
	ms, more, err := pr.store.Recall(ctx, a, store.MemoryQuery{Scope: store.Scope(in.Scope), Key: in.Key,
		Tags: withOne(in.Tag, in.Tags), Text: in.Text, Limit: in.Limit})
	if err != nil {
		return nil, pr.memoryErr(ctx, proto.OpRecall, "", err)
	}
	return proto.RecallResult{Memories: wireMemories(ms), More: more}, nil
}

func forget(ctx context.Context, pr *served, a store.Actor, in proto.ForgetArgs) (any, *proto.Error) {
	if in.Scope == "server" {
		return orgForget(ctx, pr, a, in)
	}
	m, err := pr.store.Forget(ctx, a, store.Scope(in.Scope), in.Key, store.Rev(in.Rev), in.Idem)
	if err != nil {
		return nil, pr.memoryErr(ctx, proto.OpForget, "", err)
	}
	return proto.WriteResult{ID: m.ID, Rev: int64(m.Rev)}, nil
}

func pin(ctx context.Context, pr *served, a store.Actor, in proto.PinArgs) (any, *proto.Error) {
	if in.Scope == "server" {
		return orgPin(ctx, pr, a, in)
	}
	m, err := pr.store.PinMemory(ctx, a, store.Scope(in.Scope), in.Key, in.Pinned)
	if err != nil {
		return nil, pr.memoryErr(ctx, proto.OpPin, "", err)
	}
	return proto.WriteResult{ID: m.ID, Rev: int64(m.Rev)}, nil
}

// primeMemories is what prime shows: pinned organization notes of a
// project in the audience, newest first, then the project's own memories.
// They share the limit. A project outside the audience, and a server of
// one project, gets the project's list alone. Start does not call this.
func (pr *served) primeMemories(ctx context.Context, a store.Actor, limit int) ([]proto.Memory, error) {
	if pr.ctl == nil || !pr.ctl.InAudience(pr.id) {
		ms, err := pr.store.PrimeMemories(ctx, a, limit)
		if err != nil {
			return nil, err
		}
		return wireMemories(ms), nil
	}
	n := limit
	if n <= 0 {
		n = store.DefaultRecall
	}
	if n > store.MaxPage {
		n = store.MaxPage
	}
	rows, err := pr.ctl.PinnedOrg(ctx, n)
	if err != nil {
		return nil, err
	}
	org := wireOrg(rows)
	if len(org) >= n {
		return org[:n], nil
	}
	ms, err := pr.store.PrimeMemories(ctx, a, n-len(org))
	if err != nil {
		return nil, err
	}
	return append(org, wireMemories(ms)...), nil
}

// issueMemories lists the memories relevant to the issue start took. A
// failure is logged and lists none: the issue is taken.
func (pr *served) issueMemories(ctx context.Context, a store.Actor, id store.IssueID) []proto.Memory {
	ms, err := pr.store.IssueMemories(ctx, a, id, startMemories)
	if err != nil {
		pr.log.ErrorContext(ctx, "read memories", "event", logs.RequestPart, "issue", id, "err", err)
		return nil
	}
	return wireMemories(ms)
}

// memoryErr words the refusals particular to memories, and leaves the
// rest to mapErr. issue is the issue a remember links, so a missing one
// is named as mapErr names any missing issue.
func (pr *served) memoryErr(ctx context.Context, op, issue string, err error) *proto.Error {
	if c, ok := errors.AsType[*store.MemoryConflictError](err); ok {
		return proto.Errf(proto.CodeConflict,
			fmt.Sprintf(proto.FixRecall+" with `aries recall --key %s --scope %s`, merge, and retry with --rev %d", c.Key, c.Scope, c.Current),
			c.Error())
	}
	if nf, ok := errors.AsType[*store.MemoryNotFoundError](err); ok {
		return proto.Errf(proto.CodeNotFound,
			fmt.Sprintf(proto.FixFindMemory+" with `aries memories --scope %s`; remember it with no rev to create it", nf.Scope),
			nf.Error())
	}
	if se, ok := errors.AsType[*store.SecretError](err); ok {
		return proto.Errf(proto.CodeInvalid,
			proto.FixSecret+" and remember the rest; name where it is kept (a vault path or an environment variable) instead",
			invalidText(se))
	}
	if le, ok := errors.AsType[*store.MemoryLimitError](err); ok {
		return proto.Errf(proto.CodeInvalid,
			fmt.Sprintf(proto.FixForgetSome+" no longer needed with `aries forget KEY --scope %s`, or ask the server admin to raise memories_per_scope under limits: in ariesd's config", le.Scope),
			invalidText(le))
	}
	return pr.mapErr(ctx, op, issue, 0, err)
}

// invalidText is err's message without the store's ErrInvalid prefix.
func invalidText(err error) string {
	return strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": ")
}

func wireMemories(ms []store.Memory) []proto.Memory {
	out := make([]proto.Memory, len(ms))
	for i, m := range ms {
		out[i] = proto.Memory{ID: m.ID, Scope: string(m.Scope), Key: m.Key, Body: m.Body, Tags: m.Tags, Issue: string(m.Issue),
			Pinned: m.Pinned, Author: m.Author, UpdatedBy: m.UpdatedBy, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
			Rev: int64(m.Rev), Relevant: m.Relevant}
	}
	return out
}
