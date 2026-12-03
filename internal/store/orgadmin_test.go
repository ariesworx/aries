package store

import (
	"errors"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

func TestGrantOrgAdmin(t *testing.T) {
	t.Parallel()
	c, clk := clockControl(t, ControlOptions{})
	ctx := t.Context()
	mustPrincipal(t, c, "alice")
	mustPrincipal(t, c, "bob")
	seq := controlSeq(t, c)
	got, changed, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "alice")
	if err != nil || !changed || got.Principal != "alice" || got.AddedBy != "dana" || got.Rev != 1 || !got.AddedAt.Equal(clk.now()) {
		t.Fatalf("GrantOrgAdmin(alice) = %+v, changed %v, %v", got, changed, err)
	}
	if !c.IsOrgAdmin("alice") || c.IsOrgAdmin("dana") {
		t.Errorf("IsOrgAdmin(alice) = %v, dana = %v; want alice only", c.IsOrgAdmin("alice"), c.IsOrgAdmin("dana"))
	}
	evs, err := c.Events(ctx, seq, 0)
	if err != nil || len(evs) != 1 || evs[0].Op != OpOrgAdminGrant || evs[0].Target != "principal:alice" || evs[0].Actor.Principal != "dana" {
		t.Fatalf("events = %+v, %v; want org_admin.grant of alice by dana", evs, err)
	}
	seq = controlSeq(t, c)
	again, changed, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "alice")
	if err != nil || changed || again.Rev != 1 || controlSeq(t, c) != seq {
		t.Errorf("a second grant = %+v, changed %v, %v; want the same row and no event", again, changed, err)
	}

	mustPrincipal(t, c, "owner")
	if _, err := c.AddNewPrincipal(ctx, dana, NewPrincipal{Name: "worker", Kind: KindAgent, Owner: "owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddNewPrincipal(ctx, dana, NewPrincipal{Name: "ci-bot", Kind: KindService, Owner: "owner"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"worker", "ci-bot"} {
		seq = controlSeq(t, c)
		if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, name); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "person") {
			t.Errorf("GrantOrgAdmin(%s) = %v, want ErrInvalid naming a person", name, err)
		}
		if controlSeq(t, c) != seq || c.IsOrgAdmin(name) {
			t.Errorf("GrantOrgAdmin(%s) wrote a row", name)
		}
	}
	if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GrantOrgAdmin(nobody) = %v, want ErrNotFound", err)
	}
	if _, err := c.DisablePrincipal(ctx, dana, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "bob"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("GrantOrgAdmin(disabled) = %v, want ErrInvalid naming disabled", err)
	}

	// An org admin does not grant the role, add a principal, or add a key.
	org := Actor{Principal: "alice", Session: proto.CLISession, Machine: "laptop-a"}
	seq = controlSeq(t, c)
	if _, _, err := c.GrantOrgAdmin(ctx, org, "owner"); !errors.Is(err, ErrForbidden) || !strings.Contains(err.Error(), "server admin") {
		t.Errorf("org admin granting the role = %v, want forbidden for a server admin", err)
	}
	if _, err := c.AddPrincipal(ctx, org, "erin", ""); !errors.Is(err, ErrForbidden) {
		t.Errorf("org admin AddPrincipal = %v, want forbidden", err)
	}
	line, _ := testKey(t, "bob-key")
	if _, err := c.AddKey(ctx, org, "owner", line); !errors.Is(err, ErrForbidden) {
		t.Errorf("org admin AddKey = %v, want forbidden", err)
	}
	if controlSeq(t, c) != seq {
		t.Errorf("the refused acts recorded events")
	}

	listed, err := c.OrgAdmins(ctx, danaAdminCLI)
	if err != nil || len(listed) != 1 || listed[0].Principal != "alice" {
		t.Fatalf("OrgAdmins = %+v, %v; want alice", listed, err)
	}
	gone, err := c.RevokeOrgAdmin(ctx, danaAdminCLI, "alice")
	if err != nil || gone.Principal != "alice" || c.IsOrgAdmin("alice") {
		t.Fatalf("RevokeOrgAdmin = %+v, %v; IsOrgAdmin %v", gone, err, c.IsOrgAdmin("alice"))
	}
	if _, err := c.RevokeOrgAdmin(ctx, danaAdminCLI, "alice"); !errors.Is(err, ErrNotFound) {
		t.Errorf("RevokeOrgAdmin of a principal without the role = %v, want ErrNotFound", err)
	}
}

