package e2e

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// TestAdminCoordinator runs `aries admin coordinator` through the daemon:
// a server admin grants the role to a member, lists it and revokes it,
// with text and --json; a principal who is no member is refused.
func TestAdminCoordinator(t *testing.T) {
	t.Parallel()
	w := adminWorld(t)
	dana := w.newUser("dana", "")
	dana.ok("admin", "principal", "add", "bob")
	dana.ok("admin", "principal", "add", "erin", "--no-project")

	if got := dana.ok("admin", "coordinator", "grant", "bob"); got != "bob granted in first\n" {
		t.Errorf("coordinator grant: %q", got)
	}
	if got := decode[proto.CoordinatorWriteResult](t, dana.ok("admin", "coordinator", "grant", "bob", "--json")); got.Changed || got.Name != "bob" || got.ProjectName != "first" {
		t.Errorf("coordinator grant again --json: %+v; want unchanged", got)
	}
	if got := dana.ok("admin", "coordinator", "list"); !strings.HasPrefix(got, "bob granted by dana ") {
		t.Errorf("coordinator list: %q", got)
	}
	e := dana.refused(proto.CodeInvalid, "admin", "coordinator", "grant", "erin")
	if !strings.Contains(e.Message, "not a member") {
		t.Errorf("granting a non-member: %+v", e)
	}
	if got := decode[proto.CoordinatorListResult](t, dana.ok("admin", "coordinator", "list", "--json")); len(got.Coordinators) != 1 ||
		got.Coordinators[0].Name != "bob" || got.Coordinators[0].GrantedBy != "dana" || got.Coordinators[0].GrantedAt.IsZero() {
		t.Errorf("coordinator list --json: %+v", got)
	}
	if got := decode[proto.CoordinatorWriteResult](t, dana.ok("admin", "coordinator", "revoke", "bob", "--json")); !got.Changed || got.Name != "bob" || got.ProjectName != "first" {
		t.Errorf("coordinator revoke --json: %+v", got)
	}
	dana.ok("admin", "coordinator", "grant", "bob")
	if got := dana.ok("admin", "coordinator", "revoke", "bob"); got != "bob revoked in first\n" {
		t.Errorf("coordinator revoke: %q", got)
	}
	if got := dana.ok("admin", "coordinator", "list"); got != "no coordinators in first\n" {
		t.Errorf("coordinator list with none: %q", got)
	}
	if e := dana.refused(proto.CodeNotFound, "admin", "coordinator", "revoke", "bob"); !strings.Contains(e.Fix, "aries admin coordinator list") {
		t.Errorf("revoking again: %+v", e)
	}
	if got := decode[proto.CoordinatorListResult](t, dana.ok("admin", "coordinator", "list", "--json")); len(got.Coordinators) != 0 || got.ProjectName != "first" {
		t.Errorf("coordinator list --json after the revoke: %+v", got)
	}
}
