package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// prime marks a ready issue handed off as awaiting landing, and says, in
// one notice, which checks have gone unreported while issues wait for
// them.
func TestPrimeHandedOffAndStale(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f := &fakeConn{who: "alice", reply: func(op string, _ any) (any, error) {
		switch op {
		case proto.OpReady:
			return proto.ListResult{Issues: []proto.Summary{{ID: "ar-a1", Title: "free", Status: "open", Priority: 1},
				{ID: "ar-b2", Title: "merged", Status: "open", Priority: 0, HandedOff: &at}}}, nil
		case proto.OpDates:
			return proto.DatesResult{Until: at.Add(48 * time.Hour),
				Landing: []proto.DigestItem{{ID: "ar-b2", Title: "merged", Priority: 0, At: at, Note: "landed (no report yet)"}},
				Stale:   []proto.StaleCheck{{Check: "build", Last: &at, Waiting: 1}, {Check: "landed", Waiting: 2}},
				Totals:  proto.DateTotals{Landing: 1}}, nil
		}
		return proto.ListResult{Issues: []proto.Summary{}}, nil
	}}
	p, err := BuildPrime(t.Context(), f, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	txt := p.Text()
	for _, want := range []string{
		"notice: checks unreported for over 1d while issues await landing: build (last 2026-12-01T09:00Z, 1 waiting), " +
			"landed (never reported, 2 waiting); is whatever reports them (aries land, a CI job) running?\n",
		"ready:\n  ar-a1 P1 \"free\"\n  ar-b2 P0 \"merged\" awaiting landing, handed off 2026-12-01T09:00Z\n",
		"awaiting landing:\n  ar-b2 P0 \"merged\" waits for landed (no report yet)\n",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("prime text:\n%s\nwant %q", txt, want)
		}
	}
	b, _ := json.Marshal(p)
	if !strings.Contains(string(b), `"handed_off":"2026-12-01T09:00:00Z"`) {
		t.Errorf("prime JSON = %s; want ready's handed_off", b)
	}
}

// The worst case of handed-off ready issues, long titles, a full landing
// list and many stale checks still fits prime's budget.
func TestPrimeHandedOffFits(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var ready []proto.Summary
	var landing []proto.DigestItem
	var stale []proto.StaleCheck
	for i := range 10 {
		id := fmt.Sprintf("ar-%08d", i)
		ready = append(ready, proto.Summary{ID: id, Title: strings.Repeat("t", 500), Status: "open", Priority: 2, HandedOff: &at})
		landing = append(landing, proto.DigestItem{ID: id, Title: strings.Repeat("t", 500), Priority: 2, At: at,
			Note: strings.Repeat("n", 500)})
		stale = append(stale, proto.StaleCheck{Check: strings.Repeat("c", 64), Last: &at, Waiting: 500})
	}
	f := &fakeConn{who: "alice", reply: func(op string, _ any) (any, error) {
		switch op {
		case proto.OpReady:
			return proto.ListResult{Issues: ready}, nil
		case proto.OpDates:
			return proto.DatesResult{Until: at, Landing: landing, Stale: stale}, nil
		}
		return proto.ListResult{Issues: summaries(5, 500), Next: "more"}, nil
	}}
	p, err := BuildPrime(t.Context(), f, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	if Tokens(b) > MaxPrimeTokens || Tokens([]byte(p.Text())) > MaxPrimeTokens {
		t.Fatalf("prime is %d tokens as JSON, %d as text; cap %d", Tokens(b), Tokens([]byte(p.Text())), MaxPrimeTokens)
	}
}

// start of an issue whose last handoff was done carries a warning; of any
// other, none.
func TestStartWarnsHandedOff(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, state := range []string{"done", "partial", ""} {
		f := &fakeConn{reply: func(string, any) (any, error) {
			return proto.StartResult{Issue: proto.Issue{ID: "ar-a1", Rev: 4, Title: "Merged", Type: "task", Status: "in_progress"},
				Handoff: &proto.Handoff{Comment: proto.Comment{Author: "bob", Kind: "handoff", Body: "PR 7", CreatedAt: at},
					HandoffFields: proto.HandoffFields{State: state}}}, nil
		}}
		cs, _ := connect(t, f)
		var got Started
		if err := json.Unmarshal([]byte(text(t, callTool(t, cs, "start", map[string]any{"id": "ar-a1"}))), &got); err != nil {
			t.Fatal(err)
		}
		want := ""
		if state == "done" {
			want = "its last handoff, 2026-12-01T09:00Z, was done: its work may be finished and only waiting to land; check its pull request before redoing it"
		}
		if got.Warning != want {
			t.Errorf("start after a handoff of state %q: warning %q; want %q", state, got.Warning, want)
		}
	}
}