func TestOrgAdminCap(t *testing.T) {
	t.Parallel()
	c := openControl(t, newDSN(t), ControlOptions{Limits: ControlLimits{OrgAdmins: 2}})
	ctx := t.Context()
	for _, name := range []string{"alice", "bob", "carol"} {
		mustPrincipal(t, c, name)
	}
	if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "carol"); !errors.As(err, new(*ControlLimitError)) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("past the cap = %v, want ControlLimitError", err)
	}
	if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "alice"); err != nil {
		t.Errorf("granting alice again at the cap = %v, want the existing row", err)
	}
	if _, err := c.RevokeOrgAdmin(ctx, danaAdminCLI, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "carol"); err != nil || !changed {
		t.Errorf("grant after a revoke = changed %v, %v", changed, err)
	}
}

func TestGrantAudience(t *testing.T) {
	t.Parallel()
	c, clk := clockControl(t, ControlOptions{})
	ctx := t.Context()
	mustProject(t, c, projA)
	mustPrincipal(t, c, "alice")
	if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "alice"); err != nil {
		t.Fatal(err)
	}
	org := Actor{Principal: "alice", Session: proto.CLISession, Machine: "laptop-a"}
	seq := controlSeq(t, c)
	got, changed, err := c.GrantAudience(ctx, org, projA)
	if err != nil || !changed || got.Project != projA || got.AddedBy != "alice" || got.Rev != 1 || !got.AddedAt.Equal(clk.now()) {
		t.Fatalf("GrantAudience = %+v, changed %v, %v", got, changed, err)
	}
	if !c.InAudience(projA) {
		t.Error("InAudience after the grant is false")
	}
	evs, err := c.Events(ctx, seq, 0)
	if err != nil || len(evs) != 1 || evs[0].Op != OpMemoryGrant || evs[0].Target != "audience:"+projA {
		t.Fatalf("events = %+v, %v; want memory.grant", evs, err)
	}
	seq = controlSeq(t, c)
	if _, changed, err := c.GrantAudience(ctx, danaAdminCLI, projA); err != nil || changed || controlSeq(t, c) != seq {
		t.Errorf("a second grant = changed %v, %v; want no event", changed, err)
	}
	rows, err := c.Audience(ctx, org)
	if err != nil || len(rows) != 1 || rows[0].Project != projA {
		t.Fatalf("Audience = %+v, %v", rows, err)
	}

	// A member of the project, who is not an org admin, grants nothing.
	mustPrincipal(t, c, "bob", projA+"=member")
	member := Actor{Principal: "bob", Session: proto.CLISession, Machine: "laptop-b"}
	seq = controlSeq(t, c)
	if _, _, err := c.GrantAudience(ctx, member, projA); !errors.Is(err, ErrForbidden) {
		t.Errorf("a member granting = %v, want forbidden", err)
	}
	if controlSeq(t, c) != seq {
		t.Error("the refused grant recorded an event")
	}

	p := newProject(projC)
	if _, err := c.AddProject(ctx, dana, p); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GrantAudience(ctx, org, projC); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "activate") {
		t.Errorf("grant of a project being created = %v, want ErrInvalid naming activate", err)
	}
	if _, _, err := c.GrantAudience(ctx, org, projB); !errors.Is(err, ErrNotFound) {
		t.Errorf("grant of an unknown project = %v, want ErrNotFound", err)
	}
	if _, err := c.ArchiveProject(ctx, dana, projA); err != nil {
		t.Fatal(err)
	}
	gone, err := c.RevokeAudience(ctx, org, projA)
	if err != nil || gone.Project != projA || c.InAudience(projA) {
		t.Fatalf("revoke after archive = %+v, %v; InAudience %v", gone, err, c.InAudience(projA))
	}
	if _, err := c.RevokeAudience(ctx, org, projA); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoke of a project not in the audience = %v, want ErrNotFound", err)
	}
}

