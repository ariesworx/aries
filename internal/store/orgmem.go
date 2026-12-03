package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/safetext"
	"github.com/ariesworx/aries/internal/secretscan"
)

// Organization memory (docs/design/organization-memory.md). One server
// holds one copy, in the control store, that the projects an admin later
// names can read. A project schema refuses scope server, so a missed
// route cannot write a server row there. Who may write, and which
// projects may read, are checks on top of these methods: this store
// records the actor and does not yet decide the role or the audience.
// v0.10.0 records kind note only.

// ScopeKey addresses a server-wide record. v0.10.0 has one value,
// [ServerScope]. It is not a memory [Scope]: project, team and user stay
// in the project's own schema.
type ScopeKey struct {
	Kind string
	ID   string
}

// ServerScope is the one scope key v0.10.0 writes: kind server, id empty.
func ServerScope() ScopeKey { return ScopeKey{Kind: "server", ID: ""} }

// Valid reports whether k is [ServerScope]. The zero key is not valid:
// a caller that leaves it unset is given ServerScope by the write.
func (k ScopeKey) Valid() bool { return k == ServerScope() }

// checkScopeKey refuses, with ErrInvalid, a key that is set and not
// [ServerScope]. The zero key is allowed and means ServerScope.
func checkScopeKey(k ScopeKey) error {
	if k != (ScopeKey{}) && !k.Valid() {
		return fmt.Errorf("%w: scope key kind %q id %q must be server and empty", ErrInvalid, k.Kind, k.ID)
	}
	return nil
}

// OrgMemoryKind is what an organization memory is. v0.10.0 records note
// only. lesson is a later value of the same column.
type OrgMemoryKind string

// OrgMemoryNote is the only organization memory kind v0.10.0 stores.
const OrgMemoryNote OrgMemoryKind = "note"

// Valid reports whether k is empty, which means note, or note.
func (k OrgMemoryKind) Valid() bool { return k == "" || k == OrgMemoryNote }

