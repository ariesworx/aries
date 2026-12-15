package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ariesworx/aries/internal/logs"
)

// The control store (design §15). One server serves many projects, each
// in a schema of its own with a [Store] of its own. What belongs to the
// server rather than to a project lives in one more schema, the control
// store's: the projects, the principals, their public SSH keys, and which
// principal may reach which project, as a member or an admin.
//
// Control is a Store over that schema: it has the same single writer,
// retry loop and event log, and other migrations (controlmigrations). Each of its writes is authorized inside
// its transaction (control_authz.go) and appends an event, so every
// grant, revocation and key change is history.

// ControlOptions configure a [Control]. The zero value is usable, and
// names no server admin, so nothing can be written.
type ControlOptions struct {
	// Admins are the server admins: the principals who may make every
	// change. Project admins, a role in the store, may make some
	// (control_authz.go). None may be a [Reserved] name. They come from
	// ariesd's config file, so nothing over the protocol makes one.
	Admins []string
	// RecordMachine is [Options.RecordMachine], for the machines the
	// control store keeps: its event log's, keys' and sign-ins'.
	RecordMachine func(name string) (string, error)
	// Progress is [Options.Progress].
	Progress func()
	// IdemWindow is [Options.IdemWindow], for organization memory's
	// idempotency keys: how long one replays its request, and when
	// PruneResults clears its stored result. Default
	// [DefaultIdemWindow].
	IdemWindow time.Duration
	// Limits bound the rows the store holds. Zero fields take
	// [DefaultControlLimits].
	Limits ControlLimits
	// MemoryLimits are the size limits an organization memory shares
	// with a project memory: body, key and tags. Zero fields take
	// [DefaultLimits]. The count is [ControlLimits.OrgMemories], not
	// [Limits.Memories]. The daemon passes the same limits it gives
	// each project store.
	MemoryLimits Limits
	// InviteTTL is how long an invitation stays open unused
	// ([Control.Invite]), from [MinInviteTTL] to [MaxInviteTTL]. Zero
	// takes [DefaultInviteTTL].
	InviteTTL time.Duration
	// Now is the server clock. Default time.Now.
	Now func() time.Time
	// Clock, when set, is the server clock in place of Now, as
	// [Options.Clock] is.
	Clock *Clock
	// Logger receives a failed reload of the key index, and the warning that AllowUnsafeAccount let an
	// unsafe account through. Default discards.
	Logger *slog.Logger
	// AllowUnsafeAccount opens the store even when the database account
	// is unsafe, as [Options.AllowUnsafeAccount] does.
	AllowUnsafeAccount bool
	// MaxAttempts bounds retries of a write that loses to a concurrent
	// transaction. Default 5.
	MaxAttempts int
	// Readers caps the read pool. Default 8.
	Readers int
	// Tracer, when set, is told where a write's time goes, as
	// [Options.Tracer] is.
	Tracer Tracer
	// Operator marks a store opened by a command the operator runs on
	// the server (`ariesd control init`), not by the daemon: its writes
	// by [OperatorPrincipal] are allowed as a server admin's are, and
	// [OpenControl] makes the schema the DSN names if it does not exist. The
	// daemon never sets it, so no connection gains anything from the
	// name, which is reserved besides. Such a store takes no writer's
	// lock, so that it may run beside the daemon (fence.go).
	Operator bool
	// ReadOnly opens the control store to read it beside the daemon, as
	// [Options.ReadOnly] does a project's: no writer's lock, no
	// migration, and every write refused with [ErrReadOnly].
	ReadOnly bool
	// Principals, when set, is told the name of every principal the
	// store knows, disabled ones and Admins included: when the store
	// opens, and after a write or a reload only when that set grew.
	// Principals are never deleted, so the set only grows, bounded by
	// principals_per_server and Admins. The daemon gives it to its
	// journal, which scrubs those names from free text
	// (handle.Journal.SetPrincipals). It is called with the store's
	// writer held and the index's lock not held, so it may read the
	// index and log; it must not write to this store. names is its own.
	Principals func(names []string)
}

