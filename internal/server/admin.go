package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/telemetry"
)

// Access management over the protocol (design §15.4):
// what `aries admin` asks of a server of many projects. Each op rides the
// caller's connection to a project it may reach, and acts on that
// project unless it names another.
//
// Who may write is the control store's to decide (store/control_authz.go):
// the handlers pass the connection's principal as the actor and word the
// store's refusal. The store does not guard reads, so the lists apply
// the read rules here. When a write ends someone's access, their open
// connections are closed once it has committed (drop), and the claims
// they held are ended (release, decision 21). A write that changes
// which keys sign in is followed by a write of the keys file sshd reads
// (syncKeys), before the admin is answered.

// adminHandler runs one admin op for the session sess.
type adminHandler func(ctx context.Context, s *Server, sess *session, args json.RawMessage) (any, *proto.Error)

// adminHandlers maps each admin op to its handler.
var adminHandlers = map[string]adminHandler{
	proto.OpProjectAdd:        adminTyped(projectAdd),
	proto.OpProjects:          adminTyped(projects),
	proto.OpProjectArchive:    adminTyped(projectArchive),
	proto.OpProjectActivate:   adminTyped(projectActivate),
	proto.OpPrincipalAdd:      adminTyped(principalAdd),
	proto.OpPrincipals:        adminTyped(principals),
	proto.OpPrincipalDisable:  adminTyped(principalDisable),
	proto.OpPrincipalEnable:   adminTyped(principalEnable),
	proto.OpPrincipalWhois:    adminTyped(principalWhois),
	proto.OpMemberSet:         adminTyped(memberSet),
	proto.OpMembers:           adminTyped(members),
	proto.OpMemberRemove:      adminTyped(memberRemove),
	proto.OpKeyAdd:            adminTyped(keyAdd),
	proto.OpKeys:              adminTyped(keys),
	proto.OpKeyRemove:         adminTyped(keyRemove),
	proto.OpStatus:            adminTyped(status),
	proto.OpPrincipalSet:      adminTyped(principalSet),
	proto.OpPrincipalShow:     adminTyped(principalShow),
	proto.OpInviteAdd:         adminTyped(inviteAdd),
	proto.OpInvites:           adminTyped(invites),
	proto.OpInviteRemove:      adminTyped(inviteRemove),
	proto.OpIdentities:        adminTyped(identities),
	proto.OpIdentityRemove:    adminTyped(identityRemove),
	proto.OpSignIns:           adminTyped(signIns),
	proto.OpSignInEnd:         adminTyped(signInEnd),
	proto.OpTrustAdd:          adminTyped(trustAdd),
	proto.OpTrustRules:        adminTyped(trustRules),
	proto.OpTrustShow:         adminTyped(trustShow),
	proto.OpTrustSet:          adminTyped(trustSet),
	proto.OpTrustRemove:       adminTyped(trustRemove),
	proto.OpMemoryGrant:       adminTyped(memoryGrant),
	proto.OpMemoryRevoke:      adminTyped(memoryRevoke),
	proto.OpMemoryAudience:    adminTyped(memoryAudience),
	proto.OpOrgAdminGrant:     adminTyped(orgAdminGrant),
	proto.OpOrgAdminRevoke:    adminTyped(orgAdminRevoke),
	proto.OpOrgAdminList:      adminTyped(orgAdminList),
	proto.OpCoordinatorGrant:  adminTyped(coordinatorGrant),
	proto.OpCoordinatorRevoke: adminTyped(coordinatorRevoke),
	proto.OpCoordinatorList:   adminTyped(coordinatorList),
}

// adminTyped decodes args strictly into A and calls fn.
func adminTyped[A any](fn func(ctx context.Context, s *Server, sess *session, args A) (any, *proto.Error)) adminHandler {
	return func(ctx context.Context, s *Server, sess *session, raw json.RawMessage) (any, *proto.Error) {
		args, perr := decodeArgs[A](raw)
		if perr != nil {
			return nil, perr
		}
		return fn(ctx, s, sess, args)
	}
}

// decodeArgs decodes an op's arguments into A, refusing unknown fields.
func decodeArgs[A any](raw json.RawMessage) (A, *proto.Error) {
	var args A
	if len(raw) == 0 {
		return args, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&args); err != nil {
		return args, proto.Errf(proto.CodeInvalid, proto.FixUpgrade+" aries to match the server",
			fmt.Sprintf("bad arguments: %v", err))
	}
	return args, nil
}

// oneProject refuses the admin op op on a server of one project, which
// has no control store to change. The role @coordinators is its
// config's coordinators: list there.
func oneProject(op string) *proto.Error {
	switch op {
	case proto.OpCoordinatorGrant, proto.OpCoordinatorRevoke, proto.OpCoordinatorList:
		return proto.Errf(proto.CodeInvalid,
			"the server's operator lists the coordinators under coordinators: in ariesd's config (docs/server.md, Coordinators); or opts in to many projects by setting control_schema (docs/server.md, Serving many projects, Opt in)",
			"this server holds one project, so its coordinators are in its config, not granted here")
	}
	return proto.Errf(proto.CodeInvalid,
		"the server's operator opts in by setting control_schema (docs/server.md, Serving many projects, Opt in); until then people are added as lines of authorized_keys",
		"this server holds one project, so it has no projects, principals or members to manage")
}

// admin runs one admin op for sess. The caller has checked adminOp(op).
func (s *Server) admin(ctx context.Context, sess *session, op string, args json.RawMessage) (any, *proto.Error) {
	if s.cfg.Control == nil {
		return nil, oneProject(op)
	}
	return adminHandlers[op](ctx, s, sess, args)
}

// ctlErr words a control store error for op.
func (s *Server) ctlErr(ctx context.Context, sess *session, op string, err error) *proto.Error {
	return sess.proj.mapErr(ctx, op, "", 0, err)
}

// serverOnly refuses op to anyone but a server admin, in the control
// store's own terms, before the handler reads anything: so that the
// refusal does not depend on whether what the request names exists.
func (s *Server) serverOnly(sess *session, op, project string) *proto.Error {
	if s.cfg.Control.IsServerAdmin(sess.actor.Principal) {
		return nil
	}
	return accessErr(&store.AccessError{Actor: sess.actor.Principal, Op: store.Op(op), Project: project, Reason: store.AccessServerAdmin})
}

// project resolves the project an admin op acts on: ref, a project's
// UUID or its name, or the connection's own when ref is empty. principal
// is the principal the request names, for the refusal's wording.
//
// A server admin is told when no such project exists. Anyone else is
// refused the same way for a project that does not exist as for one they
// have no role in, so the answer does not say which names are taken.
func (s *Server) project(ctx context.Context, sess *session, op, ref, principal string) (store.Project, *proto.Error) {
	ctl, actor := s.cfg.Control, sess.actor.Principal
	var p store.Project
	var err error
	switch {
	case ref == "":
		p, err = ctl.Project(ctx, sess.proj.id)
	case uuidPattern.MatchString(ref):
		p, err = ctl.Project(ctx, ref)
	default:
		var ok bool
		if p, ok = ctl.ProjectNamed(ref); !ok {
			err = fmt.Errorf("project %q: %w", ref, store.ErrNotFound)
		}
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return p, s.ctlErr(ctx, sess, op, err)
	}
	if ctl.IsServerAdmin(actor) {
		if err != nil {
			return p, proto.Errf(proto.CodeNotFound, "list the projects with `aries admin project list`", fmt.Sprintf("project %q not found", ref))
		}
		return p, nil
	}
	if err != nil || ctl.Access(actor, p.ID).Role == "" {
		return p, accessErr(&store.AccessError{Actor: actor, Op: store.Op(op), Principal: principal, Project: ref, Reason: store.AccessAdmin})
	}
	return p, nil
}

