package server

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// limitNames are the keys of limits: as v0.5.0 settled them (decision
// 88): a count is THING_per_SCOPE, a size ends in _bytes, a rate names
// its unit, and a duration says what the time is for.
var limitNames = []string{
	// store.Limits
	"labels_per_issue", "acceptance_items_per_issue", "deps_per_issue", "sessions_per_principal",
	"unread_per_principal", "acks_per_item", "notices_per_minute", "records_per_usage_call", "usage_per_day", "paths_per_issue",
	"memory_body_bytes", "tags_per_memory", "memory_tag_bytes", "memories_per_scope", "memory_key_bytes",
	"prices_per_project", "hours_per_day", "hours_note_bytes", "plans_per_project", "principals_per_plan",
	"conflicts_per_issue", "conflicts_per_principal", "approvers_per_gate", "open_gates_per_project",
	"checks_per_issue", "gate_evidence_bytes", "locks_per_project", "holders_per_lock", "waiters_per_lock",
	"lock_waits_per_principal", "workflow_bytes", "workflow_items_per_type", "workflow_checks_per_type",
	"workflow_closeout_per_type", "brief_bytes", "message_bytes", "messages_per_hour", "recipients_per_message",
	"subscriptions_per_session", "levels_per_forced_start",
	// store.ControlLimits
	"projects_per_server", "principals_per_server", "principals_per_creator", "keys_per_principal",
	"members_per_project", "identities_per_principal", "invites_per_server", "grants_per_principal",
	"trust_rules_per_server", "trust_rules_per_principal", "grants_per_trust_rule", "org_memories_per_scope",
	"org_admins_per_server", "coordinators_per_project",
	// server.Limits
	"conns_per_server", "conns_per_principal", "handshakes_per_principal", "idle_timeout",
	"db_conns_per_server", "db_conns_per_project", "writes_per_second", "write_burst",
	"refusal_logs_per_minute", "agent_keep", "inbox_keep", "idem_window", "away_max", "mcp_idle",
	"open_stores_per_server", "store_idle", "control_writes_per_second", "control_write_burst",
	// server.Limits, the HTTPS listener's
	"https_conns_per_server", "https_conns_per_addr", "https_addr_prefix_v6", "https_header_bytes", "https_header_timeout", "https_body_bytes", "https_body_timeout",
	"upgrade_timeout", "ws_message_bytes", "ws_write_timeout", "auth_failures_per_minute", "auth_failure_burst",
	"https_new_conns_per_minute", "https_new_conn_burst", "https_rate_addrs_per_server",
	// server.Limits, the sign-in's, in the daemon's memory
	"signins_pending_per_server", "signins_pending_per_addr", "dpop_proofs_per_server", "workload_tokens_per_server",
}

// yamlKeys returns the YAML keys of t's fields, inlined structs' among
// them.
func yamlKeys(t reflect.Type) []string {
	var keys []string
	for f := range t.Fields() {
		name, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		switch {
		case opts == "inline":
			keys = append(keys, yamlKeys(f.Type)...)
		case name != "" && name != "-":
			keys = append(keys, name)
		}
	}
	return keys
}

// TestLimitNames pins the keys of limits: and their rule. conflict_age
// and due_soon bound nothing and are settings of their own, and
// telemetry_requests is telemetry: max_requests, beside the listener it
// bounds.
func TestLimitNames(t *testing.T) {
	t.Parallel()
	got, want := yamlKeys(reflect.TypeFor[Limits]()), slices.Clone(limitNames)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the keys of limits: are\n%q\nwant\n%q", got, want)
	}
	durations := map[string]bool{"idle_timeout": true, "agent_keep": true, "inbox_keep": true, "idem_window": true,
		"away_max": true, "mcp_idle": true, "store_idle": true, "https_header_timeout": true, "https_body_timeout": true, "upgrade_timeout": true, "ws_write_timeout": true}
	for _, k := range got {
		switch {
		case durations[k], strings.HasSuffix(k, "_bytes"), strings.HasSuffix(k, "_burst"), strings.HasSuffix(k, "_prefix_v6"):
		case strings.Contains(k, "_per_"):
		default:
			t.Errorf("limit %s is neither THING_per_SCOPE, a size in _bytes, a burst, a prefix nor a duration", k)
		}
	}
}

