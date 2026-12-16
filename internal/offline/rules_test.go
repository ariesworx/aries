package offline

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// An update without a rev reads the issue's rev first; when that read
// does not reach the server, the update is not queued, since only the
// server knows the rev (design §18.3). Every other refusal is the read's
// own.
func TestCurrentRev(t *testing.T) {
	t.Parallel()
	away := proto.Errf(proto.CodeUnavailable, "check your network", "cannot reach aries.example.com:443")
	gone := proto.Errf(proto.CodeNotFound, "", "no issue ar-x")
	for _, tc := range []struct {
		name     string
		rev      int64
		reply    error
		want     int64
		needsRev bool
		err      error
		reads    int
	}{
		{"a rev given", 4, away, 4, false, nil, 0},
		{"the rev read", 0, nil, 7, false, nil, 1},
		{"the server not reached", 0, away, 0, true, away, 1},
		{"the read refused", 0, gone, 0, false, gone, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reads := 0
			call := func(_ context.Context, op string, args, result any) error {
				reads++
				if op != proto.OpShow || args.(proto.ShowArgs).ID != "ar-x" {
					t.Errorf("read %s %+v, want show of ar-x", op, args)
				}
				if tc.reply != nil {
					return tc.reply
				}
				result.(*proto.ShowResult).Issue.Rev = 7
				return nil
			}
			rev, needsRev, err := CurrentRev(t.Context(), call, "ar-x", tc.rev)
			if rev != tc.want || needsRev != tc.needsRev || !errors.Is(err, tc.err) || reads != tc.reads {
				t.Errorf("CurrentRev = %d, %v, %v after %d reads; want %d, %v, %v after %d",
					rev, needsRev, err, reads, tc.want, tc.needsRev, tc.err, tc.reads)
			}
		})
	}
}

// The CLI and the MCP server say alike why a read is not answered from
// this machine's copy.
func TestNotFromCopy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		last time.Time
		want string
	}{
		{time.Time{}, "ready is not answered from this machine's copy, since it says what others are doing now (this machine has no record of reaching the server)"},
		{time.Date(2026, 12, 16, 9, 5, 0, 0, time.FixedZone("", 3600)),
			"ready is not answered from this machine's copy, since it says what others are doing now (server last reached 2026-12-16 08:05 UTC)"},
	} {
		if got := NotFromCopy("ready", tc.last); got != tc.want {
			t.Errorf("NotFromCopy(ready, %v) = %q, want %q", tc.last, got, tc.want)
		}
	}
}