// open opens p's store, which migrates its schema, and gives it back:
// what makes a project ready to be served before it is marked active.
// The store stays open, idle, for the connection likely to follow.
func (s *Server) open(ctx context.Context, op string, p store.Project) *proto.Error {
	held, err := s.stores.acquire(ctx, p)
	if err == nil {
		s.stores.release(held)
		return nil
	}
	switch {
	case errors.Is(err, errStoresFull):
		s.cfg.Telemetry.Count(telemetry.LimitRefusals, telemetry.LimitOpenStores)
		return proto.Errf(proto.CodeBusy,
			"retry in a minute; the server admin can raise open_stores_per_server under limits: in ariesd's config",
			fmt.Sprintf("the server has its limit of %d projects open, each with a connection", s.cfg.Limits.OpenStores))
	case store.SchemaDenied(err):
		return proto.Errf(proto.CodeUnavailable,
			fmt.Sprintf("ask the server's operator to run this as the schema's owner or a superuser, then run `aries %s %s` again: %s (docs/server.md, Serving many projects)",
				command(op), p.Name, store.GrantSQL(p.Schema, s.role(ctx))),
			fmt.Sprintf("another role made schema %s, and ariesd's role may not use it, so project %s cannot", p.Schema, p.Name))
	}
	if ctx.Err() == nil {
		s.cfg.Logger.ErrorContext(ctx, "open project store", "event", logs.ProjectOpenFailed, "project", p.ID, "schema", p.Schema, "err", err)
	}
	if e := servedElsewhere(err, p); e != nil {
		return e
	}
	return proto.Errf(proto.CodeUnavailable,
		fmt.Sprintf("run `aries %s %s` again; if it persists, the server admin should check the ariesd log", command(op), p.Name),
		fmt.Sprintf("the server could not open the schema of project %s", p.Name))
}

// role is the database role ariesd connects as, for a fix that grants it
// something; "" (the role the guides create) when it cannot be read.
func (s *Server) role(ctx context.Context) string {
	role, err := s.cfg.Control.Account(ctx)
	if err != nil {
		return ""
	}
	return role
}

// database is the database ariesd's schemas are in, for a fix that grants
// the right to make them; "aries" (the guides' name) when it cannot be
// read.
func (s *Server) database(ctx context.Context) string {
	db, err := s.cfg.Control.Database(ctx)
	if err != nil {
		return "aries"
	}
	return db
}

// newProjectID returns a random version 4 UUID, in lowercase.
func newProjectID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// projectAdd creates a project: its row, its schema, which the daemon
// names from the project's name (store.ProjectSchema), the schema's
// tables, and then its activation. Every step is safe to repeat, so a
// request for a project still being created picks up where the last one
// stopped (design §15.5, 1).
func projectAdd(ctx context.Context, s *Server, sess *session, in proto.ProjectAddArgs) (any, *proto.Error) {
	const op = proto.OpProjectAdd
	ctl, a := s.cfg.Control, sess.actor
	if perr := s.serverOnly(sess, op, ""); perr != nil {
		return nil, perr
	}
	s.adding.Lock()
	defer s.adding.Unlock()
	all, err := ctl.Projects(ctx)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	var np store.NewProject
	resumed := false
	for _, p := range all {
		if p.Name != in.Name {
			continue
		}
		if p.State != store.ProjectCreating {
			return nil, takenErr(&store.TakenError{Kind: store.TakenProjectName, Value: in.Name})
		}
		if (in.Prefix != "" && in.Prefix != p.Prefix) || (in.Account != "" && in.Account != p.Account) {
			return nil, proto.Errf(proto.CodeInvalid,
				fmt.Sprintf("run `aries admin project add %s` without --prefix and --account to finish creating it", p.Name),
				fmt.Sprintf("project %s is being created with prefix %s and account %s, which cannot change", p.Name, p.Prefix, p.Account))
		}
		np, resumed = store.NewProject{ID: p.ID, Name: p.Name, Prefix: p.Prefix, Account: p.Account, Schema: p.Schema}, true
	}
	if !resumed {
		schema, perr := s.newSchema(ctx, sess, in.Name, all)
		if perr != nil {
			return nil, perr
		}
		np = store.NewProject{ID: newProjectID(), Name: in.Name, Prefix: cmp.Or(in.Prefix, in.Name), Account: cmp.Or(in.Account, DefaultAccount), Schema: schema}
	}
	p, err := ctl.AddProject(ctx, a, np)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	if err := ctl.CreateSchema(ctx, a, p.ID); store.SchemaDenied(err) {
		return nil, proto.Errf(proto.CodeUnavailable,
			fmt.Sprintf("ask the server's operator to run this as the database's owner or a superuser, then run `aries admin project add %s` again: %s (docs/server.md, Serving many projects)",
				p.Name, store.CreateSchemaGrantSQL(s.database(ctx), s.role(ctx))),
			fmt.Sprintf("ariesd's role may not make schemas in its database, so project %s has none", p.Name))
	} else if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	if perr := s.open(ctx, op, p); perr != nil {
		return nil, perr
	}
	if p, err = ctl.ActivateProject(ctx, a, p.ID); err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	s.cfg.Logger.InfoContext(ctx, "project added", "event", logs.ProjectAdded, "project", p.ID, "name", p.Name, "schema", p.Schema, "by", a.Principal, "resumed", resumed)
	return proto.ProjectAddResult{ProjectResult: wireProjectResult(p), Schema: p.Schema, Resumed: resumed}, nil
}

// newSchema names the schema of a new project called name, by the
// daemon's one rule (store.ProjectSchema), and refuses one that is taken:
// by another of all, the server's projects (the one adopted keeps the
// schema its data was in, whatever its name), or by a schema already in
// the database, which another daemon, an earlier project or a person
// left there and which no new project may take over.
func (s *Server) newSchema(ctx context.Context, sess *session, name string, all []store.Project) (string, *proto.Error) {
	const op = proto.OpProjectAdd
	schema, err := store.ProjectSchema(name)
	if err != nil {
		return "", proto.Errf(proto.CodeInvalid,
			fmt.Sprintf("choose a name of at most %d lowercase letters, digits and inner hyphens", store.MaxProjectNameForSchema),
			fmt.Sprintf("project name %s cannot name a schema", name))
	}
	taken := slices.ContainsFunc(all, func(p store.Project) bool { return p.Schema == schema })
	if !taken {
		exists, err := s.cfg.Control.SchemaExists(ctx, schema)
		if err != nil {
			return "", s.ctlErr(ctx, sess, op, err)
		}
		taken = exists
	}
	if taken {
		return "", proto.Errf(proto.CodeExists,
			fmt.Sprintf("choose another name; or, if nothing uses schema %s, ask the server's operator to drop or rename it as its owner (docs/server.md, Serving many projects)", schema),
			fmt.Sprintf("schema %s, which project %s would have, is already in the database", schema, name))
	}
	return schema, nil
}

