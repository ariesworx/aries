package proto

import (
	"testing"
	"time"
)

// Landed is the one definition both aries cost and aries outcome use.
func TestLanded(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	before, after := t0.Add(-time.Minute), t0.Add(time.Minute)
	for _, tc := range []struct {
		name   string
		reason string
		passed time.Time
		want   bool
	}{
		{"the closing pass", ReasonLanded, time.Time{}, true},
		{"closed by hand after the check passed", "merged", before, true},
		{"closed as the check passed", "merged", t0, true},
		{"closed by hand, no check", "done", time.Time{}, false},
		{"the check passed after the close", "done", after, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Landed(tc.reason, tc.passed, t0); got != tc.want {
				t.Errorf("Landed(%q, %v) = %v, want %v", tc.reason, tc.passed, got, tc.want)
			}
		})
	}
}

// LandedAt reads a passed landed check alone: not another check, not a
// failed or open one.
func TestLandedAt(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	checks := []Gate{
		{Kind: GateCI, Check: "build", Outcome: "passed", At: &t0},
		{Kind: GateCI, Check: CheckLanded},
		{Kind: GateCI, Check: CheckLanded, Outcome: "waived", At: &t0},
	}
	if got := LandedAt(checks); !got.IsZero() {
		t.Errorf("LandedAt with no passed landed check = %v, want zero", got)
	}
	checks = append(checks, Gate{Kind: GateCI, Check: CheckLanded, Outcome: "passed", At: &t1})
	if got := LandedAt(checks); !got.Equal(t1) {
		t.Errorf("LandedAt = %v, want %v", got, t1)
	}
}
