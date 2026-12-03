package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// probeProject is a well-formed project id that no server has. A caller
// who may not grant the audience is refused through the store with this
// id, so the refusal does not say whether the name they sent is a project.
const probeProject = "00000000-0000-4000-8000-000000000000"

// orgStore is the control store organization memory lives in. A server
// of one project has none.
func (pr *served) orgStore() (Control, *proto.Error) {
	if pr.ctl == nil {
		return nil, proto.Errf(proto.CodeInvalid,
			"record it with `aries remember` in this project",
			"this server holds one project, so it has no organization memory")
	}
	return pr.ctl, nil
}

// mayReadOrg reports whether principal, on a connection to project, may
// see organization memory: the project is in the audience, or they are
// an org admin or a server admin. Anyone else is answered with no rows.
func mayReadOrg(ctl Control, project, principal string) bool {
	return ctl.InAudience(project) || ctl.IsOrgAdmin(principal) || ctl.IsServerAdmin(principal)
}

func orgRead(ctx context.Context, pr *served, a store.Actor, in proto.OrgArgs) (any, *proto.Error) {
	ctl, perr := pr.orgStore()
	if perr != nil {
		return nil, perr
	}
	if !mayReadOrg(ctl, pr.id, a.Principal) {
		return proto.RecallResult{Memories: []proto.Memory{}}, nil
	}
	ms, more, err := ctl.RecallOrg(ctx, store.OrgMemoryQuery{Key: in.Key, Tag: in.Tag, Text: in.Text, Limit: in.Limit})
	if err != nil {
		return nil, pr.orgMemoryErr(ctx, proto.OpOrg, err)
	}
	return proto.RecallResult{Memories: wireOrg(ms), More: more}, nil
}

func orgRemember(ctx context.Context, pr *served, a store.Actor, in proto.RememberArgs) (any, *proto.Error) {
	ctl, perr := pr.orgStore()
	if perr != nil {
		return nil, perr
	}
	if in.Issue != nil && *in.Issue != "" {
		return nil, proto.Errf(proto.CodeInvalid, "link it with a project memory",
			"an organization memory has no issue")
	}
	if in.Kind != "" && in.Kind != string(store.OrgMemoryNote) {
		return nil, proto.Errf(proto.CodeInvalid, "leave kind unset",
			"an organization memory's kind is note")
	}
	// rev 0 replaces the current row when the key exists, and creates
	// it when it does not. `aries admin memory set` omits --rev to do
	// that. A stale --rev is still a conflict.
	if in.Rev == 0 {
		ms, _, err := ctl.RecallOrg(ctx, store.OrgMemoryQuery{Key: in.Key, Limit: 1})
		if err != nil {
			return nil, pr.orgMemoryErr(ctx, proto.OpRemember, err)
		}
		if len(ms) == 1 && ms[0].Key == in.Key {
			in.Rev = int64(ms[0].Rev)
		}
	}
	m, err := ctl.RememberOrg(ctx, a, store.NewOrgMemory{
		Key: in.Key, Body: in.Body, Kind: store.OrgMemoryKind(in.Kind), Tags: in.Tags, Pinned: in.Pinned,
		Rev: store.Rev(in.Rev), IdempotencyKey: in.Idem,
	})
	if err != nil {
		return nil, pr.orgMemoryErr(ctx, proto.OpRemember, err)
	}
	return proto.WriteResult{ID: m.ID, Rev: int64(m.Rev)}, nil
}

func orgForget(ctx context.Context, pr *served, a store.Actor, in proto.ForgetArgs) (any, *proto.Error) {
	ctl, perr := pr.orgStore()
	if perr != nil {
		return nil, perr
	}
	m, err := ctl.ForgetOrg(ctx, a, in.Key, store.Rev(in.Rev), in.Idem)
	if err != nil {
		return nil, pr.orgMemoryErr(ctx, proto.OpForget, err)
	}
	return proto.WriteResult{ID: m.ID, Rev: int64(m.Rev)}, nil
}

func orgPin(ctx context.Context, pr *served, a store.Actor, in proto.PinArgs) (any, *proto.Error) {
	ctl, perr := pr.orgStore()
	if perr != nil {
		return nil, perr
	}
	m, err := ctl.PinOrg(ctx, a, in.Key, in.Pinned)
	if err != nil {
		return nil, pr.orgMemoryErr(ctx, proto.OpPin, err)
	}
	return proto.WriteResult{ID: m.ID, Rev: int64(m.Rev)}, nil
}

// orgMemoryErr words the refusals particular to organization memory.
func (pr *served) orgMemoryErr(ctx context.Context, op string, err error) *proto.Error {
	if c, ok := errors.AsType[*store.OrgMemoryConflictError](err); ok {
		return proto.Errf(proto.CodeConflict,
			fmt.Sprintf("read it with `aries org --key %s` and retry with --rev %d", c.Key, c.Current),
			c.Error())
	}
	if nf, ok := errors.AsType[*store.OrgMemoryNotFoundError](err); ok {
		return proto.Errf(proto.CodeNotFound, "find the key with `aries org`", nf.Error())
	}
	if le, ok := errors.AsType[*store.OrgMemoryLimitError](err); ok {
		return proto.Errf(proto.CodeInvalid,
			"forget some with `aries admin memory forget KEY`, or ask the server admin to raise org_memories_per_scope under limits: in ariesd's config",
			invalidText(le))
	}
	if se, ok := errors.AsType[*store.SecretError](err); ok {
		return proto.Errf(proto.CodeInvalid,
			proto.FixSecret+" and record the rest; name where it is kept (a vault path or an environment variable) instead",
			invalidText(se))
	}
	return pr.mapErr(ctx, op, "", 0, err)
}

