package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestGrantCoordinator(t *testing.T) {
	t.Parallel()
	c, clk := clockControl(t, ControlOptions{})
	ctx := t.Context()
	mustProject(t, c, projA)
	mustProject(t, c, projB)
	mustPrincipal(t, c, "alice", projA+"=admin")
	mustPrincipal(t, c, "bob", projA+"=member")
	mustPrincipal(t, c, "carol", projB+"=member")
	alice := Actor{Principal: "alice", Session: "sess-a", Machine: "laptop-a"}

	seq := controlSeq(t, c)
	got, changed, err := c.GrantCoordinator(ctx, alice, "bob", projA)
	if err != nil || !changed || got.Principal != "bob" || got.Project != projA || got.GrantedBy != "alice" || got.Rev != 1 || !got.GrantedAt.Equal(clk.now()) {
		t.Fatalf("GrantCoordinator(bob) by a project admin = %+v, changed %v, %v", got, changed, err)
	}
	if !c.IsCoordinator("bob", projA) || c.IsCoordinator("bob", projB) || c.IsCoordinator("alice", projA) {
		t.Errorf("IsCoordinator: bob in a %v, in b %v, alice in a %v; want bob in a alone",
			c.IsCoordinator("bob", projA), c.IsCoordinator("bob", projB), c.IsCoordinator("alice", projA))
	}
	if got := c.ProjectCoordinators(projA); !slices.Equal(got, []string{"bob"}) {
		t.Errorf("ProjectCoordinators(a) = %v; want bob", got)
	}
	evs, err := c.Events(ctx, seq, 0)
	if err != nil || len(evs) != 1 || evs[0].Op != OpCoordinatorGrant || evs[0].Target != projA+"/bob" || evs[0].Actor.Principal != "alice" {
		t.Fatalf("events = %+v, %v; want coordinator.grant of bob in a by alice", evs, err)
	}

	seq = controlSeq(t, c)
	again, changed, err := c.GrantCoordinator(ctx, alice, "bob", projA)
	if err != nil || changed || again.Rev != 1 || controlSeq(t, c) != seq {
		t.Errorf("a second grant = %+v, changed %v, %v; want the same row and no event", again, changed, err)
	}

	// The grantee must be a member of the project, active, and known.
	if _, _, err := c.GrantCoordinator(ctx, dana, "carol", projA); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "member") {
		t.Errorf("GrantCoordinator(a non-member) = %v; want ErrInvalid naming membership", err)
	}
	if _, _, err := c.GrantCoordinator(ctx, dana, "nobody", projA); !errors.Is(err, ErrNotFound) {
		t.Errorf("GrantCoordinator(nobody) = %v; want ErrNotFound", err)
	}
	// A project admin grants only in the projects they administer; a
	// member grants nothing.
	if _, _, err := c.GrantCoordinator(ctx, alice, "carol", projB); !errors.Is(err, ErrForbidden) {
		t.Errorf("a project admin of a granting in b = %v; want ErrForbidden", err)
	}
	bob := Actor{Principal: "bob", Session: "sess-b", Machine: "laptop-b"}
	if _, _, err := c.GrantCoordinator(ctx, bob, "alice", projA); !errors.Is(err, ErrForbidden) {
		t.Errorf("a member granting = %v; want ErrForbidden", err)
	}
	// A server admin grants anywhere.
	if _, changed, err := c.GrantCoordinator(ctx, dana, "carol", projB); err != nil || !changed {
		t.Errorf("a server admin granting in b = changed %v, %v", changed, err)
	}
	if _, err := c.DisablePrincipal(ctx, dana, "carol"); err != nil {
		t.Fatal(err)
	}
	if c.IsCoordinator("carol", projB) || len(c.ProjectCoordinators(projB)) != 0 {
		t.Errorf("a disabled coordinator still counts")
	}
	// Disabling keeps the row: enabled again, carol coordinates again.
	if _, err := c.EnablePrincipal(ctx, dana, "carol"); err != nil {
		t.Fatal(err)
	}
	if !c.IsCoordinator("carol", projB) || !slices.Equal(c.ProjectCoordinators(projB), []string{"carol"}) {
		t.Errorf("an enabled coordinator does not count again")
	}
	mustPrincipal(t, c, "erin", projA+"=member")
	if _, err := c.DisablePrincipal(ctx, dana, "erin"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GrantCoordinator(ctx, dana, "erin", projA); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("GrantCoordinator(disabled) = %v; want ErrInvalid naming disabled", err)
	}

	listed, err := c.Coordinators(ctx, projA)
	if err != nil || len(listed) != 1 || listed[0].Principal != "bob" {
		t.Fatalf("Coordinators(a) = %+v, %v; want bob", listed, err)
	}
	if _, err := c.RevokeCoordinator(ctx, bob, "bob", projA); !errors.Is(err, ErrForbidden) {
		t.Errorf("a member revoking = %v; want ErrForbidden", err)
	}
	seq = controlSeq(t, c)
	gone, err := c.RevokeCoordinator(ctx, alice, "bob", projA)
	if err != nil || gone.Principal != "bob" || c.IsCoordinator("bob", projA) {
		t.Fatalf("RevokeCoordinator = %+v, %v; IsCoordinator %v", gone, err, c.IsCoordinator("bob", projA))
	}
	evs, err = c.Events(ctx, seq, 0)
	if err != nil || len(evs) != 1 || evs[0].Op != OpCoordinatorRevoke || evs[0].Target != projA+"/bob" {
		t.Fatalf("events = %+v, %v; want coordinator.revoke of bob in a", evs, err)
	}
	if _, err := c.RevokeCoordinator(ctx, alice, "bob", projA); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking a principal without the role = %v; want ErrNotFound", err)
	}
}

