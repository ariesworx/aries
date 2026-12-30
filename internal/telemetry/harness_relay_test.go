package telemetry

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// The relay's half of deploy/observability: alerts-relay.yaml, held to
// what a real Relay exports.

const alertsRelayFile = "../../deploy/observability/alerts-relay.yaml"

// relaySeries are the series a Relay exports, with their labels and the
// values a fixed label takes (nil: any).
func relaySeries() map[string]series {
	return map[string]series{
		"relay_events_read_total":      {KeyProject: nil},
		"relay_events_published_total": {KeyRoute: relayRoutes},
		"relay_events_dropped_total":   {KeyReason: relayReasons},
		"relay_log_lag":                {KeyProject: nil},
		"relay_cursor_ahead":           {KeyProject: nil},
		"relay_epoch_changes_total":    {KeyProject: nil},
		"relay_read_errors_total":      {KeyProject: nil, KeyOp: relayOps, "code": nil},
		"relay_publish_errors_total":   {KeyRoute: relayRoutes},
	}
}

func newRelayWithFigures(t *testing.T) *Relay {
	t.Helper()
	r, err := NewRelay(t.Context(), RelayConfig{Pull: true})
	if err != nil {
		t.Fatalf("NewRelay: %v", err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	r.Read(sextantProject, 1)
	r.Published("log", 1)
	r.Dropped("full", 1)
	r.Lag(sextantProject, 1)
	r.CursorAhead(sextantProject, true)
	r.EpochChanged(sextantProject)
	r.ReadError(sextantProject, "events", "auth")
	r.PublishError("receiver")
	return r
}

// The table the harness checks expressions against is what the relay
// exports, and the relay exports no other series.
func TestRelaySeriesAreTheExporters(t *testing.T) {
	t.Parallel()
	got := map[string]bool{}
	for _, sm := range samples(t, promText(t, newRelayWithFigures(t).t)) {
		if sm.name == "target_info" {
			continue
		}
		want, ok := relaySeries()[sm.name]
		if !ok {
			t.Errorf("the relay exports %s, which the harness's table does not know", sm.name)
			continue
		}
		got[sm.name] = true
		for k, v := range sm.labels {
			values, has := want[k]
			if !has {
				t.Errorf("%s has the label %q, which the table does not list", sm.name, k)
			} else if values != nil && !slices.Contains(values, v) {
				t.Errorf("%s{%s=%q}: the table lists %v", sm.name, k, v, values)
			}
		}
	}
	for name := range relaySeries() {
		if !got[name] {
			t.Errorf("the table lists %s, which the relay does not export", name)
		}
	}
}

// Every rule of alerts-relay.yaml names series, labels and values that
// the relay exports and says what to do; and the rules cover what the
// design asks for: the head behind the cursor, a new epoch, lag, the
// receiver dropping, and the relay unable to read the log or to publish
// it.
func TestRelayAlertRules(t *testing.T) {
	t.Parallel()
	rules := readAlertsFile(t, alertsRelayFile)
	seen := map[string]bool{}
	for _, r := range rules {
		if r.Alert == "" || seen[r.Alert] {
			t.Errorf("%s: the alert name %q is empty or used twice", alertsRelayFile, r.Alert)
		}
		seen[r.Alert] = true
		for _, p := range checkExpr(r.Expr) {
			t.Errorf("%s: %s: %s", alertsRelayFile, r.Alert, p)
		}
		if sev := r.Labels["severity"]; sev != "critical" && sev != "warning" {
			t.Errorf("%s: %s: severity is %q, want critical or warning", alertsRelayFile, r.Alert, sev)
		}
		for _, key := range []string{"summary", "description"} {
			if strings.TrimSpace(r.Annotations[key]) == "" {
				t.Errorf("%s: %s has no %s", alertsRelayFile, r.Alert, key)
			}
		}
	}
	for _, s := range []string{"relay_cursor_ahead", "relay_epoch_changes_total", "relay_log_lag", "relay_events_dropped_total",
		"relay_read_errors_total", "relay_publish_errors_total"} {
		if !selects(rules, s, "", "") {
			t.Errorf("%s has no rule that selects %s", alertsRelayFile, s)
		}
	}
}
