package server

import (
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// A renewal names the server's mcp_idle (docs/design/idle-claims.md),
// 30 minutes unless the server sets another, in a form proto.ParseDuration
// reads: how long aries mcp renews for a session seen at no work.
func TestRenewSendsMCPIdle(t *testing.T) {
	t.Parallel()
	agent := store.Actor{Principal: "alice", Session: "s-agent", Machine: "laptop-a"}
	for _, tc := range []struct {
		name string
		set  time.Duration
		want time.Duration
	}{
		{"default", 0, 30 * time.Minute},
		{"set", 2 * time.Hour, 2 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newServerWith(t, Limits{MCPIdle: Duration(tc.set)})
			a := mustCall[proto.WriteResult](t, s, agent, proto.OpCreate, proto.CreateArgs{Title: "work"})
			mustCall[proto.StartResult](t, s, agent, proto.OpStart, proto.StartArgs{ID: a.ID, Lease: "15m"})
			r := mustCall[proto.ClaimsResult](t, s, agent, proto.OpRenew, proto.RenewArgs{Lease: "15m"})
			got, err := proto.ParseDuration(r.Idle)
			if err != nil || got != tc.want {
				t.Fatalf("renew's idle = %q (%v), want %s", r.Idle, err, tc.want)
			}
			if len(r.Claims) != 1 {
				t.Errorf("renew's claims = %+v, want the one taken", r.Claims)
			}
		})
	}
}
