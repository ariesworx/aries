package server

import (
	"cmp"
	"context"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// The role @coordinators (docs/design/messages.md §3.1): `aries admin
// coordinator`. The control store decides who may grant and revoke (a
// project's admin or a server admin) and that the grantee is a member;
// the list is guarded here, as the members' is.

func coordinatorGrant(ctx context.Context, s *Server, sess *session, in proto.CoordinatorArgs) (any, *proto.Error) {
	const op = proto.OpCoordinatorGrant
	p, perr := s.project(ctx, sess, op, in.Project, in.Name)
	if perr != nil {
		return nil, perr
	}
	co, changed, err := s.cfg.Control.GrantCoordinator(ctx, sess.actor, in.Name, p.ID)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	return proto.CoordinatorWriteResult{Name: co.Principal, Project: p.ID, ProjectName: p.Name, Rev: int64(co.Rev), Changed: changed}, nil
}

func coordinatorRevoke(ctx context.Context, s *Server, sess *session, in proto.CoordinatorArgs) (any, *proto.Error) {
	const op = proto.OpCoordinatorRevoke
	p, perr := s.project(ctx, sess, op, in.Project, in.Name)
	if perr != nil {
		return nil, perr
	}
	co, err := s.cfg.Control.RevokeCoordinator(ctx, sess.actor, in.Name, p.ID)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	return proto.CoordinatorWriteResult{Name: co.Principal, Project: p.ID, ProjectName: p.Name, Rev: int64(co.Rev), Changed: true}, nil
}

// coordinatorList lists a project's coordinators to its admins and the
// server's.
func coordinatorList(ctx context.Context, s *Server, sess *session, in proto.CoordinatorListArgs) (any, *proto.Error) {
	const op = proto.OpCoordinatorList
	ctl, actor := s.cfg.Control, sess.actor.Principal
	p, perr := s.project(ctx, sess, op, in.Project, "")
	if perr != nil {
		return nil, perr
	}
	if ctl.Access(actor, p.ID).Role != store.RoleAdmin {
		return nil, accessErr(&store.AccessError{Actor: actor, Op: store.Op(op), Project: cmp.Or(in.Project, p.ID), Reason: store.AccessAdmin})
	}
	all, err := ctl.Coordinators(ctx, p.ID)
	if err != nil {
		return nil, s.ctlErr(ctx, sess, op, err)
	}
	out := proto.CoordinatorListResult{Project: p.ID, ProjectName: p.Name, Coordinators: []proto.CoordinatorRow{}}
	for _, co := range all {
		out.Coordinators = append(out.Coordinators, proto.CoordinatorRow{Name: co.Principal, GrantedBy: co.GrantedBy, GrantedAt: co.GrantedAt})
	}
	return out, nil
}
