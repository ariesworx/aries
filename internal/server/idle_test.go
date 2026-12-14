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
		{"not whole hours", 90 * time.Minute, 90 * time.Minute},
		{"a day", 24 * time.Hour, 24 * time.Hour},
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

// The form a renewal sends is the config's, whole.
func TestCompactDuration(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		15 * time.Minute: "15m", 30 * time.Minute: "30m", 90 * time.Minute: "1h30m",
		2 * time.Hour: "2h", 24 * time.Hour: "1d", 23*time.Hour + 59*time.Minute: "23h59m",
		15*time.Minute + 30*time.Second: "15m30s", time.Hour + 30*time.Second: "1h0m30s",
	} {
		got := compactDuration(d)
		if got != want {
			t.Errorf("compactDuration(%v) = %q, want %q", d, got, want)
		}
		// What a client reads back is the setting, whole.
		if back, err := proto.ParseDuration(got); err != nil || back != d {
			t.Errorf("proto.ParseDuration(%q) = %v, %v; want %v", got, back, err, d)
		}
	}
}
