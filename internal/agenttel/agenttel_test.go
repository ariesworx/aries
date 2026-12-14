package agenttel

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func envMap(t *testing.T, env []string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("%q is not NAME=value", kv)
		}
		if _, dup := m[k]; dup {
			t.Fatalf("%s set twice", k)
		}
		m[k] = v
	}
	return m
}

func TestEnvExportsWithoutContent(t *testing.T) {
	t.Parallel()
	for _, path := range []string{PathDesktop, PathHeadless} {
		m := envMap(t, Env("http://127.0.0.1:4318", path, "aries-abc"))
		if m["CLAUDE_CODE_ENABLE_TELEMETRY"] != "1" || m["OTEL_EXPORTER_OTLP_ENDPOINT"] != "http://127.0.0.1:4318" ||
			m["OTEL_EXPORTER_OTLP_PROTOCOL"] != "http/protobuf" || m["OTEL_METRICS_EXPORTER"] != "otlp" || m["OTEL_LOGS_EXPORTER"] != "otlp" {
			t.Errorf("%s: export not on: %v", path, m)
		}
		for _, k := range ContentVars {
			if v, ok := m[k]; ok {
				t.Errorf("%s: %s=%q is set; it adds content", path, k, v)
			}
		}
		for k := range m {
			if strings.HasPrefix(k, "OTEL_LOG_") {
				t.Errorf("%s: %s is set: every OTEL_LOG_ variable adds content", path, k)
			}
		}
		attrs := m["OTEL_RESOURCE_ATTRIBUTES"]
		if !strings.Contains(attrs, "service.name="+ServiceName) || !strings.Contains(attrs, "aries.path="+path) {
			t.Errorf("%s: resource attributes %q", path, attrs)
		}
		if m["OTEL_SERVICE_NAME"] != ServiceName {
			t.Errorf("%s: service name %q", path, m["OTEL_SERVICE_NAME"])
		}
		if m["OTEL_METRICS_INCLUDE_SESSION_ID"] != "true" || m["OTEL_METRICS_INCLUDE_RESOURCE_ATTRIBUTES"] != "true" {
			t.Errorf("%s: the session id and resource attributes must reach metrics: %v", path, m)
		}
	}
}