// Ending the membership ends the grant, in the same write.
func TestRemoveMemberEndsCoordinator(t *testing.T) {
	t.Parallel()
	c := newControl(t)
	ctx := t.Context()
	mustProject(t, c, projA)
	mustPrincipal(t, c, "bob", projA+"=member")
	if _, _, err := c.GrantCoordinator(ctx, dana, "bob", projA); err != nil {
		t.Fatal(err)
	}
	seq := controlSeq(t, c)
	if _, err := c.RemoveMember(ctx, dana, "bob", projA); err != nil {
		t.Fatal(err)
	}
	if c.IsCoordinator("bob", projA) {
		t.Errorf("bob still coordinates a project he left")
	}
	listed, err := c.Coordinators(ctx, projA)
	if err != nil || len(listed) != 0 {
		t.Errorf("Coordinators after the removal = %+v, %v; want none", listed, err)
	}
	evs, err := c.Events(ctx, seq, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ops []Op
	for _, e := range evs {
		ops = append(ops, e.Op)
	}
	if !slices.Equal(ops, []Op{OpCoordinatorRevoke, OpMemberRemove}) {
		t.Errorf("events of the removal = %v; want coordinator.revoke, member.remove", ops)
	}
	// Back as a member, bob is no coordinator until granted again.
	if _, err := c.SetMember(ctx, dana, "bob", projA, RoleMember); err != nil {
		t.Fatal(err)
	}
	if c.IsCoordinator("bob", projA) {
		t.Errorf("a new membership brought the old grant back")
	}
}

// TestCoordinatorMigrationListed: 0009 follows 0008 on the control
// schema and is not a project migration.
func TestCoordinatorMigrationListed(t *testing.T) {
	t.Parallel()
	control, err := Migrations(true)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(control, "0009_coordinators"); i < 1 || control[i-1] != "0008_organization_memory" {
		t.Fatalf("Migrations(true) = %q, want 0009_coordinators after 0008_organization_memory", control)
	}
	project, err := Migrations(false)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(project, "0009_coordinators") {
		t.Fatalf("Migrations(false) = %q, want no coordinators migration", project)
	}
}

// A control schema at v0.11.0's 0008 is upgraded to 0009 with the table
// empty, so nobody coordinates until a grant.
func TestCoordinatorMigration(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	migrateControlPrefix(t, dsn, 8)
	c := openControl(t, dsn, ControlOptions{})
	d, err := ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	all, err := Migrations(true)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := testDB(t, dsn).Migrated(t.Context(), d.Schema, true); err != nil || got != len(all) {
		t.Fatalf("Migrated(control) = %d, %v; want %d", got, err, len(all))
	}
	if n := orgRows(t, c, "coordinators"); n != 0 {
		t.Errorf("coordinators has %d rows after the migration, want 0", n)
	}
}

// The grants survive a reopen: the index is loaded from the table.
func TestCoordinatorsLoaded(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	c := openControl(t, dsn, ControlOptions{})
	mustProject(t, c, projA)
	mustPrincipal(t, c, "bob", projA+"=member")
	if _, _, err := c.GrantCoordinator(t.Context(), dana, "bob", projA); err != nil {
		t.Fatal(err)
	}
	again := openControl(t, dsn, ControlOptions{})
	if !again.IsCoordinator("bob", projA) {
		t.Errorf("a reopened control store lost the grant")
	}
}

func TestCoordinatorCap(t *testing.T) {
	t.Parallel()
	c := openControl(t, newDSN(t), ControlOptions{Limits: ControlLimits{Coordinators: 2}})
	ctx := t.Context()
	mustProject(t, c, projA)
	mustProject(t, c, projB)
	for _, name := range []string{"alice", "bob", "carol"} {
		mustPrincipal(t, c, name, projA+"=member", projB+"=member")
	}
	for _, name := range []string{"alice", "bob"} {
		if _, _, err := c.GrantCoordinator(ctx, dana, name, projA); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := c.GrantCoordinator(ctx, dana, "carol", projA)
	if limit, ok := errors.AsType[*ControlLimitError](err); !ok || limit.Limit != "coordinators_per_project" || !errors.Is(err, ErrInvalid) {
		t.Fatalf("past the cap = %v; want ControlLimitError of coordinators_per_project", err)
	}
	if _, _, err := c.GrantCoordinator(ctx, dana, "alice", projA); err != nil {
		t.Errorf("granting alice again at the cap = %v; want the existing row", err)
	}
	if _, changed, err := c.GrantCoordinator(ctx, dana, "carol", projB); err != nil || !changed {
		t.Errorf("the cap is per project: a grant in b = changed %v, %v", changed, err)
	}
	if _, err := c.RevokeCoordinator(ctx, dana, "bob", projA); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := c.GrantCoordinator(ctx, dana, "carol", projA); err != nil || !changed {
		t.Errorf("grant after a revoke = changed %v, %v", changed, err)
	}
}