func wireProjectResult(p store.Project) proto.ProjectResult {
	return proto.ProjectResult{ID: p.ID, Rev: int64(p.Rev), Name: p.Name, State: string(p.State)}
}

// page returns the rows of an admin list a request asks for: those
// whose name sorts after in.After, at most in.Limit, and how many come
// after them. rows are sorted by name.
func page[T any](rows []T, name func(T) string, in proto.AdminListArgs) ([]T, int, *proto.Error) {
	if in.Limit < 0 || in.Limit > proto.AdminListMax {
		return nil, 0, proto.Errf(proto.CodeInvalid, fmt.Sprintf("give -n from 1 to %d", proto.AdminListMax),
			fmt.Sprintf("limit %d is out of range", in.Limit))
	}
	limit := cmp.Or(in.Limit, proto.AdminListDefault)
	if in.After != "" {
		i, found := slices.BinarySearchFunc(rows, in.After, func(r T, after string) int { return strings.Compare(name(r), after) })
		if found {
			i++
		}
		rows = rows[i:]
	}
	n := min(len(rows), limit)
	return rows[:n], len(rows) - n, nil
}

// projects lists every project for a server admin, and for anyone else
// the active and archived projects they belong to, each with its state:
// `aries admin project list` leaves the archived out unless --all
// (decision 103), so the request needs no field for it.
func projects(ctx context.Context, s *Server, sess *session, in proto.AdminListArgs) (any, *proto.Error) {
	const op = proto.OpProjects
	ctl, actor := s.cfg.Control, sess.actor.Principal
	var rows []proto.Project
	if ctl.IsServerAdmin(actor) {
		all, err := ctl.Projects(ctx)
		if err != nil {
			return nil, s.ctlErr(ctx, sess, op, err)
		}
		for _, p := range all {
			rows = append(rows, proto.Project{ID: p.ID, Name: p.Name, Prefix: p.Prefix, Account: p.Account, State: string(p.State),
				Schema: p.Schema, CreatedBy: p.CreatedBy})
		}
	} else {
		of, err := ctl.ProjectsOf(ctx, actor)
		if err != nil {
			return nil, s.ctlErr(ctx, sess, op, err)
		}
		for _, m := range of {
			if acc := ctl.Access(actor, m.Project); (acc.Active || acc.Archived) && acc.Role != "" {
				p := acc.Project
				rows = append(rows, proto.Project{ID: p.ID, Name: p.Name, Prefix: p.Prefix, Account: p.Account, State: string(p.State),
					Role: string(acc.Role)})
			}
		}
		slices.SortFunc(rows, func(a, b proto.Project) int { return strings.Compare(a.Name, b.Name) })
	}
	rows, more, perr := page(rows, func(p proto.Project) string { return p.Name }, in)
	if perr != nil {
		return nil, perr
	}
	return proto.ProjectsResult{Projects: append([]proto.Project{}, rows...), More: more}, nil
}

// projectArchive archives a project, then closes every connection to it
// and its store, and ends its claims: an archived project is served
// read-only (decision 103; archivedWrite), and its members connect to it
// again to read it. It refuses the server's last active project.
func projectArchive(ctx context.Context, s *Server, sess *session, in proto.ProjectArgs) (any, *proto.Error) {
	const op = proto.OpProjectArchive
	if perr := s.serverOnly(sess, op, in.Project); perr != nil {
		return nil, perr
	}
	p, perr := s.named(ctx, sess, op, in.Project)
	if perr != nil {
		return nil, perr
	}
	// With no active project left the daemon would not start (ariesd
	// refuses a control store that holds none), and nobody could write
	// anywhere until an admin connected to an archived one to activate
	// it. The check, the write and what follows are one step
	// (s.archiving): the daemon is the only writer that archives, the
	// index the count comes from has taken each archive before the next
	// is checked, and an activate sent meanwhile (projectActivate, which
	// takes s.archiving too) waits until the connections are dropped,
	// the claims ended and the store retired, so none of it lands on a
	// project already active again. An activate may wait up to the
	// request timeout for the store's opening below; both are an admin's
	// rare act. The project is read again under the lock: an activate or
	// another archive may have committed since s.named read it, and the
	// check and the release below go by its state now.
	s.archiveStep(archiveBeforeLock, p.ID)
	s.archiving.Lock()
	defer s.archiving.Unlock()
	defer s.archiveStep(archiveDone, p.ID) // before the unlock
	p, err := s.cfg.Control.Project(ctx, p.ID)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	was := p.State
	if p.State == store.ProjectActive && s.cfg.Control.ActiveProjects() == 1 {
		return nil, proto.Errf(proto.CodeInvalid,
			"add another project, or bring one back with `aries admin project activate PROJECT`, before archiving this one",
			fmt.Sprintf("%s is the server's only active project; without one, nobody could connect to manage the server", p.Name))
	}
	p, err = s.cfg.Control.ArchiveProject(ctx, sess.actor, p.ID)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	s.archiveStep(archiveWritten, p.ID)
	s.mu.Lock()
	delete(s.unopened, p.ID)
	s.mu.Unlock()
	s.drop(sess, "project archived", func(o owner) bool { return o.project == p.ID })
	out := wireProjectResult(p)
	if was != store.ProjectActive {
		// Never served, or archived before, when its claims ended.
		s.stores.retire(p.ID)
		return out, nil
	}
	// Every claim in it ends now (decisions 21 and 24). A store that is
	// closed is opened for it, through the registry so that the project
	// never has two writers: a member who connects to read it meanwhile
	// shares the store. The opening ends the claims as every opening
	// does, under the server's name; the count is of the admin's own.
	// One project is opened for one admin's request, which the control
	// write bucket bounds. The archive is committed, so the release goes
	// on if the admin's connection drops. A store that cannot be opened
	// is logged, and its claims end at the daemon's next start
	// (ReleaseArchived) or when its store next opens.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cfg.RequestTimeout)
	defer cancel()
	held, err := s.stores.acquire(rctx, p)
	if err != nil {
		s.cfg.Logger.ErrorContext(ctx, "open the store of an archived project to end its claims", "event", logs.ProjectOpenFailed, "project", p.ID, "schema", p.Schema, "err", err)
	}
	out.Released = s.release(rctx, sess.actor, p.ID, "", lostArchived)
	s.stores.retire(p.ID)
	if err == nil {
		s.stores.release(held)
	}
	return out, nil
}

// Stages of an archive at which Server.archiveHook runs, for tests.
const (
	archiveBeforeLock = "before lock" // s.named has read the project
	archiveWritten    = "written"     // the archive is committed, nothing after it done
	archiveDone       = "done"        // all of it done, the lock still held
)