// claudeReads is the telemetry variables of Claude Code 2.1.346 that Vars
// must pin, from the names in its binary (ar-i2fxody6). Kept by hand; do
// not derive it from Vars, or the test checks nothing. It catches a name
// dropped from Vars, never one missing from both: a later Claude Code's
// new variable is found only by reading its binary again.
var claudeReads = []string{
	// The switches, and the beta traces.
	"CLAUDE_CODE_ENABLE_TELEMETRY", "CLAUDE_CODE_ENHANCED_TELEMETRY_BETA", "ENABLE_ENHANCED_TELEMETRY_BETA",
	"ENABLE_BETA_TRACING_DETAILED", "BETA_TRACING_ENDPOINT",
	// Claude Code's own export settings, and the variants it reads under
	// other names: endpoints, headers, diagnostics.
	"CLAUDE_CODE_OTEL_CONTENT_MAX_LENGTH", "CLAUDE_CODE_OTEL_DIAG_STDERR", "CLAUDE_CODE_OTEL_FLUSH_TIMEOUT_MS",
	"CLAUDE_CODE_OTEL_SHUTDOWN_TIMEOUT_MS", "CLAUDE_CODE_OTEL_HEADERS_HELPER_DEBOUNCE_MS",
	"OTEL_DIAG_STDERR", "OTEL_SHUTDOWN_TIMEOUT_MS", "CCR_MANAGED_OTLP_HEADERS",
	"ANT_OTEL_EXPORTER_OTLP_ENDPOINT", "ANT_OTEL_EXPORTER_OTLP_HEADERS", "ANT_OTEL_EXPORTER_OTLP_PROTOCOL",
	"ANT_OTEL_LOGS_EXPORTER", "ANT_OTEL_METRICS_EXPORTER", "ANT_OTEL_TRACES_EXPORTER",
	"ANT_OTEL_RESOURCE_ATTRIBUTES", "ANT_CLAUDE_CODE_METRICS_ENDPOINT",
	// The exporters.
	"OTEL_METRICS_EXPORTER", "OTEL_LOGS_EXPORTER", "OTEL_TRACES_EXPORTER",
	"OTEL_EXPORTER_PROMETHEUS_HOST", "OTEL_EXPORTER_PROMETHEUS_PORT",
	// Where they send, and how.
	"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_PROTOCOL",
	"OTEL_EXPORTER_OTLP_TIMEOUT", "OTEL_EXPORTER_OTLP_COMPRESSION", "OTEL_EXPORTER_OTLP_INSECURE",
	"OTEL_EXPORTER_OTLP_CERTIFICATE", "OTEL_EXPORTER_OTLP_CLIENT_KEY", "OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE",
	"OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE",
	"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_HEADERS", "OTEL_EXPORTER_OTLP_METRICS_PROTOCOL",
	"OTEL_EXPORTER_OTLP_METRICS_TIMEOUT", "OTEL_EXPORTER_OTLP_METRICS_COMPRESSION", "OTEL_EXPORTER_OTLP_METRICS_INSECURE",
	"OTEL_EXPORTER_OTLP_METRICS_CERTIFICATE", "OTEL_EXPORTER_OTLP_METRICS_CLIENT_KEY", "OTEL_EXPORTER_OTLP_METRICS_CLIENT_CERTIFICATE",
	"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_HEADERS", "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL",
	"OTEL_EXPORTER_OTLP_LOGS_TIMEOUT", "OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "OTEL_EXPORTER_OTLP_LOGS_INSECURE",
	"OTEL_EXPORTER_OTLP_LOGS_CERTIFICATE", "OTEL_EXPORTER_OTLP_LOGS_CLIENT_KEY", "OTEL_EXPORTER_OTLP_LOGS_CLIENT_CERTIFICATE",
	"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_HEADERS", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
	"OTEL_EXPORTER_OTLP_TRACES_TIMEOUT", "OTEL_EXPORTER_OTLP_TRACES_COMPRESSION", "OTEL_EXPORTER_OTLP_TRACES_INSECURE",
	"OTEL_EXPORTER_OTLP_TRACES_CERTIFICATE", "OTEL_EXPORTER_OTLP_TRACES_CLIENT_KEY", "OTEL_EXPORTER_OTLP_TRACES_CLIENT_CERTIFICATE",
	"OTEL_EXPORTER_OTLP_PROFILES_ENDPOINT", "OTEL_EXPORTER_OTLP_PROFILES_HEADERS", "OTEL_EXPORTER_OTLP_PROFILES_PROTOCOL",
	"OTEL_EXPORTER_OTLP_PROFILES_INSECURE", "OTEL_EXPORTER_OTLP_PROFILES_CERTIFICATE",
	"OTEL_EXPORTER_OTLP_PROFILES_CLIENT_KEY", "OTEL_EXPORTER_OTLP_PROFILES_CLIENT_CERTIFICATE",
	// What is exported, and how often.
	"OTEL_SERVICE_NAME", "OTEL_RESOURCE_ATTRIBUTES", "OTEL_RESOURCE_INCLUDE_HOST",
	"OTEL_METRICS_INCLUDE_SESSION_ID", "OTEL_METRICS_INCLUDE_ACCOUNT_UUID", "OTEL_METRICS_INCLUDE_VERSION",
	"OTEL_METRICS_INCLUDE_RESOURCE_ATTRIBUTES", "OTEL_METRICS_INCLUDE_REPOSITORY", "OTEL_METRICS_INCLUDE_ENTRYPOINT",
	"OTEL_METRIC_EXPORT_INTERVAL", "OTEL_LOGS_EXPORT_INTERVAL", "OTEL_TRACES_EXPORT_INTERVAL",
	"OTEL_TRACES_SAMPLER", "OTEL_TRACES_SAMPLER_ARG",
	"OTEL_ATTRIBUTE_VALUE_LENGTH_LIMIT", "OTEL_ATTRIBUTE_COUNT_LIMIT",
	"OTEL_SPAN_ATTRIBUTE_VALUE_LENGTH_LIMIT", "OTEL_SPAN_ATTRIBUTE_COUNT_LIMIT", "OTEL_SPAN_EVENT_COUNT_LIMIT",
	"OTEL_LOGRECORD_ATTRIBUTE_VALUE_LENGTH_LIMIT", "OTEL_LOGRECORD_ATTRIBUTE_COUNT_LIMIT",
	// Content.
	"OTEL_LOG_USER_PROMPTS", "OTEL_LOG_ASSISTANT_RESPONSES", "OTEL_LOG_SYSTEM_PROMPTS", "OTEL_LOG_TOOL_DETAILS",
	"OTEL_LOG_TOOL_CONTENT", "OTEL_LOG_RAW_API_BODIES", "OTEL_LOG_MANAGED_SETTINGS",
}