func wireOrg(ms []store.OrgMemory) []proto.Memory {
	out := make([]proto.Memory, len(ms))
	for i, m := range ms {
		out[i] = proto.Memory{ID: m.ID, Scope: "server", Key: m.Key, Body: m.Body, Tags: m.Tags,
			Pinned: m.Pinned, Author: m.Author, UpdatedBy: m.UpdatedBy, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
			Rev: int64(m.Rev)}
	}
	return out
}

// mayGrantAudience reports whether actor may change the audience. The
// name is resolved only then, so a member learns nothing about which
// names are projects.
func (s *Server) mayGrantAudience(actor store.Actor) bool {
	return s.cfg.Control.IsServerAdmin(actor.Principal) || s.cfg.Control.IsOrgAdmin(actor.Principal)
}

func (s *Server) audienceProject(ctx context.Context, sess *session, op, name string) (store.Project, *proto.Error) {
	if !s.mayGrantAudience(sess.actor) {
		var err error
		if op == proto.OpMemoryRevoke {
			_, err = s.cfg.Control.RevokeAudience(ctx, sess.actor, probeProject)
		} else {
			_, _, err = s.cfg.Control.GrantAudience(ctx, sess.actor, probeProject)
		}
		return store.Project{}, s.ctlErr(ctx, sess, op, err)
	}
	p, ok := s.cfg.Control.ProjectNamed(name)
	if !ok {
		return store.Project{}, proto.Errf(proto.CodeNotFound, "list the projects with `aries admin project list`",
			fmt.Sprintf("project %q not found", name))
	}
	return p, nil
}

func (s *Server) projectLabel(ctx context.Context, id string) string {
	p, err := s.cfg.Control.Project(ctx, id)
	if err != nil || p.Name == "" {
		return id
	}
	return p.Name
}

func memoryGrant(ctx context.Context, s *Server, sess *session, in proto.AudienceArgs) (any, *proto.Error) {
	p, perr := s.audienceProject(ctx, sess, proto.OpMemoryGrant, in.Project)
	if perr != nil {
		return nil, perr
	}
	row, changed, err := s.cfg.Control.GrantAudience(ctx, sess.actor, p.ID)
	if err != nil {
		if errors.Is(err, store.ErrInvalid) && strings.Contains(err.Error(), "activate it") {
			return nil, proto.Errf(proto.CodeInvalid, "activate the project, then grant it", invalidText(err))
		}
		return nil, s.ctlErr(ctx, sess, proto.OpMemoryGrant, err)
	}
	return proto.AudienceWriteResult{Project: row.Project, Name: p.Name, Rev: int64(row.Rev), Changed: changed}, nil
}

func memoryRevoke(ctx context.Context, s *Server, sess *session, in proto.AudienceArgs) (any, *proto.Error) {
	p, perr := s.audienceProject(ctx, sess, proto.OpMemoryRevoke, in.Project)
	if perr != nil {
		return nil, perr
	}
	row, err := s.cfg.Control.RevokeAudience(ctx, sess.actor, p.ID)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, proto.OpMemoryRevoke, err)
	}
	return proto.AudienceWriteResult{Project: row.Project, Name: p.Name, Rev: int64(row.Rev), Changed: true}, nil
}

func memoryAudience(ctx context.Context, s *Server, sess *session, _ proto.Empty) (any, *proto.Error) {
	rows, err := s.cfg.Control.Audience(ctx, sess.actor)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, proto.OpMemoryAudience, err)
	}
	out := proto.AudienceListResult{Projects: []proto.AudienceProject{}}
	for _, row := range rows {
		out.Projects = append(out.Projects, proto.AudienceProject{
			Project: row.Project, Name: s.projectLabel(ctx, row.Project), Rev: int64(row.Rev),
		})
	}
	return out, nil
}

func orgAdminGrant(ctx context.Context, s *Server, sess *session, in proto.OrgAdminArgs) (any, *proto.Error) {
	row, changed, err := s.cfg.Control.GrantOrgAdmin(ctx, sess.actor, in.Name)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, proto.OpOrgAdminGrant, err)
	}
	return proto.OrgAdminWriteResult{Name: row.Principal, Rev: int64(row.Rev), Changed: changed}, nil
}

func orgAdminRevoke(ctx context.Context, s *Server, sess *session, in proto.OrgAdminArgs) (any, *proto.Error) {
	row, err := s.cfg.Control.RevokeOrgAdmin(ctx, sess.actor, in.Name)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, proto.OpOrgAdminRevoke, err)
	}
	return proto.OrgAdminWriteResult{Name: row.Principal, Rev: int64(row.Rev), Changed: true}, nil
}

func orgAdminList(ctx context.Context, s *Server, sess *session, _ proto.Empty) (any, *proto.Error) {
	rows, err := s.cfg.Control.OrgAdmins(ctx, sess.actor)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, proto.OpOrgAdminList, err)
	}
	out := proto.OrgAdminListResult{Principals: []proto.OrgAdminRow{}}
	for _, row := range rows {
		out.Principals = append(out.Principals, proto.OrgAdminRow{Name: row.Principal, Rev: int64(row.Rev)})
	}
	return out, nil
}