// archiveStep runs the test hook, if any, at stage of an archive of
// project.
func (s *Server) archiveStep(stage, project string) {
	if s.archiveHook != nil {
		s.archiveHook(stage, project)
	}
}

// named resolves the project a server admin's op must name.
func (s *Server) named(ctx context.Context, sess *session, op, ref string) (store.Project, *proto.Error) {
	if ref == "" {
		return store.Project{}, proto.Errf(proto.CodeInvalid, fmt.Sprintf("name the project: `aries %s PROJECT`, a UUID or a name from `aries admin project list`", command(op)),
			"no project named")
	}
	return s.project(ctx, sess, op, ref, "")
}

// projectActivate serves an archived project again. Its store is opened
// first, which migrates a database archived under an older ariesd, so
// that an active project is always one this server can open.
func projectActivate(ctx context.Context, s *Server, sess *session, in proto.ProjectArgs) (any, *proto.Error) {
	const op = proto.OpProjectActivate
	if perr := s.serverOnly(sess, op, in.Project); perr != nil {
		return nil, perr
	}
	p, perr := s.named(ctx, sess, op, in.Project)
	if perr != nil {
		return nil, perr
	}
	switch p.State {
	case store.ProjectActive:
		return wireProjectResult(p), nil
	case store.ProjectCreating:
		// It may have no database yet; only project add finishes one.
		return nil, proto.Errf(proto.CodeInvalid, fmt.Sprintf("run `aries admin project add %s` again, which finishes creating it", p.Name),
			fmt.Sprintf("project %s is still being created", p.Name))
	}
	if perr := s.open(ctx, op, p); perr != nil {
		return nil, perr
	}
	// The write and the unretire are one step against an archive, which
	// holds s.archiving from its write to its store's retire. A request
	// that ended while it waited for the lock writes nothing.
	s.archiving.Lock()
	if ctx.Err() != nil {
		s.archiving.Unlock()
		return nil, proto.Errf(proto.CodeUnavailable, fmt.Sprintf("run `aries admin project activate %s` again", p.Name),
			fmt.Sprintf("the request ended before project %s was activated", p.Name))
	}
	p, err := s.cfg.Control.ActivateProject(ctx, sess.actor, p.ID)
	if err == nil {
		s.stores.unretire(p.ID)
	}
	s.archiving.Unlock()
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	return wireProjectResult(p), nil
}

// principalAdd adds a principal, as a member of a project unless a
// server admin asks for none.
func principalAdd(ctx context.Context, s *Server, sess *session, in proto.PrincipalAddArgs) (any, *proto.Error) {
	const op = proto.OpPrincipalAdd
	var proj store.Project
	switch {
	case in.Unassigned && in.Project != "":
		return nil, proto.Errf(proto.CodeInvalid, "give --project or --no-project, not both", "a principal is added to a project or to none")
	case !in.Unassigned:
		var perr *proto.Error
		if proj, perr = s.project(ctx, sess, op, in.Project, in.Name); perr != nil {
			return nil, perr
		}
	}
	if len(in.Keys) > proto.MaxKeysPerAdd {
		return nil, proto.Errf(proto.CodeInvalid,
			fmt.Sprintf("add the principal with up to %d keys, then the rest with `aries admin key add %s FILE`", proto.MaxKeysPerAdd, in.Name),
			fmt.Sprintf("%d keys is more than one principal add carries (%d)", len(in.Keys), proto.MaxKeysPerAdd))
	}
	np := store.NewPrincipal{Name: in.Name, Project: proj.ID, Keys: in.Keys, Kind: store.PrincipalKind(in.Kind), Owner: in.Owner,
		DisplayName: in.DisplayName}
	switch {
	case in.Invite != "" && in.Provider == "":
		return nil, proto.Errf(proto.CodeInvalid, "give --provider NAME with --invite: the provider the address signs in at",
			"an invitation needs a provider")
	case in.Invite == "" && in.Provider != "":
		return nil, proto.Errf(proto.CodeInvalid, "give --invite ADDRESS with --provider, or leave --provider out",
			"a provider is for an invitation, and none was given")
	case in.Invite != "":
		if perr := s.knownProvider(in.Provider); perr != nil {
			return nil, perr
		}
		np.Invite = &store.Invitation{Provider: in.Provider, Address: in.Invite}
	}
	ctl := s.cfg.Control
	p, err := ctl.AddNewPrincipal(ctx, sess.actor, np)
	if err != nil {
		if _, ok := errors.AsType[*store.IdentityError](err); ok {
			return nil, s.identityErr(ctx, sess, op, in.Name, err)
		}
		return nil, s.keyErr(ctx, sess, op, err)
	}
	out := proto.PrincipalAddResult{PrincipalResult: wirePrincipalResult(p)}
	out.Project, out.ProjectName = proj.ID, proj.Name
	if np.Invite != nil {
		// A failure here shows no invitation: it was made.
		ids, err := ctl.Identities(ctx, p.Name)
		if err != nil {
			s.cfg.Logger.ErrorContext(ctx, "read the invitation of a new principal", "event", logs.RequestPart, "subject", p.Name, "err", err)
		}
		if len(ids) == 1 {
			inv := wireIdentity(ids[0], ctl.Now())
			out.Invitation = &inv
		}
	}
	if len(in.Keys) > 0 {
		out.Warning = s.syncKeys(ctx)
		// A failure here shows no fingerprints: the keys were added.
		added, err := s.cfg.Control.Keys(ctx, p.Name)
		if err != nil {
			s.cfg.Logger.ErrorContext(ctx, "read the keys of a new principal", "event", logs.RequestPart, "subject", p.Name, "err", err)
		}
		for _, k := range added {
			out.Keys = append(out.Keys, k.Fingerprint)
		}
	}
	return out, nil
}

// principals lists every principal, for server admins only: the names
// are the whole server's, whatever project the caller administers. With
// created_by it lists those one principal created (trail.go).
func principals(ctx context.Context, s *Server, sess *session, in proto.PrincipalsArgs) (any, *proto.Error) {
	const op = proto.OpPrincipals
	if in.CreatedBy != "" {
		return s.principalsCreatedBy(ctx, sess, in)
	}
	if perr := s.serverOnly(sess, op, ""); perr != nil {
		return nil, perr
	}
	all, err := s.cfg.Control.Principals(ctx)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	all, more, perr := page(all, func(p store.Principal) string { return p.Name }, in.AdminListArgs)
	if perr != nil {
		return nil, perr
	}
	return wirePrincipals(all, more), nil
}

// principalDisable disables a principal, then takes its keys out of the
// keys file, closes every connection it has, to every project, and ends
// the claims it holds in every store that is open. A server admin's
// too: disabled wins over the config file (decision 20).
func principalDisable(ctx context.Context, s *Server, sess *session, in proto.PrincipalArgs) (any, *proto.Error) {
	p, err := s.cfg.Control.DisablePrincipal(ctx, sess.actor, in.Name)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, proto.OpPrincipalDisable, err)
	}
	warning := s.syncKeys(ctx)
	s.drop(sess, "principal disabled", func(o owner) bool { return o.principal == p.Name })
	released := s.release(ctx, sess.actor, "", p.Name, lostDisabled)
	out := proto.PrincipalResult{Name: p.Name, Rev: int64(p.Rev), State: string(p.State), Released: released, Warning: warning}
	// Disabling ends the account's own access, and nothing it set up.
	s.left(ctx, sess, &out)
	return out, nil
}