// TestLimitsTable holds the Limits table of docs/server.md to the keys
// of limits: (rule 18): a row for each, and none for a key there is not.
func TestLimitsTable(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "server.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n## Limits\n")
	if !ok {
		t.Fatal("docs/server.md has no section Limits")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	var rows []string
	for line := range strings.Lines(section) {
		cell, ok := strings.CutPrefix(line, "| `")
		if !ok {
			continue
		}
		cell, _, _ = strings.Cut(cell, " |")
		for name := range strings.SplitSeq(cell, ", ") {
			rows = append(rows, strings.Trim(name, "`"))
		}
	}
	want := yamlKeys(reflect.TypeFor[Limits]())
	slices.Sort(rows)
	slices.Sort(want)
	if !slices.Equal(rows, want) {
		t.Errorf("docs/server.md's Limits table has rows for\n%q\nwant one for each key of limits:\n%q", rows, want)
	}
}

// yamlValues returns the YAML keys of v's fields, inlined structs'
// among them, with each field's value.
func yamlValues(v reflect.Value) map[string]reflect.Value {
	out := map[string]reflect.Value{}
	for i := range v.NumField() {
		f := v.Type().Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		switch {
		case opts == "inline":
			maps.Copy(out, yamlValues(v.Field(i)))
		case name != "" && name != "-":
			out[name] = v.Field(i)
		}
	}
	return out
}

// TestLimitsTableDefaults holds the Default column of docs/server.md's
// Limits table to DefaultLimits: a count as its number, a duration in
// the form a limit is written in (`7d`, `10m`, `10s`).
func TestLimitsTableDefaults(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "server.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n## Limits\n")
	if !ok {
		t.Fatal("docs/server.md has no section Limits")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	defaults := yamlValues(reflect.ValueOf(DefaultLimits))
	for line := range strings.Lines(section) {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		// A row of two keys gives their defaults in the same order.
		names := strings.Split(strings.TrimSpace(cells[1]), ", ")
		docs := strings.Split(strings.TrimSpace(cells[2]), ", ")
		if len(docs) != len(names) {
			docs = slices.Repeat([]string{strings.TrimSpace(cells[2])}, len(names))
		}
		for i, name := range names {
			name, doc := strings.Trim(name, "`"), docs[i]
			v, ok := defaults[name]
			if !ok {
				continue // TestLimitsTable reports it
			}
			var want string
			switch x := v.Interface().(type) {
			case Duration:
				if d := time.Duration(x); d < time.Minute {
					want = fmt.Sprintf("`%ds`", int(d/time.Second))
				} else {
					want = "`" + proto.Span(d) + "`"
				}
			case float64:
				want = strconv.FormatFloat(x, 'f', -1, 64)
			default:
				want = fmt.Sprint(x)
			}
			if doc != want {
				t.Errorf("docs/server.md's Limits table gives %s the default %q; DefaultLimits has %s", name, doc, want)
			}
		}
	}
}