func TestOrgWriteRefusals(t *testing.T) {
	t.Parallel()
	c := newControl(t)
	ctx := t.Context()
	mustProject(t, c, projA)
	mustPrincipal(t, c, "alice")
	mustPrincipal(t, c, "owner")
	if _, err := c.AddNewPrincipal(ctx, dana, NewPrincipal{Name: "worker", Kind: KindAgent, Owner: "owner"}); err != nil {
		t.Fatal(err)
	}
	seq := controlSeq(t, c)
	member := Actor{Principal: "alice", Session: proto.CLISession, Machine: "laptop-a"}
	if _, err := c.RememberOrg(ctx, member, NewOrgMemory{Key: "k", Body: "x"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a member remembering = %v, want forbidden", err)
	}
	if controlSeq(t, c) != seq || orgRows(t, c, "org_memories") != 0 {
		t.Error("the refused remember wrote a row or an event")
	}
	agent := Actor{Principal: "worker", Session: proto.CLISession, Machine: "runner", Kind: KindAgent}
	if _, _, err := c.GrantAudience(ctx, agent, projA); !errors.Is(err, ErrForbidden) || !strings.Contains(err.Error(), "person") {
		t.Errorf("an agent granting = %v, want forbidden for a person", err)
	}
	off := Actor{Principal: "dana", Session: "sess-d", Machine: "laptop-d"}
	if _, _, err := c.GrantAudience(ctx, off, projA); !errors.Is(err, ErrForbidden) || !strings.Contains(err.Error(), "terminal") {
		t.Errorf("a server admin off the terminal = %v, want forbidden", err)
	}
	if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RememberOrg(ctx, member, NewOrgMemory{Key: "k", Body: "x"}); err != nil {
		t.Errorf("an org admin remembering = %v", err)
	}
	if _, err := c.DisablePrincipal(ctx, dana, "alice"); err != nil {
		t.Fatal(err)
	}
	if c.IsOrgAdmin("alice") {
		t.Error("a disabled org admin still has the power")
	}
	if _, err := c.RememberOrg(ctx, member, NewOrgMemory{Key: "k2", Body: "x"}); !errors.Is(err, ErrForbidden) {
		t.Errorf("a disabled org admin remembering = %v, want forbidden", err)
	}
	// The row stays, and enabling the principal brings the power back.
	if n := orgRows(t, c, "org_admins"); n != 1 {
		t.Errorf("org_admins has %d rows, want the disabled principal's row kept", n)
	}
	if _, err := c.EnablePrincipal(ctx, dana, "alice"); err != nil {
		t.Fatal(err)
	}
	if !c.IsOrgAdmin("alice") {
		t.Error("enabling the principal did not restore the role")
	}
}

// The index a store opens with holds grants another store committed.
func TestOrgIndexReloads(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	c := openControl(t, dsn, ControlOptions{})
	ctx := t.Context()
	mustProject(t, c, projA)
	mustPrincipal(t, c, "alice")
	if _, _, err := c.GrantOrgAdmin(ctx, danaAdminCLI, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GrantAudience(ctx, danaAdminCLI, projA); err != nil {
		t.Fatal(err)
	}
	again := openControl(t, dsn, ControlOptions{})
	if !again.IsOrgAdmin("alice") || !again.InAudience(projA) {
		t.Errorf("a store opened after the grants: org admin %v, audience %v", again.IsOrgAdmin("alice"), again.InAudience(projA))
	}
}