// Vars names the telemetry variables read from Claude Code, so that a run's
// --settings can pin each (ar-i2fxody6): every name Env sets, every one
// of ContentVars, and every one of claudeReads.
func TestVarsCoverWhatClaudeCodeReads(t *testing.T) {
	t.Parallel()
	want := append(slices.Clone(claudeReads), ContentVars...)
	for k := range envMap(t, Env("http://127.0.0.1:4318", PathHeadless, "aries-abc")) {
		want = append(want, k)
	}
	for _, k := range want {
		if !slices.Contains(Vars, k) {
			t.Errorf("Vars lacks %s", k)
		}
	}
	for _, k := range claudeReads {
		if (strings.HasPrefix(k, "OTEL_LOG_") || strings.Contains(k, "BETA")) && !slices.Contains(ContentVars, k) {
			t.Errorf("ContentVars lacks %s, which adds content", k)
		}
	}
}

// An endpoint with a user name or password is refused: the endpoint goes
// into a run's argv, which other users of the machine can read (rule 2).
func TestCheckEndpoint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		endpoint string
		ok       bool
	}{
		{"", true},
		{"http://127.0.0.1:4318", true},
		{"https://collector.example.com/otlp", true},
		{"https://alice:s3cret@collector.example.com", false},
		{"https://token@collector.example.com", false},
		{"https://alice:@collector.example.com", false},
		{"http://[::1", false},
	} {
		err := CheckEndpoint(tc.endpoint)
		if (err == nil) != tc.ok {
			t.Errorf("CheckEndpoint(%q) = %v; want ok %v", tc.endpoint, err, tc.ok)
		}
		if err != nil && (strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "token")) {
			t.Errorf("CheckEndpoint(%q) quotes the credential: %v", tc.endpoint, err)
		}
	}
}

// Pins is every one of Vars, at Env's value where Env sets it and empty
// otherwise, so that a settings file can set none of them; without an
// endpoint, every one is empty.
func TestPins(t *testing.T) {
	t.Parallel()
	for _, endpoint := range []string{"", "http://127.0.0.1:4318"} {
		env := Env(endpoint, PathHeadless, "aries-abc")
		set := envMap(t, env)
		pins := Pins(env)
		if len(pins) != len(Vars) {
			t.Errorf("%q: %d pins for %d variables", endpoint, len(pins), len(Vars))
		}
		for _, k := range Vars {
			if v, ok := pins[k]; !ok || v != set[k] {
				t.Errorf("%q: %s pinned to %q (%v); want %q", endpoint, k, v, ok, set[k])
			}
		}
		for _, k := range ContentVars {
			if pins[k] != "" {
				t.Errorf("%q: %s pinned to %q; it adds content", endpoint, k, pins[k])
			}
		}
	}
}

