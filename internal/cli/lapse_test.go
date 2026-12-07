package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// start and show print one line when the issue's last claim lapsed with
// no handoff since, under the claim line, and none otherwise.
func TestPrintIssueLapse(t *testing.T) {
	t.Parallel()
	is := proto.Issue{ID: "ar-1", Title: "Login", Type: "bug", Status: "in_progress"}
	at := time.Date(2026, 10, 7, 12, 15, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		lapse *proto.Lapse
		want  string
	}{
		{name: "none"},
		{
			name:  "with paths",
			lapse: &proto.Lapse{By: "alice", Session: "sess-a", Epoch: 1, At: at, Paths: []string{"a.go", "b.go", "c.go"}, PathsMore: 2},
			want: "lapsed: the last claim's lease ran out at 2026-10-07 12:15 UTC with no handoff since; " +
				"continue its pushed work, not beside it: likely branch fix/ar-1-login, `git log --all --grep \"Aries: ar-1\"`; " +
				"held by alice (sess-a) at epoch 1; paths a.go, b.go, c.go (+2 more)\n",
		},
		{
			name:  "no paths",
			lapse: &proto.Lapse{By: "alice", Session: "sess-a", Epoch: 3, At: at},
			want: "lapsed: the last claim's lease ran out at 2026-10-07 12:15 UTC with no handoff since; " +
				"continue its pushed work, not beside it: likely branch fix/ar-1-login, `git log --all --grep \"Aries: ar-1\"`; " +
				"held by alice (sess-a) at epoch 3\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var b strings.Builder
			printIssue(&b, proto.ShowResult{Issue: is, Lapse: tc.lapse})
			var got string
			for line := range strings.Lines(b.String()) {
				if strings.HasPrefix(line, "lapsed: ") {
					got = line
				}
			}
			if got != tc.want {
				t.Errorf("lapse line:\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}