// principalEnable makes a disabled principal active again, and its keys
// with it.
func principalEnable(ctx context.Context, s *Server, sess *session, in proto.PrincipalArgs) (any, *proto.Error) {
	p, err := s.cfg.Control.EnablePrincipal(ctx, sess.actor, in.Name)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, proto.OpPrincipalEnable, err)
	}
	return proto.PrincipalResult{Name: p.Name, Rev: int64(p.Rev), State: string(p.State), Warning: s.syncKeys(ctx)}, nil
}

// principalWhois says whose stand-in a span carries (design §16.4,
// decision 32): for server admins only, since it undoes what the
// stand-in is for. It tries the key against every principal of the
// control store and every server admin of the config file, which is at
// most the principals_per_server limit of them; a principal that was never on this
// server, and a stand-in made under a key that has since been deleted,
// match nobody.
func principalWhois(ctx context.Context, s *Server, sess *session, in proto.PrincipalWhoisArgs) (any, *proto.Error) {
	const op = proto.OpPrincipalWhois
	if perr := s.serverOnly(sess, op, ""); perr != nil {
		return nil, perr
	}
	if store.ValidHandle(in.StandIn) {
		// The event log's handle is the control store's, kept in the
		// principal's row: no key is needed to resolve it.
		p, err := s.cfg.Control.PrincipalByHandle(ctx, in.StandIn)
		if errors.Is(err, store.ErrNotFound) {
			return nil, proto.Errf(proto.CodeNotFound, "check that the handle is from this server's event log",
				fmt.Sprintf("%s is the handle of no principal of this server", in.StandIn))
		}
		if err != nil {
			return nil, s.ctlErr(ctx, sess, op, err)
		}
		return proto.PrincipalWhoisResult{StandIn: in.StandIn, Name: p.Name, State: string(p.State), DisplayName: p.DisplayName}, nil
	}
	if !telemetry.ValidStandIn(in.StandIn) {
		return nil, proto.Errf(proto.CodeInvalid, "copy the principal attribute of a span (p_ and 16 hex digits, such as p_0123456789abcdef) or a handle of the event log (u: and 16 hex digits)",
			"that is not a principal's stand-in")
	}
	tel := s.cfg.Telemetry
	if why := tel.NoKey(); why != "" {
		// The server cannot answer; that is not the same as a stand-in
		// that is nobody's.
		return nil, proto.Errf(proto.CodeUnavailable,
			"the server's operator finds the cause and its fix in ariesd's log (`telemetry: spans say nothing about who`) and in `ariesd status`; a stand-in made under a key file that was since deleted cannot be resolved by anyone (docs/server.md, Traces)",
			"this server has no key for stand-ins: "+why)
	}
	all, err := s.cfg.Control.Principals(ctx)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	states := make(map[string]string, len(all))
	displays := make(map[string]string, len(all))
	names := make([]string, 0, len(all))
	for _, p := range all {
		names = append(names, p.Name)
		states[p.Name] = string(p.State)
		displays[p.Name] = p.DisplayName
	}
	// A server admin of the config file signs in without a row.
	names = append(names, s.cfg.Control.Admins()...)
	name, ok := tel.Whois(in.StandIn, slices.Values(names))
	if !ok {
		return nil, proto.Errf(proto.CodeNotFound,
			"check that the stand-in is from this server's traces; one made under a key file that was since deleted cannot be resolved by anyone",
			fmt.Sprintf("%s is the stand-in of no principal of this server under its current key", in.StandIn))
	}
	// DisplayName is what a person is called. whois is a server admin's,
	// and listing principals is a server admin's, so the two stay together.
	return proto.PrincipalWhoisResult{StandIn: in.StandIn, Name: name, State: states[name], DisplayName: displays[name]}, nil
}

// memberSet adds a membership or changes its role. Taking the admin
// role away closes nothing: the member stays a member.
func memberSet(ctx context.Context, s *Server, sess *session, in proto.MemberSetArgs) (any, *proto.Error) {
	const op = proto.OpMemberSet
	ctl, a := s.cfg.Control, sess.actor
	p, perr := s.project(ctx, sess, op, in.Project, in.Name)
	if perr != nil {
		return nil, perr
	}
	role := store.Role(cmp.Or(in.Role, string(store.RoleMember)))
	// Read before the write, to say what the write did. Another admin's
	// write may come between; then only the word is off.
	had, was, err := ctl.Role(ctx, in.Name, p.ID)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	// A key signs in to every project its principal is in. So a new
	// member's keys are shown to whoever adds them, reach or no reach,
	// and the membership is made only once they are accepted (decision
	// 36). The store decides who may add the principal before it shows
	// anything.
	set := ctl.ProposeMember
	if in.AcceptKeys {
		set = ctl.SetMember
	}
	m, err := set(ctx, a, in.Name, p.ID, role)
	if unseen, ok := errors.AsType[*store.CarriedKeysError](err); ok {
		out := proto.MemberSetResult{Name: in.Name, Project: p.ID, ProjectName: p.Name, Role: string(role), Change: proto.MemberPending,
			Carried: s.wireCarried(unseen.Keys, p.ID)}
		out.Projects, _ = s.carried(ctx, in.Name, "")
		return out, nil
	}
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	out := proto.MemberSetResult{Name: m.Principal, Rev: int64(m.Rev), Project: p.ID, ProjectName: p.Name, Role: string(m.Role), Change: "unchanged"}
	switch {
	case !was:
		out.Change = "added"
		// Read after the write: a key added since the keys were shown is
		// in the answer.
		out.Projects, out.Carried = s.carried(ctx, m.Principal, p.ID)
	case had != m.Role:
		out.Change = "changed"
	}
	return out, nil
}

// carried returns how many projects principal belongs to and, when
// joined names the project it was just added to, the keys that came with
// it. A failure is logged and shows nothing: the membership was added.
func (s *Server) carried(ctx context.Context, principal, joined string) (int, []proto.CarriedKey) {
	ctl := s.cfg.Control
	of, err := ctl.ProjectsOf(ctx, principal)
	if err != nil {
		s.cfg.Logger.ErrorContext(ctx, "read the projects of a new member", "event", logs.RequestPart, "subject", principal, "err", err)
		return 0, nil
	}
	if joined == "" {
		return len(of), nil
	}
	keys, err := ctl.Keys(ctx, principal)
	if err != nil {
		s.cfg.Logger.ErrorContext(ctx, "read the keys of a new member", "event", logs.RequestPart, "subject", principal, "err", err)
		return len(of), nil
	}
	return len(of), s.wireCarried(keys, joined)
}