// TestSettingsTable holds the table of docs/server.md, Settings, to
// Settings: a row for each key at the top of the config file (or rows
// for keys under it), one for each key under telemetry: and events:,
// and none for a key there is not; and the ARIESD_ variables the code
// reads, both ways.
func TestSettingsTable(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "server.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n## Settings\n")
	if !ok {
		t.Fatal("docs/server.md has no section Settings")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	rows := map[string]bool{}
	for line := range strings.Lines(section) {
		cell, ok := strings.CutPrefix(line, "| `")
		if !ok {
			continue
		}
		cell, _, _ = strings.Cut(cell, "`")
		rows[cell] = true
	}
	known := map[string]bool{}
	for _, k := range yamlKeys(reflect.TypeFor[Settings]()) {
		known[k] = true
		if rows[k] {
			continue
		}
		if !slices.ContainsFunc(slices.Collect(maps.Keys(rows)), func(r string) bool { return strings.HasPrefix(r, k+".") }) {
			t.Errorf("docs/server.md, Settings: no row for the key %s", k)
		}
	}
	for prefix, typ := range map[string]reflect.Type{"telemetry": reflect.TypeFor[TelemetrySettings](), "events": reflect.TypeFor[EventsSettings](),
		"crypto": reflect.TypeFor[CryptoSettings]()} {
		for _, k := range yamlKeys(typ) {
			known[prefix+"."+k] = true
			if !rows[prefix+"."+k] {
				t.Errorf("docs/server.md, Settings: no row for the key %s.%s", prefix, k)
			}
		}
	}
	for _, k := range yamlKeys(reflect.TypeFor[LoginSettings]()) {
		known["login."+k] = true
	}
	for _, k := range yamlKeys(reflect.TypeFor[HTTPSSettings]()) {
		known["https."+k] = true
	}
	// https: tls:'s own keys may have rows of their own, as
	// key_exchange has (docs/design/pqc.md §5.3).
	for _, k := range yamlKeys(reflect.TypeFor[TLSSettings]()) {
		known["https.tls."+k] = true
	}
	for r := range rows {
		if !known[r] {
			t.Errorf("docs/server.md, Settings has a row for %s, which is not a key of the config file", r)
		}
	}

	// The variables, from the package's source: Settings reads every
	// ARIESD_ variable (Resolve); cmd/ariesd names only ARIESD_DSN, which
	// is one of them.
	ariesdVar := regexp.MustCompile(`"ARIESD_[A-Z_]+"`)
	vars := map[string]bool{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f) //nolint:gosec // a source file of this package, from Glob
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ariesdVar.FindAllString(string(src), -1) {
			vars[strings.Trim(m, `"`)] = true
		}
	}
	if len(vars) == 0 {
		t.Fatal("found no ARIESD_ variable in the package's source")
	}
	for v := range vars {
		if !strings.Contains(section, "`"+v+"`") {
			t.Errorf("docs/server.md, Settings does not name the variable %s, which ariesd reads", v)
		}
	}
	for _, m := range ariesdVar.FindAllString(strings.ReplaceAll(section, "`", `"`), -1) {
		if v := strings.Trim(m, `"`); !vars[v] {
			t.Errorf("docs/server.md, Settings names the variable %s, which ariesd does not read", v)
		}
	}
}

// TestResolveSettingsThresholds: conflict_age and due_soon are read at
// the top of the config file, and telemetry: max_requests under
// telemetry:, each with its default; under limits: each is an unknown
// key.
func TestResolveSettingsThresholds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	resolve := func(name, body string) (Settings, error) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return ResolveSettings(Settings{}, p, func(string) string { return "" })
	}
	s, err := resolve("set.yaml", "conflict_age: 3d\ndue_soon: 2d\ntelemetry:\n  max_requests: 3\n")
	if err != nil || s.ConflictAge != Duration(3*24*time.Hour) || s.DueSoon != Duration(2*24*time.Hour) || s.Telemetry.MaxRequests != 3 {
		t.Errorf("ResolveSettings(set) = conflict_age %v, due_soon %v, max_requests %d, %v; want 3d, 2d, 3",
			time.Duration(s.ConflictAge), time.Duration(s.DueSoon), s.Telemetry.MaxRequests, err)
	}
	s, err = resolve("defaults.yaml", "")
	if err != nil || s.ConflictAge != Duration(24*time.Hour) || s.DueSoon != Duration(24*time.Hour) || s.Telemetry.MaxRequests != 8 {
		t.Errorf("ResolveSettings(defaults) = conflict_age %v, due_soon %v, max_requests %d, %v; want 1d, 1d, 8",
			time.Duration(s.ConflictAge), time.Duration(s.DueSoon), s.Telemetry.MaxRequests, err)
	}
	for _, tc := range []struct{ name, body, err string }{
		{"conflict_age under limits:", "limits:\n  conflict_age: 3d\n", "conflict_age"},
		{"due_soon under limits:", "limits:\n  due_soon: 3d\n", "due_soon"},
		{"telemetry_requests under limits:", "limits:\n  telemetry_requests: 3\n", "telemetry_requests"},
		{"due_soon past a year", "due_soon: 367d\n", "due_soon"},
		{"negative max_requests", "telemetry:\n  max_requests: -1\n", "max_requests"},
		{"a former name", "limits:\n  memory_body: 2048\n", "memory_body"},
	} {
		if _, err := resolve(strings.ReplaceAll(tc.name, " ", "-")+".yaml", tc.body); err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("ResolveSettings(%q) = %v, want an error naming %s", tc.body, err, tc.err)
		}
	}
}
