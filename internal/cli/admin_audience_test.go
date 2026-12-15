package cli

import (
	"bytes"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// A grant or revoke of a project in organization memory's audience names
// what it did (ar-6nscwprb).
func TestWroteAudience(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		action string
		out    proto.AudienceWriteResult
		want   string
	}{
		{"grant", proto.AudienceWriteResult{Project: "p-1", Name: "widget", Changed: true}, "widget granted\n"},
		{"grant", proto.AudienceWriteResult{Project: "p-1", Name: "widget"}, "widget unchanged\n"},
		{"revoke", proto.AudienceWriteResult{Project: "p-1", Name: "widget", Changed: true}, "widget revoked\n"},
		{"revoke", proto.AudienceWriteResult{Project: "p-1", Name: "widget"}, "widget revoked\n"},
		{"revoke", proto.AudienceWriteResult{Project: "p-1", Changed: true}, "p-1 revoked\n"},
	} {
		var b bytes.Buffer
		r := &runner{env: Env{Stdout: &b}}
		if err := r.wroteAudience(tc.action, tc.out); err != nil {
			t.Fatal(err)
		}
		if b.String() != tc.want {
			t.Errorf("wroteAudience(%s, %+v) = %q, want %q", tc.action, tc.out, b.String(), tc.want)
		}
	}
}