// wireCarried is the keys of a principal joining project, each with
// whether whoever added it has an admin's rights in project now, or was
// the server's operator (`ariesd control init`), whose say over every
// project is beyond an admin's.
func (s *Server) wireCarried(keys []store.PrincipalKey, project string) []proto.CarriedKey {
	var out []proto.CarriedKey
	for _, k := range keys {
		out = append(out, proto.CarriedKey{Fingerprint: k.Fingerprint, Type: keyType(k.Key), Comment: k.Comment, AddedBy: k.AddedBy, AddedAt: k.AddedAt,
			AdderAdministers: k.AddedBy == store.OperatorPrincipal || s.cfg.Control.Access(k.AddedBy, project).Role == store.RoleAdmin})
	}
	return out
}

// members lists a project's members, for its admins and server admins.
func members(ctx context.Context, s *Server, sess *session, in proto.MembersArgs) (any, *proto.Error) {
	const op = proto.OpMembers
	if in.AddedBy != "" {
		return s.membersAddedBy(ctx, sess, in)
	}
	ctl, actor := s.cfg.Control, sess.actor.Principal
	p, perr := s.project(ctx, sess, op, in.Project, "")
	if perr != nil {
		return nil, perr
	}
	if ctl.Access(actor, p.ID).Role != store.RoleAdmin {
		return nil, accessErr(&store.AccessError{Actor: actor, Op: store.Op(op), Project: cmp.Or(in.Project, p.ID), Reason: store.AccessAdmin})
	}
	all, err := ctl.Members(ctx, p.ID)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	all, more, perr := page(all, func(m store.Member) string { return m.Principal }, in.AdminListArgs)
	if perr != nil {
		return nil, perr
	}
	out := proto.MembersResult{Project: p.ID, ProjectName: p.Name, Members: []proto.Member{}, More: more}
	for _, m := range all {
		out.Members = append(out.Members, proto.Member{Principal: m.Principal, Role: string(m.Role), AddedBy: m.AddedBy, AddedAt: m.AddedAt})
	}
	return out, nil
}

// memberRemove ends a membership, then closes the principal's
// connections to that project and ends the claims it holds there,
// unless they are a server admin, who needs no membership to be there.
func memberRemove(ctx context.Context, s *Server, sess *session, in proto.MemberArgs) (any, *proto.Error) {
	const op = proto.OpMemberRemove
	ctl := s.cfg.Control
	p, perr := s.project(ctx, sess, op, in.Project, in.Name)
	if perr != nil {
		return nil, perr
	}
	m, err := ctl.RemoveMember(ctx, sess.actor, in.Name, p.ID)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	out := proto.MemberRemoveResult{Name: m.Principal, Project: p.ID, ProjectName: p.Name}
	if !ctl.IsServerAdmin(m.Principal) {
		s.drop(sess, "membership removed", func(o owner) bool { return o.principal == m.Principal && o.project == p.ID })
		out.Released = s.release(ctx, sess.actor, p.ID, m.Principal, lostMembership)
	}
	// The removal may have brought the principal within reach of the
	// admins of what it still belongs to (store.Control.ReachGained).
	// They are counted, not named: they may be admins of projects the
	// caller knows nothing of.
	if n := len(ctl.ReachGained(m.Principal, p.ID)); n > 0 {
		who := "a project admin who could not manage " + m.Principal + " before, and now can"
		if n > 1 {
			who = fmt.Sprintf("%d project admins who could not manage %s before, and now can", n, m.Principal)
		}
		out.Warning = fmt.Sprintf("every project %s still belongs to is administered by %s: disable or enable %s, and manage its keys",
			m.Principal, who, m.Principal)
	}
	return out, nil
}

// keyAdd adds a public key to a principal, and writes the keys file, so
// that the key signs in once the admin is answered. The control store
// decides who may, and refuses anyone their own account's (decision 19).
func keyAdd(ctx context.Context, s *Server, sess *session, in proto.KeyAddArgs) (any, *proto.Error) {
	const op = proto.OpKeyAdd
	ctl := s.cfg.Control
	// Read before the write, to say what the write did. Another admin's
	// write may come between; then only the word is off.
	before, err := ctl.Keys(ctx, in.Name)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	end, perr := keyEnd(in)
	if perr != nil {
		return nil, perr
	}
	// A type the server does not take is refused before the store sees
	// the key; a line that does not parse is the store's to refuse.
	typ := ""
	if pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(in.Key)); err == nil {
		typ = pub.Type()
		if perr := s.keyTypeRefusal(typ, s.storeNow()); perr != nil {
			return nil, perr
		}
	}
	k, err := ctl.AddKeyEnding(ctx, sess.actor, in.Name, in.Key, end)
	if err != nil {
		return nil, s.keyErr(ctx, sess, op, err)
	}
	out := wireKeyResult(k)
	out.Change, out.Warning = "added", s.syncKeys(ctx)
	if k.ExpiresAt != nil {
		s.keysChanged()
	}
	if slices.ContainsFunc(before, func(b store.PrincipalKey) bool { return b.Fingerprint == k.Fingerprint }) {
		out.Change = "unchanged"
	}
	if s.cfg.NoSSH && out.Warning == "" {
		out.Warning = sshOffNotice
	}
	if w := keyTypeWarning(typ, s.storeNow()); w != "" {
		out.Warning = strings.TrimPrefix(out.Warning+"; "+w, "; ")
	}
	return out, nil
}

// keyEnd is the end key.add asks for: expires_at, or expires_in counted
// on the store's clock as the write runs, or none.
func keyEnd(in proto.KeyAddArgs) (store.KeyEnd, *proto.Error) {
	refuse := func(msg string) *proto.Error {
		return proto.Errf(proto.CodeInvalid, keyEndFix(), msg)
	}
	switch {
	case in.ExpiresAt != nil && in.ExpiresIn != "":
		return store.KeyEnd{}, refuse("a key's end is a time or a duration, not both")
	case in.ExpiresAt != nil:
		return store.KeyEnd{At: *in.ExpiresAt}, nil
	case in.ExpiresIn != "":
		d, err := proto.ParseDuration(in.ExpiresIn)
		if err != nil {
			return store.KeyEnd{}, refuse(fmt.Sprintf("a key's end %q is %v", in.ExpiresIn, err))
		}
		return store.KeyEnd{In: d}, nil
	}
	return store.KeyEnd{}, nil
}

// keyEndFix is the fix of a refused end. It is made when needed, not in
// a package variable as ariesd starts: fmt allocates by what its pool
// holds, which varies by run (TestInitAllocations).
func keyEndFix() string {
	return fmt.Sprintf("give --expires a duration such as 12h or 30d, or a time such as 2026-12-31T17:00:00Z, at most %d days away; or no --expires for a key with no end",
		store.MaxKeyLifetime/(24*time.Hour))
}

// sshOffNotice is what an admin who adds a key while SSH is off is told
// (transport.md §11.1, decision 87): the key is recorded and signs in
// over HTTPS, and sshd reads it once an operator turns SSH on.
const sshOffNotice = "SSH is off on this server: the key signs in over HTTPS (server.url in .aries.yaml), and sshd takes it once an operator turns SSH on"