func TestEnvIssueAttribute(t *testing.T) {
	t.Parallel()
	attrs := func(issue string) string {
		return envMap(t, Env("http://127.0.0.1:4318", PathHeadless, issue))["OTEL_RESOURCE_ATTRIBUTES"]
	}
	if a := attrs("aries-abc"); !strings.Contains(a, "aries.issue=aries-abc") {
		t.Errorf("attributes %q lack the issue", a)
	}
	if a := attrs(""); strings.Contains(a, "aries.issue") {
		t.Errorf("attributes %q name an issue none was given", a)
	}
	// Nothing that would break the list of attributes goes into it.
	if a := attrs("a,b=c d"); strings.Count(a, ",") != 2 || strings.Contains(a, " ") {
		t.Errorf("attributes %q: an issue id broke the list", a)
	}
}

func TestEnvOffWithoutEndpoint(t *testing.T) {
	t.Parallel()
	if env := Env("", PathHeadless, "aries-abc"); len(env) != 0 {
		t.Errorf("no endpoint, but %v", env)
	}
}

// What the docs tell a person to put in settings.json is what a
// dispatched run gets, less the issue.
func TestSettingsJSONIsEnv(t *testing.T) {
	t.Parallel()
	var got struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(SettingsJSON("http://127.0.0.1:4318")), &got); err != nil {
		t.Fatal(err)
	}
	want := envMap(t, Env("http://127.0.0.1:4318", PathDesktop, ""))
	if len(got.Env) != len(want) {
		t.Errorf("settings env %v, want %v", got.Env, want)
	}
	for k, v := range want {
		if got.Env[k] != v {
			t.Errorf("%s: %q, want %q", k, got.Env[k], v)
		}
	}
}

// The block docs/agents.md gives a person is what SettingsJSON writes.
func TestDocsHoldSettingsJSON(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../docs/agents.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "```json\n"+SettingsJSON("http://127.0.0.1:4318")+"\n```") {
		t.Errorf("docs/agents.md, Agent metrics, lacks the block SettingsJSON writes:\n%s", SettingsJSON("http://127.0.0.1:4318"))
	}
}

// The agents dashboard reads only series Claude Code exports, only
// labels that exist, and nothing of content.
func TestDashboardNamesWhatExists(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../deploy/observability/agents-dashboard.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Panels []struct {
			Title      string `json:"title"`
			Datasource struct {
				Type string `json:"type"`
				UID  string `json:"uid"`
			} `json:"datasource"`
			Targets []struct {
				Expr  string `json:"expr"`
				Query string `json:"query"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(b, &d); err != nil || len(d.Panels) == 0 {
		t.Fatalf("dashboard: %v", err)
	}
	ident := regexp.MustCompile(`claude_code_[a-zA-Z_]+`)
	group := regexp.MustCompile(`by \(([^)]*)\)`)
	matcher := regexp.MustCompile(`([a-z_]+)\s*(?:=~|!=|=)\s*"`)
	for _, p := range d.Panels {
		if len(p.Targets) == 0 {
			t.Errorf("%q has no query", p.Title)
		}
		want := map[string]string{"prometheus": "${datasource}", "loki": "${logs}"}[p.Datasource.Type]
		if want == "" || p.Datasource.UID != want {
			t.Errorf("%q reads data source %q of type %q", p.Title, p.Datasource.UID, p.Datasource.Type)
		}
		for _, q := range p.Targets {
			text := q.Expr + q.Query
			if text == "" {
				t.Errorf("%q has an empty query", p.Title)
			}
			for _, name := range ident.FindAllString(text, -1) {
				if !Series[name] {
					t.Errorf("%q reads %s, which is not in Series", p.Title, name)
				}
			}
			for _, bad := range []string{"prompt", "tool_input", "tool_parameters", "body", "tool_output", "response"} {
				if strings.Contains(text, bad) {
					t.Errorf("%q names %q, which is content", p.Title, bad)
				}
			}
			var labels []string
			for _, m := range group.FindAllStringSubmatch(text, -1) {
				labels = append(labels, strings.FieldsFunc(m[1], func(r rune) bool { return r == ',' || r == ' ' })...)
			}
			for _, m := range matcher.FindAllStringSubmatch(text, -1) {
				labels = append(labels, m[1])
			}
			for _, l := range labels {
				if !Labels[l] {
					t.Errorf("%q uses label %q, which is not in Labels", p.Title, l)
				}
			}
		}
	}
}
