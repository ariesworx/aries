package cli

import (
	"bytes"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// A grant or revoke of the organization's admin role names what it did.
func TestWroteOrgAdmin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		action  string
		changed bool
		want    string
	}{
		{"grant", true, "alice granted\n"},
		{"grant", false, "alice unchanged\n"},
		{"revoke", true, "alice revoked\n"},
		{"revoke", false, "alice revoked\n"},
	} {
		var b bytes.Buffer
		r := &runner{env: Env{Stdout: &b}}
		if err := r.wroteOrgAdmin(tc.action, proto.OrgAdminWriteResult{Name: "alice", Rev: 2, Changed: tc.changed}); err != nil {
			t.Fatal(err)
		}
		if b.String() != tc.want {
			t.Errorf("wroteOrgAdmin(%s, changed %v) = %q, want %q", tc.action, tc.changed, b.String(), tc.want)
		}
	}
}