// Control is the server's control store: projects, principals, their
// keys and memberships. It is safe for concurrent use. [OpenControl]
// returns one, and [Control.Close] releases it.
//
// Writes name their [Actor] and are authorized in the store: a refusal
// is an [*AccessError]. Reads are not guarded; the caller decides who may
// list what.
type Control struct {
	// s is a Store on the control database, used for its writer, read
	// pool and event log. None of its issue methods apply.
	s   *Store
	lim ControlLimits
	// inviteTTL is ControlOptions.InviteTTL, or its default.
	inviteTTL time.Duration
	log       *slog.Logger
	// operator is ControlOptions.Operator.
	operator bool

	// wmu serializes writes from the transaction's start until the index
	// has taken its change, so the index changes in commit order: a key
	// added and then removed is never left in it.
	wmu sync.Mutex
	// ix answers AuthorizedKey and Access from memory.
	ix index
	// elsewhere, when set, names the principal of a key the store holds
	// no row for (KeysElsewhere).
	elsewhere atomic.Pointer[func(fingerprint string) (principal string, ok bool)]
	// tellNames is ControlOptions.Principals, and told how many names it
	// was last told, -1 before the first time. told is guarded by wmu.
	tellNames func(names []string)
	told      int
}

// tellPrincipals tells ControlOptions.Principals every principal's
// name, the config file's admins too, when the set grew since it was
// last told. The caller holds wmu, or is opening the store, and does
// not hold the index's lock.
func (c *Control) tellPrincipals() {
	if c.tellNames == nil {
		return
	}
	// Counted first, so that a write that adds no principal, the most
	// of them, copies nothing.
	c.ix.mu.RLock()
	n := len(c.ix.kinds)
	var admins []string
	for _, name := range c.s.opts.Admins {
		if _, ok := c.ix.kinds[name]; !ok && !slices.Contains(admins, name) {
			admins = append(admins, name)
		}
	}
	n += len(admins)
	if n == c.told {
		c.ix.mu.RUnlock()
		return
	}
	names := make([]string, 0, n)
	for name := range c.ix.kinds {
		names = append(names, name)
	}
	c.ix.mu.RUnlock()
	c.told = n
	c.tellNames(append(names, admins...))
}

// KeysElsewhere tells the store of keys that belong to a principal
// though it holds no row for them: owner returns the principal of the
// key with a fingerprint, and false for a key it does not know. A key
// belongs to one principal, so [Control.AddKey] and
// [Control.AddPrincipal] then refuse such a key for any other principal,
// with the [*TakenError] of a key another principal has, after the
// checks of who may add one.
//
// ariesd gives it the keys of the authorized_keys file its operator
// maintains by hand. sshd reads the keys file written from this store
// before that file (design §14, decision 26), so a key of that file
// added here under another name would sign its owner in as someone
// else. The operator's `ariesd control init`, which imports that file,
// sets none.
//
// owner runs inside a write, which may be retried: it must be fast, safe
// for concurrent use, and give the same answer again.
func (c *Control) KeysElsewhere(owner func(fingerprint string) (principal string, ok bool)) {
	c.elsewhere.Store(&owner)
}