// OrgMemory is one organization memory as the store reads it back: times
// in UTC to the microsecond, and Tags sorted. Scope is [ServerScope].
type OrgMemory struct {
	ID     string        `json:"id"`
	Scope  ScopeKey      `json:"-"`
	Key    string        `json:"key"`
	Body   string        `json:"body"`
	Tags   []string      `json:"tags,omitempty"`
	Kind   OrgMemoryKind `json:"kind"`
	Pinned bool          `json:"pinned,omitempty"`
	// Author first remembered this life of the row; UpdatedBy wrote it last.
	// A revive is a new remember (memory.create): the id stays and the rev
	// continues, and the author is the principal of that remember, as a
	// project memory's revive is.
	Author    string    `json:"author"`
	UpdatedBy string    `json:"updated_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Rev       Rev       `json:"rev"`

	// forgotten marks a tombstone, which only loadOrgMemory returns.
	forgotten bool
}

// NewOrgMemory is the input to [Control.RememberOrg].
type NewOrgMemory struct {
	// Scope empty means [ServerScope]. Any other key is refused.
	Scope ScopeKey
	Key   string
	Body  string
	// Kind empty means note. Any other value is refused.
	Kind OrgMemoryKind
	// Tags sets the tags; nil leaves a stored memory's tags alone and
	// gives a new one none, and an empty slice clears them.
	Tags *[]string
	// Pinned sets the pin; nil leaves a stored memory's pin alone and
	// leaves a new one unpinned.
	Pinned *bool
	// Rev is 0 to create the key, refused when it exists; otherwise the
	// stored memory's revision, which the write replaces. A forgotten
	// key is created again only with rev 0, which revives its row.
	Rev Rev
	// IdempotencyKey makes a retried remember return the first result.
	IdempotencyKey string
}

// OrgMemoryQuery selects organization memories for [Control.RecallOrg].
// Empty fields match everything. There is no scope: the read is the
// server key. It does not apply the audience; the caller does.
type OrgMemoryQuery struct {
	Key  string
	Tag  string
	Text string
	// Limit defaults to DefaultRecall and is capped at MaxPage.
	Limit int
}

// OrgMemoryConflictError refuses a remember or forget that names a
// revision other than the stored one. Current is the stored revision
// and By who wrote it. It wraps ErrConflict.
type OrgMemoryConflictError struct {
	Key          string
	Rev, Current Rev
	By           string
}

func (e *OrgMemoryConflictError) Error() string {
	if e.Rev == 0 {
		return fmt.Sprintf("organization memory %s exists at rev %d, written by %s", e.Key, e.Current, e.By)
	}
	return fmt.Sprintf("organization memory %s changed since rev %d (now rev %d by %s)", e.Key, e.Rev, e.Current, e.By)
}

// Unwrap makes errors.Is(err, ErrConflict) hold.
func (e *OrgMemoryConflictError) Unwrap() error { return ErrConflict }

// OrgMemoryNotFoundError says the organization memory Key is not there,
// or is a tombstone. It wraps ErrNotFound.
type OrgMemoryNotFoundError struct {
	Key string
}

func (e *OrgMemoryNotFoundError) Error() string {
	return fmt.Sprintf("organization memory %s not found", e.Key)
}

// Unwrap makes errors.Is(err, ErrNotFound) hold.
func (e *OrgMemoryNotFoundError) Unwrap() error { return ErrNotFound }

// OrgMemoryLimitError refuses a new organization memory past
// ControlLimits.OrgMemories, the most one principal may author at the
// server scope key. It wraps ErrInvalid.
type OrgMemoryLimitError struct {
	Principal string
	Max       int
}

func (e *OrgMemoryLimitError) Error() string {
	return fmt.Sprintf("%v: %s may hold at most %d organization memories", ErrInvalid, e.Principal, e.Max)
}

// Unwrap makes errors.Is(err, ErrInvalid) hold.
func (e *OrgMemoryLimitError) Unwrap() error { return ErrInvalid }

// normalize refuses, with ErrInvalid, an organization memory out of
// bounds or holding a secret, and gives it the server scope, kind note,
// and sorted, distinct tags. Sizes are the project store's limits.
func (in *NewOrgMemory) normalize(sizes Limits) error {
	if err := checkScopeKey(in.Scope); err != nil {
		return err
	}
	in.Scope = ServerScope()
	if !in.Kind.Valid() {
		return fmt.Errorf("%w: organization memory kind %q is not recorded; leave kind unset to record a note", ErrInvalid, in.Kind)
	}
	in.Kind = OrgMemoryNote
	if err := checkMemoryKey(in.Key, sizes.MemoryKeyLength); err != nil {
		return err
	}
	if err := checkText("body", in.Body, sizes.MemoryBody, true); err != nil {
		return err
	}
	if in.Tags != nil {
		tags := slices.Clone(*in.Tags)
		for _, tag := range tags {
			if len(tag) > sizes.MemoryTagLength || !memoryTagPattern.MatchString(tag) || !safetext.ValidLine(tag) {
				return fmt.Errorf("%w: memory tag must be 1-%d bytes without spaces, commas, or control or bidirectional characters",
					ErrInvalid, sizes.MemoryTagLength)
			}
		}
		slices.Sort(tags)
		tags = slices.Compact(tags)
		if len(tags) > sizes.MemoryTags {
			return fmt.Errorf("%w: a memory has at most %d tags, not %d", ErrInvalid, sizes.MemoryTags, len(tags))
		}
		in.Tags = &tags
	}
	if in.Rev < 0 {
		return fmt.Errorf("%w: rev %d is negative", ErrInvalid, in.Rev)
	}
	if err := validIdem(in.IdempotencyKey); err != nil {
		return err
	}
	return in.secrets()
}

// tags is in's tags, or none when it leaves them alone.
func (in *NewOrgMemory) tags() []string {
	if in.Tags == nil {
		return nil
	}
	return *in.Tags
}

// secrets refuses text that looks like a credential, with a [*SecretError].
func (in *NewOrgMemory) secrets() error {
	fields := []struct{ name, v string }{{"key", in.Key}, {"body", in.Body}}
	for _, tag := range in.tags() {
		fields = append(fields, struct{ name, v string }{"tag", tag})
	}
	for _, f := range fields {
		if found, ok := secretscan.Find(f.v); ok {
			return &SecretError{Field: f.name, Kind: found.Kind}
		}
	}
	return nil
}

// orgMemoryCols are the columns scanOrgMemory reads, in its order.
const orgMemoryCols = `m.id, m.scope_kind, m.scope_id, m.mem_key, m.body, m.pinned, m.kind, m.author, m.updated_by,
  m.created_at, m.updated_at, m.rev, m.deleted`

// scanOrgMemory scans orgMemoryCols into an OrgMemory. Tags are left
// for attachOrgTags.
func scanOrgMemory(sc scanner) (OrgMemory, error) {
	var m OrgMemory
	var kind, id string
	if err := sc.Scan(&m.ID, &kind, &id, &m.Key, &m.Body, &m.Pinned, &m.Kind, &m.Author, &m.UpdatedBy,
		&m.CreatedAt, &m.UpdatedAt, &m.Rev, &m.forgotten); err != nil {
		return OrgMemory{}, err
	}
	m.Scope = ScopeKey{Kind: kind, ID: id}
	m.CreatedAt, m.UpdatedAt = m.CreatedAt.UTC(), m.UpdatedAt.UTC()
	return m, nil
}

// queryOrgMemories reads the organization memories the query, which
// selects orgMemoryCols, returns, with their tags.
func queryOrgMemories(ctx context.Context, q querier, query string, args ...any) ([]OrgMemory, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("organization memories: %w", err)
	}
	var out []OrgMemory
	for rows.Next() {
		m, err := scanOrgMemory(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("organization memories: %w", err)
		}
		out = append(out, m)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("organization memories: %w", err)
	}
	return out, attachOrgTags(ctx, q, out)
}

// attachOrgTags fills Tags for each memory, sorted by the query.
func attachOrgTags(ctx context.Context, q querier, ms []OrgMemory) error {
	if len(ms) == 0 {
		return nil
	}
	at := make(map[string]int, len(ms))
	args := make([]any, len(ms))
	for i, m := range ms {
		at[m.ID] = i
		args[i] = m.ID
	}
	rows, err := q.QueryContext(ctx, `SELECT memory_id, tag FROM org_memory_tags WHERE memory_id IN (`+
		placeholders(1, len(args))+`) ORDER BY memory_id, tag`, args...)
	if err != nil {
		return fmt.Errorf("organization memory tags: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, tag string
		if err := rows.Scan(&id, &tag); err != nil {
			return fmt.Errorf("organization memory tags: %w", err)
		}
		if i, ok := at[id]; ok {
			ms[i].Tags = append(ms[i].Tags, tag)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("organization memory tags: %w", err)
	}
	return nil
}

// loadOrgMemory reads the organization memory with key, tombstone
// included, and reports whether there is one.
func loadOrgMemory(ctx context.Context, q querier, key string) (OrgMemory, bool, error) {
	scope := ServerScope()
	ms, err := queryOrgMemories(ctx, q, `SELECT `+orgMemoryCols+` FROM org_memories m
  WHERE m.scope_kind = $1 AND m.scope_id = $2 AND m.mem_key = $3`, scope.Kind, scope.ID, key)
	if err != nil || len(ms) == 0 {
		return OrgMemory{}, false, err
	}
	return ms[0], true, nil
}

// orgMemoryState is a memory as its events record it. A forget's after
// state keeps the key and rev and has an empty body.
func orgMemoryState(m OrgMemory) map[string]any {
	st := map[string]any{
		"scope_kind": m.Scope.Kind,
		"scope_id":   m.Scope.ID,
		"key":        m.Key,
		"kind":       m.Kind,
		"body":       m.Body,
		"rev":        m.Rev,
	}
	if m.Pinned {
		st["pinned"] = true
	}
	if len(m.Tags) > 0 {
		st["tags"] = m.Tags
	}
	return st
}

// orgResult is what a keyed remember or forget records for a repeat: the
// id and rev only.
type orgResult struct {
	ID  string `json:"id"`
	Rev Rev    `json:"rev"`
}

// orgRememberArgs identify a remember for its idempotency hash, after
// normalize has defaulted the scope and the kind and sorted the tags.
type orgRememberArgs struct {
	Key    string        `json:"key"`
	Body   string        `json:"body"`
	Kind   OrgMemoryKind `json:"kind"`
	Tags   *[]string     `json:"tags"`
	Pinned *bool         `json:"pinned"`
	Rev    Rev           `json:"rev"`
}

// orgForgetArgs identify a forget for its idempotency hash.
type orgForgetArgs struct {
	Key string `json:"key"`
	Rev Rev    `json:"rev"`
}

// replayOrg is replay for remember and forget. A repeat sets *out to the
// first result's id and rev, with the server scope and the request's key,
// and leaves every other field zero.
func replayOrg(ctx context.Context, w *wtx, idem, op string, args any, key string, out *OrgMemory) (bool, error) {
	var r orgResult
	done, err := replay(ctx, w, idem, op, args, &r)
	if done {
		*out = OrgMemory{ID: r.ID, Scope: ServerScope(), Key: key, Rev: r.Rev}
	}
	return done, err
}

// RememberOrg creates or replaces the organization memory with in's key
// and returns it. Rev 0 creates the key; any other Rev replaces the
// stored memory at that revision. Replacing it with what it holds changes
// nothing. A forgotten key is revived by rev 0, keeping its id and
// continuing its rev; the author is the principal of that remember.
//
// It refuses invalid input with ErrInvalid, text that looks like a
// credential with a [*SecretError], a new memory past
// ControlLimits.OrgMemories with an [*OrgMemoryLimitError], a Rev 0 on a
// live key or a stale Rev with an [*OrgMemoryConflictError], and a Rev on
// a key that is not there with ErrNotFound. With an IdempotencyKey, a
// repeat returns the first result's id and rev and writes nothing.
//
// The caller decides who may write. This store records actor as the
// author or the updater.
func (c *Control) RememberOrg(ctx context.Context, actor Actor, in NewOrgMemory) (OrgMemory, error) {
	if err := in.normalize(c.s.opts.Limits); err != nil {
		return OrgMemory{}, err
	}
	var out OrgMemory
	err := c.write(ctx, actor, func(w *cwtx) error {
		if err := w.allowOrg(ctx, opOrgMemory, OrgWrite); err != nil {
			return err
		}
		if done, err := replayOrg(ctx, w.wtx, in.IdempotencyKey, "org.remember", orgRememberArgs{
			Key: in.Key, Body: in.Body, Kind: in.Kind, Tags: in.Tags, Pinned: in.Pinned, Rev: in.Rev,
		}, in.Key, &out); done || err != nil {
			return err
		}
		cur, found, err := loadOrgMemory(ctx, w.tx, in.Key)
		if err != nil {
			return err
		}
		live := found && !cur.forgotten
		switch {
		case in.Rev == 0 && live:
			return &OrgMemoryConflictError{Key: in.Key, Current: cur.Rev, By: cur.UpdatedBy}
		case in.Rev != 0 && !live:
			return &OrgMemoryNotFoundError{Key: in.Key}
		case in.Rev != 0 && cur.Rev != in.Rev:
			return &OrgMemoryConflictError{Key: in.Key, Rev: in.Rev, Current: cur.Rev, By: cur.UpdatedBy}
		}
		switch {
		case in.Rev == 0 && found:
			out, err = w.reviveOrg(ctx, cur, in)
		case in.Rev == 0:
			out, err = w.insertOrg(ctx, in)
		default:
			out, err = w.replaceOrg(ctx, cur, in)
			if err == nil && out.Rev == cur.Rev {
				w.idem = nil
				return nil
			}
		}
		if err != nil {
			return err
		}
		return w.settle(orgResult{out.ID, out.Rev})
	})
	if err != nil {
		return OrgMemory{}, err
	}
	return out, nil
}

// checkOrgCap makes room for one more organization memory of w's actor
// under ControlLimits.OrgMemories, which counts the actor's live memories
// and tombstones alike, skipping the row except, which a revive turns
// live without adding a row. When live memories alone fill the cap it
// refuses with an [*OrgMemoryLimitError]; otherwise it deletes as many of
// the actor's oldest tombstones (by updated_at, then id) as the new
// memory needs. Pruning is bookkeeping and records no event.
func (w *cwtx) checkOrgCap(ctx context.Context, except string) error {
	p := w.actor.Principal
	scope := ServerScope()
	var live, dead int
	if err := w.tx.QueryRowContext(ctx, `SELECT COUNT(CASE WHEN NOT deleted THEN 1 END), COUNT(CASE WHEN deleted THEN 1 END)
  FROM org_memories WHERE author = $1 AND scope_kind = $2 AND scope_id = $3 AND id <> $4`,
		p, scope.Kind, scope.ID, except).Scan(&live, &dead); err != nil {
		return fmt.Errorf("count organization memories: %w", err)
	}
	if live >= w.lim.OrgMemories {
		return &OrgMemoryLimitError{Principal: p, Max: w.lim.OrgMemories}
	}
	excess := live + dead - w.lim.OrgMemories + 1
	if excess <= 0 {
		return nil
	}
	rows, err := w.tx.QueryContext(ctx, `SELECT id FROM org_memories
  WHERE author = $1 AND scope_kind = $2 AND scope_id = $3 AND deleted AND id <> $4
  ORDER BY updated_at, id LIMIT $5`, p, scope.Kind, scope.ID, except, excess)
	if err != nil {
		return fmt.Errorf("find forgotten organization memories: %w", err)
	}
	var ids []any
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("find forgotten organization memories: %w", err)
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("find forgotten organization memories: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	if err := w.touch(ctx, `DELETE FROM org_memories WHERE deleted AND id IN (`+placeholders(1, len(ids))+`)`, ids...); err != nil { //nolint:gosec // placeholders only; values are arguments
		return fmt.Errorf("prune forgotten organization memories: %w", err)
	}
	return nil
}

// insertOrg writes in as a new organization memory of w's actor.
func (w *cwtx) insertOrg(ctx context.Context, in NewOrgMemory) (OrgMemory, error) {
	if err := w.checkOrgCap(ctx, ""); err != nil {
		return OrgMemory{}, err
	}
	p := w.actor.Principal
	m := OrgMemory{ID: newMemoryID(), Scope: ServerScope(), Key: in.Key, Body: in.Body, Tags: in.tags(), Kind: OrgMemoryNote,
		Pinned: in.Pinned != nil && *in.Pinned, Author: p, UpdatedBy: p, CreatedAt: w.now, UpdatedAt: w.now, Rev: 1}
	if _, err := w.exec(ctx, `INSERT INTO org_memories
  (id, scope_kind, scope_id, mem_key, body, pinned, deleted, kind, author, updated_by, created_at, updated_at, rev)
  VALUES ($1, $2, $3, $4, $5, $6, FALSE, $7, $8, $9, $10, $11, $12)`,
		m.ID, m.Scope.Kind, m.Scope.ID, m.Key, m.Body, m.Pinned, string(m.Kind), p, p, w.now, w.now, m.Rev); err != nil {
		if isDuplicate(err) {
			return OrgMemory{}, fmt.Errorf("%w: organization memory %s: %w", errRetry, m.Key, err)
		}
		return OrgMemory{}, fmt.Errorf("insert organization memory: %w", err)
	}
	if err := w.insertOrgTags(ctx, m.ID, m.Tags); err != nil {
		return OrgMemory{}, err
	}
	return m, w.event(ctx, OpMemoryCreate, MemoryTarget(m.ID), nil, orgMemoryState(m))
}

// reviveOrg writes in over the tombstone cur, keeping its id and
// continuing its rev. The author is the principal remembering it now.
func (w *cwtx) reviveOrg(ctx context.Context, cur OrgMemory, in NewOrgMemory) (OrgMemory, error) {
	if err := w.checkOrgCap(ctx, cur.ID); err != nil {
		return OrgMemory{}, err
	}
	p := w.actor.Principal
	m := OrgMemory{ID: cur.ID, Scope: ServerScope(), Key: in.Key, Body: in.Body, Tags: in.tags(), Kind: OrgMemoryNote,
		Pinned: in.Pinned != nil && *in.Pinned, Author: p, UpdatedBy: p, CreatedAt: w.now, UpdatedAt: w.now, Rev: cur.Rev + 1}
	if err := w.updateOrg(ctx, cur, `deleted = FALSE, body = $1, pinned = $2, kind = $3, author = $4, updated_by = $5,
  created_at = $6, updated_at = $7`,
		m.Body, m.Pinned, string(m.Kind), p, p, w.now, w.now); err != nil {
		return OrgMemory{}, err
	}
	if err := w.insertOrgTags(ctx, m.ID, m.Tags); err != nil {
		return OrgMemory{}, err
	}
	before := cur
	before.Scope = ServerScope()
	return m, w.event(ctx, OpMemoryCreate, MemoryTarget(m.ID), orgMemoryState(before), orgMemoryState(m))
}

// insertOrgTags adds tags to the organization memory id.
func (w *cwtx) insertOrgTags(ctx context.Context, id string, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	var p params
	rows := make([]string, len(tags))
	for i, tag := range tags {
		rows[i] = "(" + p.add(id, tag) + ")"
	}
	if _, err := w.exec(ctx, `INSERT INTO org_memory_tags (memory_id, tag) VALUES `+strings.Join(rows, ", "), p.args...); err != nil {
		return fmt.Errorf("insert organization memory tags: %w", err)
	}
	return nil
}

// replaceOrg writes in over cur, which is at in's Rev. When nothing would
// change it returns cur and writes nothing. A change of the pin alone
// leaves updated_at and is recorded as memory.pin or memory.unpin.
func (w *cwtx) replaceOrg(ctx context.Context, cur OrgMemory, in NewOrgMemory) (OrgMemory, error) {
	m := cur
	m.Scope = ServerScope()
	m.Body = in.Body
	m.Kind = OrgMemoryNote
	if in.Tags != nil {
		m.Tags = *in.Tags
	}
	if in.Pinned != nil {
		m.Pinned = *in.Pinned
	}
	tagsChanged := !slices.Equal(cur.Tags, m.Tags)
	contentChanged := m.Body != cur.Body || tagsChanged
	if !contentChanged && m.Pinned == cur.Pinned {
		return cur, nil
	}
	m.UpdatedBy, m.Rev = w.actor.Principal, cur.Rev+1
	if contentChanged {
		m.UpdatedAt = w.now
	}
	if err := w.updateOrg(ctx, cur, `body = $1, pinned = $2, kind = $3, updated_by = $4, updated_at = $5`,
		m.Body, m.Pinned, string(m.Kind), m.UpdatedBy, m.UpdatedAt); err != nil {
		return OrgMemory{}, err
	}
	if tagsChanged {
		if _, err := w.exec(ctx, `DELETE FROM org_memory_tags WHERE memory_id = $1`, m.ID); err != nil {
			return OrgMemory{}, fmt.Errorf("replace organization memory tags: %w", err)
		}
		if err := w.insertOrgTags(ctx, m.ID, m.Tags); err != nil {
			return OrgMemory{}, err
		}
	}
	op := OpMemoryUpdate
	if !contentChanged {
		op = OpMemoryPin
		if !m.Pinned {
			op = OpMemoryUnpin
		}
	}
	cur.Scope = ServerScope()
	return m, w.event(ctx, op, MemoryTarget(m.ID), orgMemoryState(cur), orgMemoryState(m))
}

// updateOrg sets cur's columns as sets says, numbered from 1 for args,
// and raises its rev: a compare-and-swap on cur.Rev.
func (w *cwtx) updateOrg(ctx context.Context, cur OrgMemory, sets string, args ...any) error {
	n := len(args)
	query := fmt.Sprintf("UPDATE org_memories SET %s, rev = rev + 1 WHERE id = $%d AND rev = $%d", sets, n+1, n+2)
	changed, err := w.exec(ctx, query, append(args, cur.ID, cur.Rev)...)
	if err != nil {
		return fmt.Errorf("update organization memory: %w", err)
	}
	if changed == 0 {
		return fmt.Errorf("%w: organization memory %s moved", errRetry, cur.Key)
	}
	return nil
}

// ForgetOrg deletes the organization memory key and returns it as it was,
// at the revision the forget gave it. Rev 0 deletes whatever is stored;
// any other must be the stored revision. The row stays as a tombstone,
// its body, tags and pin cleared, so the key's revisions keep rising when
// it is remembered again. The event's after state has an empty body.
// With an idempotency key, a repeat returns the first result's id and rev.
func (c *Control) ForgetOrg(ctx context.Context, actor Actor, key string, rev Rev, idem string) (OrgMemory, error) {
	if err := checkMemoryKey(key, maxMemoryName); err != nil {
		return OrgMemory{}, err
	}
	if rev < 0 {
		return OrgMemory{}, fmt.Errorf("%w: rev %d is negative", ErrInvalid, rev)
	}
	if err := validIdem(idem); err != nil {
		return OrgMemory{}, err
	}
	var out OrgMemory
	err := c.write(ctx, actor, func(w *cwtx) error {
		if err := w.allowOrg(ctx, opOrgMemory, OrgWrite); err != nil {
			return err
		}
		if done, err := replayOrg(ctx, w.wtx, idem, "org.forget", orgForgetArgs{key, rev}, key, &out); done || err != nil {
			return err
		}
		cur, found, err := loadOrgMemory(ctx, w.tx, key)
		switch {
		case err != nil:
			return err
		case !found || cur.forgotten:
			return &OrgMemoryNotFoundError{Key: key}
		case rev != 0 && cur.Rev != rev:
			return &OrgMemoryConflictError{Key: key, Rev: rev, Current: cur.Rev, By: cur.UpdatedBy}
		}
		if _, err := w.exec(ctx, `DELETE FROM org_memory_tags WHERE memory_id = $1`, cur.ID); err != nil {
			return fmt.Errorf("forget organization memory: %w", err)
		}
		out = cur
		out.Scope = ServerScope()
		out.UpdatedBy, out.UpdatedAt, out.Rev = w.actor.Principal, w.now, cur.Rev+1
		if err := w.updateOrg(ctx, cur, `deleted = TRUE, body = '', pinned = FALSE, updated_by = $1, updated_at = $2`,
			out.UpdatedBy, out.UpdatedAt); err != nil {
			return err
		}
		after := out
		after.Body, after.Tags, after.Pinned = "", nil, false
		after.Scope = ServerScope()
		cur.Scope = ServerScope()
		if err := w.event(ctx, OpMemoryForget, MemoryTarget(cur.ID), orgMemoryState(cur), orgMemoryState(after)); err != nil {
			return err
		}
		return w.settle(orgResult{out.ID, out.Rev})
	})
	if err != nil {
		return OrgMemory{}, err
	}
	return out, nil
}

// PinOrg pins or unpins the organization memory key and returns it. A pin
// raises its revision and leaves its updated time. Pinning a memory that
// is already in that state changes nothing. A key that is not there, or
// is a tombstone, is ErrNotFound.
func (c *Control) PinOrg(ctx context.Context, actor Actor, key string, pinned bool) (OrgMemory, error) {
	if err := checkMemoryKey(key, maxMemoryName); err != nil {
		return OrgMemory{}, err
	}
	var out OrgMemory
	err := c.write(ctx, actor, func(w *cwtx) error {
		if err := w.allowOrg(ctx, opOrgMemory, OrgWrite); err != nil {
			return err
		}
		cur, found, err := loadOrgMemory(ctx, w.tx, key)
		switch {
		case err != nil:
			return err
		case !found || cur.forgotten:
			return &OrgMemoryNotFoundError{Key: key}
		case cur.Pinned == pinned:
			out = cur
			out.Scope = ServerScope()
			return nil
		}
		out = cur
		out.Scope = ServerScope()
		out.Pinned, out.UpdatedBy, out.Rev = pinned, w.actor.Principal, cur.Rev+1
		if err := w.updateOrg(ctx, cur, `pinned = $1, updated_by = $2`, pinned, out.UpdatedBy); err != nil {
			return err
		}
		op := OpMemoryPin
		if !pinned {
			op = OpMemoryUnpin
		}
		cur.Scope = ServerScope()
		return w.event(ctx, op, MemoryTarget(cur.ID), orgMemoryState(cur), orgMemoryState(out))
	})
	if err != nil {
		return OrgMemory{}, err
	}
	return out, nil
}

// RecallOrg returns the live organization memories that match q, pinned
// first and then newest first, and how many more matched past q's limit.
// It does not apply an audience: a caller that must hide the rows returns
// an empty result itself. Tombstones are skipped.
func (c *Control) RecallOrg(ctx context.Context, q OrgMemoryQuery) ([]OrgMemory, int, error) {
	for _, f := range []struct{ name, v string }{{"key", q.Key}, {"tag", q.Tag}, {"text", q.Text}} {
		if err := checkLine(f.name, f.v, maxQueryText, false); err != nil {
			return nil, 0, err
		}
	}
	scope := ServerScope()
	p := params{args: []any{scope.Kind, scope.ID}}
	where := `WHERE NOT m.deleted AND m.scope_kind = $1 AND m.scope_id = $2`
	if q.Key != "" {
		where += ` AND m.mem_key = ` + p.add(q.Key)
	}
	if q.Tag != "" {
		where += ` AND m.id IN (SELECT memory_id FROM org_memory_tags WHERE tag = ` + p.add(q.Tag) + `)`
	}
	if q.Text != "" {
		like := p.add("%" + likeEscaper.Replace(strings.ToLower(q.Text)) + "%")
		where += ` AND (LOWER(m.mem_key) LIKE ` + like + ` ESCAPE '\' OR LOWER(m.body) LIKE ` + like + ` ESCAPE '\')`
	}
	args := p.args
	limit := clampLimit(q.Limit, DefaultRecall, MaxPage)
	tx, end, err := c.s.beginRead(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("recall organization memories: %w", err)
	}
	defer end()
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_memories m `+where, args...).Scan(&total); err != nil { //nolint:gosec // constant clauses; values are placeholders
		return nil, 0, fmt.Errorf("recall organization memories: %w", err)
	}
	ms, err := queryOrgMemories(ctx, tx, `SELECT `+orgMemoryCols+` FROM org_memories m `+where+ //nolint:gosec // constant clauses; values are placeholders
		` ORDER BY m.pinned DESC, m.updated_at DESC, m.id LIMIT `+placeholder(len(args)+1), append(args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	return ms, max(total-len(ms), 0), nil
}

// PinnedOrg returns up to limit pinned organization memories of kind
// note, newest first. limit 0 returns none. The caller has already
// decided the project may see them; this read stays bounded by limit.
func (c *Control) PinnedOrg(ctx context.Context, limit int) ([]OrgMemory, error) {
	if limit <= 0 {
		return nil, nil
	}
	if limit > MaxPage {
		limit = MaxPage
	}
	scope := ServerScope()
	tx, end, err := c.s.beginRead(ctx)
	if err != nil {
		return nil, fmt.Errorf("pinned organization memories: %w", err)
	}
	defer end()
	return queryOrgMemories(ctx, tx, `SELECT `+orgMemoryCols+` FROM org_memories m
  WHERE NOT m.deleted AND m.pinned AND m.kind = $1 AND m.scope_kind = $2 AND m.scope_id = $3
  ORDER BY m.updated_at DESC, m.id LIMIT $4`, string(OrgMemoryNote), scope.Kind, scope.ID, limit)
}