// keyErr is ctlErr for an op that adds keys. A key that the server's
// hand-maintained authorized_keys file gives to another principal is
// refused like one another principal has in the store, in the same
// words, so that the refusal tells a project admin nothing of that file.
// A server admin, who can read the file on the server, is told where the
// key is, and what to do about it there.
func (s *Server) keyErr(ctx context.Context, sess *session, op string, err error) *proto.Error {
	if ke, ok := errors.AsType[*store.KeyEndError](err); ok {
		if ke.Fingerprint != "" {
			return proto.Errf(proto.CodeExists,
				fmt.Sprintf("remove it first with `aries admin key remove %s`, which closes the connections it signed in, then add it again with the end wanted", ke.Fingerprint),
				ke.Reason)
		}
		return proto.Errf(proto.CodeInvalid, keyEndFix(), ke.Reason)
	}
	if te, ok := errors.AsType[*store.TakenError](err); ok && te.Elsewhere && s.cfg.Control.IsServerAdmin(sess.actor.Principal) {
		return proto.Errf(proto.CodeExists,
			"add it to the principal that line names, or have the line deleted on the server first (docs/server.md, Keys from the store): sshd reads ariesd's keys before that file, so the key would otherwise sign its owner in as someone else",
			fmt.Sprintf("key %s is a line of the server's authorized_keys file, for another principal", te.Value))
	}
	return s.ctlErr(ctx, sess, op, err)
}

// wireKeyResult is a key after a write. The type is the first word of
// the stored key.
func wireKeyResult(k store.PrincipalKey) proto.KeyResult {
	return proto.KeyResult{Fingerprint: k.Fingerprint, Principal: k.Principal, Type: keyType(k.Key), Comment: k.Comment, ExpiresAt: k.ExpiresAt}
}

// wireKey is a key in a list; hand holds the fingerprints of the
// hand-maintained authorized_keys file (byHand).
func wireKey(k store.PrincipalKey, hand map[string]bool) proto.Key {
	return proto.Key{Fingerprint: k.Fingerprint, Type: keyType(k.Key), Comment: k.Comment, AddedBy: k.AddedBy, AddedAt: k.AddedAt,
		InAuthorizedKeys: hand[k.Fingerprint], ExpiresAt: k.ExpiresAt, Origin: k.Origin, Machine: k.Machine}
}

// keyType is the type of a key in authorized_keys form: its first word.
func keyType(key string) string {
	t, _, _ := strings.Cut(key, " ")
	return t
}

// keys lists a principal's keys: for a server admin, for the principal
// itself, and for an admin of an active project the principal belongs
// to. Each of a member's keys signs in to the project, so its admin may
// see them all, though only an admin with reach over the principal may
// change them (decision 36). Anyone else is refused the same way whether
// or not the principal exists.
func keys(ctx context.Context, s *Server, sess *session, in proto.KeysArgs) (any, *proto.Error) {
	const op = proto.OpKeys
	switch {
	case (in.Name == "") == (in.AddedBy == ""):
		return nil, proto.Errf(proto.CodeInvalid, "give `aries admin key list NAME`, or `aries admin key list --added-by NAME`, not both",
			"key list shows a principal's keys, or the keys someone added")
	case in.AddedBy != "":
		return s.keysAddedBy(ctx, sess, in)
	}
	ctl, actor := s.cfg.Control, sess.actor.Principal
	admin := ctl.IsServerAdmin(actor)
	if !admin && actor != in.Name && !ctl.AdministersProjectOf(actor, in.Name) {
		return nil, proto.Errf(proto.CodeForbidden,
			"ask a server admin, or an admin of a project the principal belongs to; `aries admin key list "+actor+"` lists your own",
			fmt.Sprintf("%s may not list the keys of %s: it is for the principal, for an admin of a project it belongs to, and for server admins", actor, in.Name))
	}
	all, err := ctl.Keys(ctx, in.Name)
	if err == nil && admin && len(all) == 0 {
		// A server admin is told when there is no such principal.
		_, err = ctl.Principal(ctx, in.Name)
	}
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	out := proto.KeysResult{Principal: in.Name, Keys: []proto.Key{}, FileConns: s.fileConns(in.Name)}
	hand := s.byHand()
	for _, k := range all {
		out.Keys = append(out.Keys, wireKey(k, hand))
	}
	return out, nil
}

// keyRemove removes a key, takes it out of the keys file, and closes
// the connections it had authenticated: those whose bridge named its
// fingerprint, because sshd took the key's line from that file.
//
// A key that is also a line of the hand-maintained authorized_keys file
// came in by the keys file's line while the store held it, since sshd
// reads that file first (decision 26), so its connections are closed
// too. It is not kept out, though: with its line gone from the keys
// file, sshd accepts it by the other, which names no fingerprint. The
// result says so, and that the line must be deleted on the server.
//
// Anyone may remove a key of their own account (decision 38), but not
// the one this connection signed in with: the handshake checked that
// the bridge's fingerprint is the store's key for this principal, so a
// request that names it is a person about to lock themselves out, and
// is refused with what to do instead. A connection that came in by the
// hand-maintained file names no key. The daemon cannot then tell which
// key it used, and that key is not the store's to revoke anyway, since
// sshd reads the store's line first and did not take it; so the removal
// is allowed, with a warning that it could not be checked.
//
// No guard is added for the last key of the last server admin. Whoever
// removes their own key keeps the way in they are using, the key in use
// or their line of authorized_keys, and what the store holds is no
// measure of whether a server admin can sign in (decision 20's rule
// counts names, not keys, for the same reason).
func keyRemove(ctx context.Context, s *Server, sess *session, in proto.KeyRemoveArgs) (any, *proto.Error) {
	me := sess.actor.Principal
	if in.Fingerprint != "" && in.Fingerprint == sess.fingerprint {
		return nil, proto.Errf(proto.CodeInvalid,
			fmt.Sprintf("sign in with another of your keys and remove this one from there, or ask an admin to; `aries whoami` shows the key in use and `aries admin key list %s` the others", me),
			fmt.Sprintf("key %s is the key this connection signed in with, and removing it here would lock %s out", in.Fingerprint, me))
	}
	k, err := s.cfg.Control.RemoveKey(ctx, sess.actor, in.Fingerprint)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, proto.OpKeyRemove, err)
	}
	out := wireKeyResult(k)
	out.Warning = s.syncKeys(ctx)
	if k.Principal == me && sess.fingerprint == "" {
		unchecked := fmt.Sprintf("ariesd could not check that key %s is not the one this connection signed in with: the connection came in by the server's authorized_keys file, which names no key; `aries whoami` shows the key in use",
			k.Fingerprint)
		if out.Warning != "" {
			unchecked += "; and " + out.Warning
		}
		out.Warning = unchecked
	}
	out.Dropped = s.drop(sess, keyRemoved, func(o owner) bool { return o.key == k.Fingerprint })
	if s.byHand()[k.Fingerprint] {
		out.InAuthorizedKeys = true
		// One line: a warning is printed as one.
		if out.Warning != "" {
			out.Warning = "; and " + out.Warning
		}
		out.Warning = handWarning(k.Fingerprint) + out.Warning
	}
	return out, nil
}

