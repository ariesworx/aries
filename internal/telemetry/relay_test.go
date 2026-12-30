package telemetry

import (
	"context"
	"strings"
	"testing"
)

// The relay's exporter offers what it read and delivered, its lag and
// its refusals, by fixed values and capped projects, and none of
// ariesd's instruments.
func TestRelayPull(t *testing.T) {
	t.Parallel()
	r, err := NewRelay(t.Context(), RelayConfig{Version: "v1", Pull: true, Projects: 1})
	if err != nil {
		t.Fatalf("NewRelay: %v", err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	r.Read(sextantProject, 5)
	r.Read(sextantOther, 2) // past the cap: other
	r.Published("log", 5)
	r.Published("drop table", 1)
	r.Dropped("rate", 3)
	r.Dropped("a reason", 1)
	r.Lag(sextantProject, 12)
	r.CursorAhead(sextantProject, true)
	r.EpochChanged(sextantProject)
	r.ReadError(sextantProject, "events", "forbidden")
	r.ReadError(sextantProject, "select 1", "no such code")
	r.PublishError("receiver")
	text := promText(t, r.t)
	for _, want := range []string{
		`relay_events_read_total{project="` + sextantProject + `"} 5`,
		`relay_events_read_total{project="other"} 2`,
		`relay_events_published_total{route="log"} 5`,
		`relay_events_published_total{route="unknown"} 1`,
		`relay_events_dropped_total{reason="rate"} 3`,
		`relay_events_dropped_total{reason="unknown"} 1`,
		`relay_log_lag{project="` + sextantProject + `"} 12`,
		`relay_cursor_ahead{project="` + sextantProject + `"} 1`,
		`relay_epoch_changes_total{project="` + sextantProject + `"} 1`,
		`relay_read_errors_total{code="forbidden",op="events",project="` + sextantProject + `"} 1`,
		`relay_read_errors_total{code="other",op="unknown",project="` + sextantProject + `"} 1`,
		`relay_publish_errors_total{route="receiver"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("/metrics lacks %s:\n%s", want, text)
		}
	}
	if strings.Contains(text, "aries_") || strings.Contains(text, "sextant_") || strings.Contains(text, "go_goroutine") {
		t.Errorf("/metrics holds another's instruments:\n%s", text)
	}
	r.CursorAhead(sextantProject, false)
	if text = promText(t, r.t); !strings.Contains(text, `relay_cursor_ahead{project="`+sextantProject+`"} 0`) {
		t.Errorf("after the reader moves again, /metrics =\n%s", text)
	}
}

// A Relay with nothing to export, or nil, does nothing.
func TestRelayOff(t *testing.T) {
	t.Parallel()
	r, err := NewRelay(t.Context(), RelayConfig{})
	if err != nil {
		t.Fatal(err)
	}
	var none *Relay
	for _, x := range []*Relay{r, none} {
		if x.Enabled() {
			t.Errorf("Enabled() with nothing to export")
		}
		x.Read(sextantProject, 1)
		x.Lag(sextantProject, 1)
		x.CursorAhead(sextantProject, true)
		if err := x.Shutdown(t.Context()); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	}
}
