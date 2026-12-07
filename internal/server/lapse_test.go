package server

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// A start after an earlier claim lapsed, and a show until a handoff
// follows, say so: who held it, under which epoch, when its lease ran
// out and the files its commits touched. A result field only, with no
// protocol change.
func TestStartAndShowTellALapse(t *testing.T) {
	t.Parallel()
	clk := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return clk }
	advance := func(d time.Duration) { mu.Lock(); defer mu.Unlock(); clk = clk.Add(d) }
	s, _ := newServerClock(t, Limits{}, now)

	is := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "left half done"})
	first := mustCall[proto.StartResult](t, s, alice, proto.OpStart, proto.StartArgs{ID: is.ID})
	if first.Lapse != nil {
		t.Errorf("first start's lapse = %+v, want none", first.Lapse)
	}
	mustCall[proto.ClaimsResult](t, s, alice, proto.OpRenew,
		proto.RenewArgs{Paths: map[string][]string{is.ID: {"a.go", "b.go"}}})
	expiry := first.Claim.ExpiresAt
	advance(20 * time.Minute) // past alice's 15-minute lease; the reaper is not running

	got := mustCall[proto.StartResult](t, s, bob, proto.OpStart, proto.StartArgs{ID: is.ID})
	want := &proto.Lapse{By: first.Claim.By, Session: first.Claim.Session, Epoch: 1, At: expiry, Paths: []string{"a.go", "b.go"}}
	if !lapseEqual(got.Lapse, want) {
		t.Errorf("start's lapse = %+v, want %+v", got.Lapse, want)
	}
	sh := mustCall[proto.ShowResult](t, s, bob, proto.OpShow, proto.ShowArgs{ID: is.ID})
	if !lapseEqual(sh.Lapse, want) {
		t.Errorf("show's lapse = %+v, want %+v", sh.Lapse, want)
	}

	// Once bob hands off, the handoff says where the work stands.
	mustCall[proto.HandoffResult](t, s, bob, proto.OpHandoff, proto.HandoffArgs{ID: is.ID, Note: "picked up alice's branch"})
	if sh := mustCall[proto.ShowResult](t, s, bob, proto.OpShow, proto.ShowArgs{ID: is.ID}); sh.Lapse != nil {
		t.Errorf("show's lapse after a handoff = %+v, want none", sh.Lapse)
	}
}

func lapseEqual(a, b *proto.Lapse) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.By == b.By && a.Session == b.Session && a.Epoch == b.Epoch && a.At.Equal(b.At) &&
		slices.Equal(a.Paths, b.Paths) && a.PathsMore == b.PathsMore
}