// OpenProjects opens the store of every active and every archived
// project in turn (an archived one is served read-only, decision 103)
// and closes it again, which applies this ariesd's migrations to each
// database (about 3 ms for one already migrated). A daemon runs it once,
// before it listens, so that an upgrade migrates every project while
// `ariesd upgrade` still watches, not each at its next connection.
//
// A project that cannot be opened does not stop the others, or the
// server: it is logged at error and tried again by its next connection.
// An active one is also held against the upgrade's health probe, which
// is refused until every such project has opened or been archived. So a
// failed migration of an active project fails the upgrade, and a restart
// with one broken database still serves the rest. An archived one is
// not held against the probe (the maintainer's decision, 12 Dec 2026):
// its readers are refused as unavailable until its store opens.
// OpenProjects returns an error only when the projects cannot be read.
// A server of one project has opened its store already.
func (s *Server) OpenProjects(ctx context.Context) error {
	if s.cfg.Control == nil {
		return nil
	}
	all, err := s.cfg.Control.Projects(ctx)
	if err != nil {
		return fmt.Errorf("open projects: %w", err)
	}
	// The clock is checked against every history the daemon will write
	// to: the control store's, and each active project's as it is opened
	// here anyway.
	behind := []*behindLog{s.startBehind(ControlLog, s.cfg.Control.ClockState())}
	for _, p := range all {
		// An archived project is served read-only (decision 103), so its
		// schema is migrated with the active ones: one this ariesd
		// serves is one it can open.
		if p.State != store.ProjectActive && p.State != store.ProjectArchived {
			continue
		}
		// This is where an upgrade's migrations run, so it is measured
		// and traced as any opening is.
		st, err := s.openStore(ctx, p)
		if err == nil {
			behind = append(behind, s.startBehind(ProjectLog(p.ID, p.Schema), st.ClockState()))
			err = st.Close()
		}
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("open projects: %w", ctx.Err())
			}
			s.cfg.Logger.ErrorContext(ctx, "open project store at start", "event", logs.ProjectOpenFailed, "project", p.ID, "name", p.Name, "schema", p.Schema, "err", err)
			if p.State == store.ProjectArchived {
				// An archived project does not hold the upgrade back
				// (the maintainer's decision, 12 Dec 2026): its readers
				// are refused as unavailable, and the rest serve.
				continue
			}
			s.mu.Lock()
			s.unopened[p.ID] = p
			s.mu.Unlock()
		}
	}
	return s.startClock(behind)
}

// ReleaseArchived ends every claim in every archived project (decision
// 24). A daemon runs it once, after OpenProjects and before it listens.
// An archive ends its project's claims as it commits (projectArchive),
// but a daemon that stopped between the control write and the release
// left them in a project whose store may not open again until a member
// reads it, and so is not swept meanwhile; until then they would show as
// held to every reader. Each claim ends as the sweep ends one:
// a claim.release of the server's own for "project archived", the
// holder's claim.lost, and the issue open again. The holds and places in
// the project's locks end the same way, each with its lock.release or
// lock.leave.
//
// open opens an archived project's database as it is, without migrating
// it ([store.Options.NoMigrate]). OpenProjects, which runs first, has
// migrated every archived project it could open (decision 103: they are
// served read-only); one it could not, an older ariesd's, is left
// untouched here, with a line in the log, and any claim in it ends when
// the store next opens, which migrates it and sweeps it before its first
// request.
//
// A project that cannot be opened is logged and does not stop the
// others, or the server. ReleaseArchived returns an error only when the
// projects cannot be read or ctx ends. It opens each store beside the
// registry, so it must not run once the server accepts connections.
//
// A project that holds no claim costs one read through the control
// store's connection ([store.Control.HeldClaims]) and opens no store
// here; OpenProjects has opened each archived store once already. A
// server of one project has nothing archived.
func (s *Server) ReleaseArchived(ctx context.Context, open func(context.Context, store.Project) (Store, error)) error {
	if s.cfg.Control == nil {
		return nil
	}
	all, err := s.cfg.Control.Projects(ctx)
	if err != nil {
		return fmt.Errorf("release the claims of archived projects: %w", err)
	}
	for _, p := range all {
		if p.State != store.ProjectArchived {
			continue
		}
		err := s.releaseArchived(ctx, p, open)
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return fmt.Errorf("release the claims of archived projects: %w", ctx.Err())
		case errors.Is(err, store.ErrSchemaOld):
			s.cfg.Logger.InfoContext(ctx, "archived project not opened at start: its schema awaits this ariesd's migrations, and any claim in it ends when its store next opens",
				"event", logs.ProjectNotOpened, "project", p.ID, "name", p.Name, "schema", p.Schema)
		default:
			s.cfg.Logger.ErrorContext(ctx, "end the claims of an archived project at start", "event", logs.SweepFailed, "project", p.ID, "name", p.Name, "schema", p.Schema, "err", err)
		}
	}
	return nil
}

// releaseArchived ends every claim in the archived project p, whose
// store it opens with open and closes again.
func (s *Server) releaseArchived(ctx context.Context, p store.Project, open func(context.Context, store.Project) (Store, error)) error {
	octx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()
	// Nearly every archived project holds no claim, and one read says
	// so without a store. When the read fails, opening says why.
	if n, err := s.cfg.Control.HeldClaims(octx, p.Schema); err == nil && n == 0 {
		return nil
	}
	st, err := open(octx, p)
	if err != nil {
		return err
	}
	cs, err := st.EndClaims(octx, accessActor, func(string) string { return lostArchived })
	for _, c := range cs {
		s.cfg.Logger.InfoContext(ctx, "claim released: access ended", "event", logs.ClaimReleased, "project", p.ID, "issue", c.Issue, "principal", c.Holder.Principal,
			"session", c.Holder.Session, "epoch", c.Epoch, "by", accessActor.Principal, "reason", lostArchived)
	}
	ends, lerr := st.EndLocks(octx, accessActor, func(string) string { return lostArchived })
	for _, e := range ends {
		s.cfg.Logger.InfoContext(ctx, "lock released: access ended", "event", logs.LockReleased, "project", p.ID, "lock", e.Name,
			"principal", e.Holder.Principal, "session", e.Holder.Session, "epoch", e.Epoch, "waiting", e.Waiting,
			"by", accessActor.Principal, "reason", lostArchived)
	}
	return errors.Join(err, lerr, st.Close())
}

// unopenedErr refuses the upgrade's health probe while a project that
// OpenProjects could not open is still unopened.
func (s *Server) unopenedErr() *proto.Error {
	bad := s.unopenedProjects()
	if len(bad) == 0 {
		return nil
	}
	slices.SortFunc(bad, func(a, b store.Project) int { return strings.Compare(a.Name, b.Name) })
	names := make([]string, 0, 5)
	for _, p := range bad[:min(len(bad), 5)] {
		names = append(names, fmt.Sprintf("%s (schema %s)", p.Name, p.Schema))
	}
	msg := fmt.Sprintf("ariesd could not open the schema of %d active projects: %s", len(bad), strings.Join(names, ", "))
	if len(bad) == 1 {
		msg = "ariesd could not open the schema of an active project: " + names[0]
	}
	if len(bad) > len(names) {
		msg += fmt.Sprintf(" and %d more", len(bad)-len(names))
	}
	return proto.Errf(proto.CodeUnavailable, "check the ariesd log for each; fix or archive the project, then restart ariesd", msg)
}