// OpenControl connects to the control store's schema named in dsn (a
// postgres:// URL, dsn.go), checks the server and the role as [Open]
// does, applies pending migrations and loads the index. ctx bounds only
// the opening; the caller must Close the store.
//
// OpenControl refuses, with [ErrInvalid], a dsn that names no database,
// a schema that does not exist (unless opts.Operator is set, when it
// makes it), an invalid admin or limit in opts, and a schema that holds a
// project. It refuses a server older than Postgres [version.PostgresMin]
// with a [*ServerVersionError], an unsafe role with an
// [*UnsafeAccountError] unless opts.AllowUnsafeAccount is set, and a
// schema a newer binary migrated with [ErrSchemaTooNew].
func OpenControl(ctx context.Context, dsn string, opts ControlOptions) (*Control, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	var c *Control
	_, err := openOwn(ctx, dsn, max(opts.Readers, DefaultReaders)+1, func(db *DB, schema string) (*Store, error) {
		var err error
		c, err = db.openControl(ctx, schema, opts)
		if err != nil {
			return nil, err
		}
		return c.s, nil
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// OpenControl opens the control store in schema, on db's connections, as
// the package's OpenControl does for the schema of a DSN, and refuses
// what that refuses. The caller must Close it before db.
func (db *DB) OpenControl(ctx context.Context, schema string, opts ControlOptions) (*Control, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	return db.openControl(ctx, schema, opts)
}

// validate refuses, with ErrInvalid, a negative limit and an invitation
// lifetime out of its bounds.
func (opts ControlOptions) validate() error {
	if err := opts.Limits.Validate(); err != nil {
		return err
	}
	if ttl := opts.InviteTTL; ttl != 0 && (ttl < MinInviteTTL || ttl > MaxInviteTTL) {
		return fmt.Errorf("%w: invite_ttl %s must be from %s to %s", ErrInvalid, ttl, MinInviteTTL, MaxInviteTTL)
	}
	return nil
}

// openControl is DB.OpenControl, with opts checked.
func (db *DB) openControl(ctx context.Context, schema string, opts ControlOptions) (*Control, error) {
	s, err := db.open(ctx, schema, Options{
		Admins: opts.Admins, Now: opts.Now, Clock: opts.Clock, Logger: opts.Logger, AllowUnsafeAccount: opts.AllowUnsafeAccount,
		MaxAttempts: opts.MaxAttempts, Readers: opts.Readers, Tracer: opts.Tracer, ReadOnly: opts.ReadOnly,
		Limits: opts.MemoryLimits, RecordMachine: opts.RecordMachine, Progress: opts.Progress, IdemWindow: opts.IdemWindow,
	}, controlSchema, opts.Operator)
	if err != nil {
		return nil, err
	}
	c := &Control{s: s, lim: opts.Limits.withDefaults(), inviteTTL: cmp.Or(opts.InviteTTL, DefaultInviteTTL), log: s.opts.Logger,
		operator: opts.Operator, tellNames: opts.Principals, told: -1}
	// The control store's own log keeps handles too, from its index,
	// which it holds before any write is made.
	s.names = nameMap{n: c}
	if err := c.load(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return c, nil
}

// Close closes the connections. It is safe to call more than once; every
// call returns the first one's error.
func (c *Control) Close() error { return c.s.Close() }

// Ping checks that the database answers, as [Store.Ping] does.
func (c *Control) Ping(ctx context.Context) error { return c.s.Ping(ctx) }

// Now reads the server clock (ControlOptions.Now), in UTC to the
// microsecond.
func (c *Control) Now() time.Time { return c.s.now() }

// Limits returns the limits in force.
func (c *Control) Limits() ControlLimits { return c.lim }

// Events returns up to limit events of the control database with seq
// greater than after, in order; limit 0 means 100, and it is capped at
// 1,000. A target is a project id, a principal name, a key fingerprint,
// or PROJECT/PRINCIPAL for a membership.
func (c *Control) Events(ctx context.Context, after int64, limit int) ([]Event, error) {
	return c.s.Events(ctx, after, limit)
}

// cwtx is one attempt at a control write: the store's write transaction,
// with the control store's limits and the changes the attempt makes to
// the index.
type cwtx struct {
	*wtx
	lim ControlLimits
	// inviteTTL is how long an invitation stays open.
	inviteTTL time.Duration
	// admins reports whether the config file names a principal a server
	// admin (Control.ConfigAdmin): what protects it as a target.
	admins func(string) bool
	// configAdmins are the principals the config file names server
	// admins.
	configAdmins []string
	// index holds the changes to apply to the index, in order, once the
	// attempt commits.
	index []func(*index)
	// elsewhere is Control.elsewhere, or nil.
	elsewhere func(fingerprint string) (principal string, ok bool)
	// operator is set for a write of the operator's `ariesd control
	// init` (ControlOptions.Operator), whose keys are imported.
	operator bool
}

// indexed records a change for the index to take when the attempt
// commits.
func (w *cwtx) indexed(fn func(*index)) { w.index = append(w.index, fn) }

// write runs fn through the store's write loop as actor, so fn must be
// safe to rerun, and then applies the changes fn made to the index.
//
// In the operator's store (ControlOptions.Operator) the operator's
// principal writes as a server admin does: the equivalent of
// [Store.ImportIssue]'s exemption, for `ariesd control init`.
//
// A write that fails, rather than being refused, may have committed all
// the same (a connection lost during COMMIT does not say), so the index
// is then read again from the database: a removed key must not stay
// authorized because its removal's reply was lost.
func (c *Control) write(ctx context.Context, actor Actor, fn func(*cwtx) error) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	var changes []func(*index)
	err := c.s.write(ctx, actor, func(w *wtx) error {
		changes = nil
		switch {
		case c.operator && actor.Principal == OperatorPrincipal:
			w.admin = true
		case w.admin:
			// Named in the config file. Disabled wins (decision 20),
			// read here so that it holds when the write commits.
			switch p, err := readPrincipal(ctx, w.tx, actor.Principal); {
			case errors.Is(err, ErrNotFound):
			case err != nil:
				return err
			default:
				w.admin = p.State == PrincipalActive
			}
		}
		cw := &cwtx{wtx: w, lim: c.lim, inviteTTL: c.inviteTTL, admins: c.ConfigAdmin, configAdmins: c.s.opts.Admins,
			operator: c.operator && actor.Principal == OperatorPrincipal}
		if fn := c.elsewhere.Load(); fn != nil {
			cw.elsewhere = *fn
		}
		if err := fn(cw); err != nil {
			return err
		}
		changes = cw.index
		return nil
	})
	switch {
	case err == nil:
		if len(changes) > 0 {
			c.ix.mu.Lock()
			for _, change := range changes {
				change(&c.ix)
			}
			c.ix.mu.Unlock()
			c.tellPrincipals()
		}
	case !refusal(err):
		// The caller's ctx may be what failed the write; the reload gets
		// its own.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if lerr := c.load(rctx); lerr != nil {
			c.log.ErrorContext(ctx, "reload of the control index failed; it may be stale until ariesd restarts", "event", logs.ControlIndexStale, "err", lerr)
		}
	}
	return err
}

// refusal reports whether err is the store refusing a request, which
// wrote nothing, rather than a failure.
func refusal(err error) bool {
	for _, e := range []error{ErrNotFound, ErrConflict, ErrExists, ErrInvalid, ErrForbidden, ErrBusy} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// index is what the daemon asks the control store on every handshake
// and every issue write, in memory: the keys, the active principals, the
// projects and the roles. A handshake checks the key that signed in, and
// a project's store asks who its admins are on each write, so neither
// answer may cost a database read (design §15.2, §15.3). The file of
// keys the daemon writes for sshd is built from it too.
type index struct {
	mu sync.RWMutex
	// byFingerprint holds every key, of disabled principals too.
	byFingerprint map[string]indexedKey
	// active holds the principals whose state is active, and disabled
	// those whose state is disabled. A name in neither has no row.
	active, disabled map[string]bool
	// kinds holds each principal's kind, disabled ones included. A name
	// absent from it has no row.
	kinds map[string]PrincipalKind
	// handles holds each principal's handle by its name, and names each
	// name by its handle (Control.Handle, Control.HandleName).
	handles, names map[string]string
	// projects holds every project, in every state, by id.
	projects map[string]Project
	// roles holds every membership, of disabled principals and of
	// projects in every state too.
	roles map[membership]Role
	// orgAdmins holds the principals who have the org-admin role,
	// disabled ones included. IsOrgAdmin also requires that the
	// principal is not disabled.
	orgAdmins map[string]bool
	// audience holds the project ids allowed to read organization memory.
	audience map[string]bool
	// coordinators holds who holds the role @coordinators in each
	// project, disabled principals included. IsCoordinator also requires
	// that the principal is active and still a member.
	coordinators map[membership]bool
	// identities holds every identity, for the status report's counts.
	identities map[int64]indexedIdentity
	// tokens holds the access tokens of the sign-ins not ended, by hash,
	// with their grants: what a connection that presents a token is
	// checked against.
	tokens map[string]Grant
}

// membership names one principal in one project.
type membership struct{ principal, project string }

// indexedKey is a key in the index: its principal, its text, and its
// end, zero for none.
type indexedKey struct {
	principal, key string
	end            time.Time
}

// ended reports whether k has an end and now is at or past it.
func (k indexedKey) ended(now time.Time) bool { return !k.end.IsZero() && !now.Before(k.end) }

// wire is k as a PrincipalKey with Fingerprint, Principal, Key and
// ExpiresAt set.
func (k indexedKey) wire(fingerprint string) PrincipalKey {
	out := PrincipalKey{Fingerprint: fingerprint, Principal: k.principal, Key: k.key}
	if !k.end.IsZero() {
		end := k.end
		out.ExpiresAt = &end
	}
	return out
}

// AuthorizedKey returns the principal a public key authenticates and the
// key in authorized_keys form (its type and base64, nothing else), for
// the fingerprint [golang.org/x/crypto/ssh.FingerprintSHA256] gives. It
// answers only for a key of an active principal that has not ended on
// the store's clock: ok is false for a key that is unknown, removed or
// past its end, or whose principal is disabled.
//
// It reads memory only, never the database, so every handshake can ask
// it. The index is loaded when the
// store opens and follows this store's writes; a change another process
// makes to the database is not seen until [Control.Reload] or the next
// open.
func (c *Control) AuthorizedKey(fingerprint string) (principal, key string, ok bool) {
	now := c.Now()
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	k, found := c.ix.byFingerprint[fingerprint]
	if !found || !c.ix.active[k.principal] || k.ended(now) {
		return "", "", false
	}
	return k.principal, k.key, true
}

// DisabledKey is [Control.AuthorizedKey] for the keys it does not
// answer for because their principal is disabled: it returns the
// principal and the key only then. The daemon refuses a key it proves
// as its principal's being disabled, rather than as a key it does not
// know. It reads memory only.
func (c *Control) DisabledKey(fingerprint string) (principal, key string, ok bool) {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	k, found := c.ix.byFingerprint[fingerprint]
	if !found || !c.ix.disabled[k.principal] {
		return "", "", false
	}
	return k.principal, k.key, true
}

// AuthorizedKeys returns every key [Control.AuthorizedKey] answers for,
// the keys of the active principals that have not ended, by principal
// and then fingerprint: what the daemon writes sshd's keys file from.
// Only Fingerprint, Principal, Key and ExpiresAt are set. It reads
// memory only, as AuthorizedKey does.
func (c *Control) AuthorizedKeys() []PrincipalKey {
	now := c.Now()
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	var out []PrincipalKey
	for fp, k := range c.ix.byFingerprint {
		if c.ix.active[k.principal] && !k.ended(now) {
			out = append(out, k.wire(fp))
		}
	}
	slices.SortFunc(out, func(a, b PrincipalKey) int {
		return cmp.Or(strings.Compare(a.Principal, b.Principal), strings.Compare(a.Fingerprint, b.Fingerprint))
	})
	return out
}

// EndedKey reports whether the key with a fingerprint is one the store
// holds and whose end has passed on the store's clock, and if so whose
// it is and when it ended: what a refusal of that key says. It reads
// memory only, as AuthorizedKey does.
func (c *Control) EndedKey(fingerprint string) (principal string, end time.Time, ok bool) {
	now := c.Now()
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	k, found := c.ix.byFingerprint[fingerprint]
	if !found || !k.ended(now) {
		return "", time.Time{}, false
	}
	return k.principal, k.end, true
}

// KeyEnds returns, on the store's clock, the keys whose end has passed
// and that the store still holds, by fingerprint, with Fingerprint,
// Principal, Key and ExpiresAt set; and next, the earliest end still to
// come, or the zero time when no key has one. The daemon closes the
// connections the first signed in, and sets a timer for next. It reads
// memory only, as AuthorizedKey does.
func (c *Control) KeyEnds() (ended []PrincipalKey, next time.Time) {
	now := c.Now()
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	for fp, k := range c.ix.byFingerprint {
		switch {
		case k.end.IsZero():
		case k.ended(now):
			ended = append(ended, k.wire(fp))
		case next.IsZero() || k.end.Before(next):
			next = k.end
		}
	}
	slices.SortFunc(ended, func(a, b PrincipalKey) int { return strings.Compare(a.Fingerprint, b.Fingerprint) })
	return ended, next
}

// Access is what a principal may do in a project, as [Control.Access]
// reads it from memory.
type Access struct {
	// Project is the project, when Active or Archived.
	Project Project
	// Active reports whether the project exists and is active. A project
	// that is unknown or still being created is served to no one.
	Active bool
	// Archived reports whether the project exists and is archived: it is
	// served read-only, to whoever an active one would be (decision 103).
	Archived bool
	// Role is what the principal is in the project: RoleAdmin for a
	// server admin and for an active principal whose role there is
	// admin, RoleMember for an active member, and empty for anyone else.
	// A disabled principal has none, a server admin included (decision
	// 20). It does not depend on Active.
	Role Role
	// Disabled reports whether the principal has a row that is disabled.
	Disabled bool
}

// Access reports whether project is active and what principal is in it:
// the one check of a handshake, and of a project store's admin rights
// ([Options.IsAdmin]). It reads memory only, as [Control.AuthorizedKey]
// does, and follows this store's writes the same way.
func (c *Control) Access(principal, project string) Access {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	var a Access
	if p, ok := c.ix.projects[project]; ok {
		switch p.State {
		case ProjectActive:
			a.Project, a.Active = p, true
		case ProjectArchived:
			a.Project, a.Archived = p, true
		}
	}
	switch {
	case c.ix.disabled[principal]:
		a.Disabled = true
	case c.ConfigAdmin(principal):
		a.Role = RoleAdmin
	case c.ix.active[principal]:
		a.Role = c.ix.roles[membership{principal, project}]
	}
	return a
}

// setKind records name's kind. The map is made when a write lands
// before the index was loaded, which does not happen for a store that
// opened.
func (ix *index) setKind(name string, k PrincipalKind) {
	if ix.kinds == nil {
		ix.kinds = map[string]PrincipalKind{}
	}
	ix.kinds[name] = k
}

// setHandle records name's handle. The maps are made when a write lands
// before the index was loaded, as setKind's is.
func (ix *index) setHandle(name, h string) {
	if ix.handles == nil {
		ix.handles, ix.names = map[string]string{}, map[string]string{}
	}
	ix.handles[name], ix.names[h] = h, name
}

// Handle returns the handle the event log keeps for name, from memory,
// and false when name has no row: a server admin the config file names
// without one, or a name that is no principal's. It is the control
// store's half of [Names], which a project's store is given.
func (c *Control) Handle(name string) (string, bool) {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	h, ok := c.ix.handles[name]
	return h, ok
}

// HandleName returns the principal whose handle h is, from memory, and
// false when it is nobody's.
func (c *Control) HandleName(h string) (string, bool) {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	name, ok := c.ix.names[h]
	return name, ok
}

// Kind returns the kind of principal, from memory, and whether the
// control store has a row for it. A server admin the config file names
// who has no row is not known. It reads memory only, as [Control.Access]
// does, and follows this store's writes the same way.
func (c *Control) Kind(name string) (PrincipalKind, bool) {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	k, ok := c.ix.kinds[name]
	return k, ok
}

// Standing reports what the server knows of principal whatever project
// it asks for: known, when it has a row or the config file names it a
// server admin, and disabled, when its row is disabled. A principal that
// is not known, or is disabled, is let into no project, so the daemon
// can refuse its connection before a hello names one. It reads memory
// only, as [Control.Access] does.
func (c *Control) Standing(principal string) (known, disabled bool) {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	if c.ix.disabled[principal] {
		return true, true
	}
	return c.ix.active[principal] || c.ConfigAdmin(principal), false
}

// ActiveProjects returns how many projects are active, from memory.
func (c *Control) ActiveProjects() int {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	n := 0
	for _, p := range c.ix.projects {
		if p.State == ProjectActive {
			n++
		}
	}
	return n
}

// Reload reads the index again from the database, so that it holds what
// another process wrote: `ariesd control init` run beside the daemon.
// It waits for a write in progress, so no change of this store's is
// lost.
func (c *Control) Reload(ctx context.Context) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.load(ctx)
}

// load replaces the index with what the database holds, read in one
// snapshot. The caller holds wmu, or is OpenControl.
func (c *Control) load(ctx context.Context) error {
	q, end, err := c.s.beginRead(ctx)
	if err != nil {
		return err
	}
	defer end()
	active, disabled := map[string]bool{}, map[string]bool{}
	kinds := map[string]PrincipalKind{}
	handles, names := map[string]string{}, map[string]string{}
	krows, err := q.QueryContext(ctx, `SELECT name, state, kind, handle FROM principals`)
	if err != nil {
		return fmt.Errorf("load index: %w", err)
	}
	defer func() { _ = krows.Close() }()
	for krows.Next() {
		var name, state, kind, h string
		if err := krows.Scan(&name, &state, &kind, &h); err != nil {
			return fmt.Errorf("load index: %w", err)
		}
		kinds[name] = PrincipalKind(kind)
		handles[name], names[h] = h, name
		switch PrincipalState(state) {
		case PrincipalActive:
			active[name] = true
		case PrincipalDisabled:
			disabled[name] = true
		}
	}
	if err := krows.Err(); err != nil {
		return fmt.Errorf("load index: %w", err)
	}
	rows, err := q.QueryContext(ctx, `SELECT fingerprint, principal, "key", expires_at FROM principal_keys`)
	if err != nil {
		return fmt.Errorf("load index: %w", err)
	}
	defer func() { _ = rows.Close() }()
	keys := map[string]indexedKey{}
	for rows.Next() {
		var fp string
		var k indexedKey
		var end sql.NullTime
		if err := rows.Scan(&fp, &k.principal, &k.key, &end); err != nil {
			return fmt.Errorf("load index: %w", err)
		}
		if end.Valid {
			k.end = end.Time.UTC()
		}
		keys[fp] = k
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("load index: %w", err)
	}
	projects, roles, err := loadProjects(ctx, q)
	if err != nil {
		return fmt.Errorf("load index: %w", err)
	}
	identities, err := loadIdentities(ctx, q)
	if err != nil {
		return fmt.Errorf("load index: %w", err)
	}
	tokens, err := loadTokens(ctx, q)
	if err != nil {
		return fmt.Errorf("load index: %w", err)
	}
	orgAdmins, audience, err := loadOrgScope(ctx, q)
	if err != nil {
		return fmt.Errorf("load index: %w", err)
	}
	coordinators, err := loadCoordinators(ctx, q)
	if err != nil {
		return fmt.Errorf("load index: %w", err)
	}
	c.ix.mu.Lock()
	c.ix.byFingerprint, c.ix.active, c.ix.disabled, c.ix.projects, c.ix.roles = keys, active, disabled, projects, roles
	c.ix.identities, c.ix.tokens, c.ix.kinds = identities, tokens, kinds
	c.ix.handles, c.ix.names = handles, names
	c.ix.orgAdmins, c.ix.audience, c.ix.coordinators = orgAdmins, audience, coordinators
	c.ix.mu.Unlock()
	c.tellPrincipals()
	return nil
}

// loadProjects reads every project and every membership for the index.
func loadProjects(ctx context.Context, q querier) (map[string]Project, map[membership]Role, error) {
	projects := map[string]Project{}
	prows, err := q.QueryContext(ctx, projectSelect)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = prows.Close() }()
	for prows.Next() {
		p, err := scanProject(prows)
		if err != nil {
			return nil, nil, err
		}
		projects[p.ID] = p
	}
	if err := prows.Err(); err != nil {
		return nil, nil, err
	}
	roles := map[membership]Role{}
	mrows, err := q.QueryContext(ctx, `SELECT principal, project, role FROM members`)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = mrows.Close() }()
	for mrows.Next() {
		var m membership
		var r Role
		if err := mrows.Scan(&m.principal, &m.project, &r); err != nil {
			return nil, nil, err
		}
		roles[m] = r
	}
	return projects, roles, mrows.Err()
}

// loadOrgScope reads the org-admin names and the audience for the index.
func loadOrgScope(ctx context.Context, q querier) (map[string]bool, map[string]bool, error) {
	admins, err := queryStrings(ctx, q, `SELECT principal FROM org_admins`)
	if err != nil {
		return nil, nil, err
	}
	projects, err := queryStrings(ctx, q, `SELECT project FROM org_audience WHERE scope_kind = $1 AND scope_id = $2`, "server", "")
	if err != nil {
		return nil, nil, err
	}
	orgAdmins := map[string]bool{}
	for _, name := range admins {
		orgAdmins[name] = true
	}
	audience := map[string]bool{}
	for _, id := range projects {
		audience[id] = true
	}
	return orgAdmins, audience, nil
}

// queryStrings runs query, which selects one string column, and returns
// its rows.
func queryStrings(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
