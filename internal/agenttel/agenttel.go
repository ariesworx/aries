// Package agenttel is the environment that makes Claude Code export its
// own metrics and events over OpenTelemetry, without content, to the
// Collector of the server's observability profiles, under a service name
// of its own, apart from ariesd's (docs/agents.md, Agent metrics).
//
// The variable names are those of Claude Code's monitoring guide,
// https://code.claude.com/docs/en/monitoring-usage, as read on 21 Oct
// 2026. The guide lists what adds content: OTEL_LOG_USER_PROMPTS,
// OTEL_LOG_ASSISTANT_RESPONSES, OTEL_LOG_TOOL_DETAILS,
// OTEL_LOG_TOOL_CONTENT, OTEL_LOG_RAW_API_BODIES, the beta traces and
// detailed tracing; the 2.1.346 binary also reads OTEL_LOG_SYSTEM_PROMPTS
// (ContentVars). None is ever set here, and a test fails if one is.
//
// Vars is the telemetry variables read from that binary, and Pins the
// settings block that holds each to Env's value or empty, which a
// dispatched run's --settings carries over any settings file's; and
// CheckEndpoint refuses an endpoint with credentials, since a run's argv
// carries it (ar-i2fxody6).
package agenttel

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

const (
	// ServiceName is the service name of what Claude Code exports.
	ServiceName = "aries-agents"
	// PathDesktop is the value of the resource attribute aries.path for a
	// person's session.
	PathDesktop = "desktop"
	// PathHeadless is its value for an `aries dispatch` run.
	PathHeadless = "headless"
)

// ContentVars are the variables that add content to what Claude Code
// exports, or turn on traces, which carry more. Env never sets one.
var ContentVars = []string{
	"OTEL_LOG_USER_PROMPTS", "OTEL_LOG_ASSISTANT_RESPONSES", "OTEL_LOG_SYSTEM_PROMPTS", "OTEL_LOG_TOOL_DETAILS",
	"OTEL_LOG_TOOL_CONTENT", "OTEL_LOG_RAW_API_BODIES", "OTEL_LOG_MANAGED_SETTINGS",
	"ENABLE_BETA_TRACING_DETAILED", "BETA_TRACING_ENDPOINT",
	"CLAUDE_CODE_ENHANCED_TELEMETRY_BETA", "ENABLE_ENHANCED_TELEMETRY_BETA", "OTEL_TRACES_EXPORTER",
}

// Vars is the variables that turn on, route or shape what Claude Code
// exports, ContentVars among them, as they were read from the names in
// its 2.1.346 binary; a variable a later Claude Code adds is not here
// until someone reads that binary. Pins sets each, so that a dispatched
// run's --settings leaves a settings file none of them to set, and the
// dispatcher drops each from a run's environment (ar-i2fxody6).
var Vars = append([]string{
	// The switch.
	"CLAUDE_CODE_ENABLE_TELEMETRY",
	// Claude Code's own export settings, and the variants it reads under
	// other names: endpoints, headers, diagnostics.
	"CLAUDE_CODE_OTEL_CONTENT_MAX_LENGTH", "CLAUDE_CODE_OTEL_DIAG_STDERR", "CLAUDE_CODE_OTEL_FLUSH_TIMEOUT_MS",
	"CLAUDE_CODE_OTEL_SHUTDOWN_TIMEOUT_MS", "CLAUDE_CODE_OTEL_HEADERS_HELPER_DEBOUNCE_MS",
	"OTEL_DIAG_STDERR", "OTEL_SHUTDOWN_TIMEOUT_MS", "CCR_MANAGED_OTLP_HEADERS",
	"ANT_OTEL_EXPORTER_OTLP_ENDPOINT", "ANT_OTEL_EXPORTER_OTLP_HEADERS", "ANT_OTEL_EXPORTER_OTLP_PROTOCOL",
	"ANT_OTEL_LOGS_EXPORTER", "ANT_OTEL_METRICS_EXPORTER", "ANT_OTEL_TRACES_EXPORTER",
	"ANT_OTEL_RESOURCE_ATTRIBUTES", "ANT_CLAUDE_CODE_METRICS_ENDPOINT",
	// The exporters.
	"OTEL_METRICS_EXPORTER", "OTEL_LOGS_EXPORTER",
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
}, ContentVars...)

// Pins is the env block that holds Claude Code's telemetry to env, which
// is Env's or empty: each of Vars at its value in env, or empty, under
// which Claude Code takes its default (off, for a switch). A run's
// --settings carries it, and outranks every settings file.
func Pins(env []string) map[string]string {
	set := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		set[k] = v
	}
	pins := make(map[string]string, len(Vars))
	for _, k := range Vars {
		pins[k] = set[k]
	}
	return pins
}

// Series are the Prometheus names of the metrics the agents dashboard
// reads: Claude Code's claude_code.token.usage, cost.usage and the like,
// as the Collector writes them (dots to underscores, the unit, and
// _total for a counter).
var Series = map[string]bool{
	"claude_code_token_usage_tokens_total":        true,
	"claude_code_cost_usage_USD_total":            true,
	"claude_code_session_count_total":             true,
	"claude_code_active_time_total_seconds_total": true,
	"claude_code_lines_of_code_count_total":       true,
	"claude_code_commit_count_total":              true,
	"claude_code_pull_request_count_total":        true,
}

// Labels are the labels the dashboard may use: Claude Code's attributes,
// the resource attributes Env sets, and the labels a backend gives an
// event's log stream.
var Labels = map[string]bool{
	"model": true, "type": true, "session_id": true, "aries_path": true, "aries_issue": true,
	"service_name": true, "query_source": true, "start_type": true,
	"event_name": true, "tool_name": true, "success": true, "error_type": true,
	"status_code": true, "job": true,
}

// Env is the environment that turns the export on at endpoint (OTLP over
// HTTP, e.g. http://127.0.0.1:4318), for a session on path, and for the
// issue it works on when issue is not empty. Without an endpoint it is
// empty. The session id is on every metric and event already
// (session.id), which is how a run is joined to Aries.
func Env(endpoint, path, issue string) []string {
	if endpoint == "" {
		return nil
	}
	attrs := []string{"service.name=" + ServiceName, "aries.path=" + path}
	if v := attrValue(issue); v != "" {
		attrs = append(attrs, "aries.issue="+v)
	}
	return []string{
		"CLAUDE_CODE_ENABLE_TELEMETRY=1",
		"OTEL_METRICS_EXPORTER=otlp",
		"OTEL_LOGS_EXPORTER=otlp",
		"OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf",
		"OTEL_EXPORTER_OTLP_ENDPOINT=" + endpoint,
		"OTEL_SERVICE_NAME=" + ServiceName,
		"OTEL_RESOURCE_ATTRIBUTES=" + strings.Join(attrs, ","),
		"OTEL_METRICS_INCLUDE_SESSION_ID=true",
		"OTEL_METRICS_INCLUDE_RESOURCE_ATTRIBUTES=true",
		"OTEL_METRICS_INCLUDE_ACCOUNT_UUID=false",
	}
}

// CheckEndpoint refuses an endpoint with a user name or password, which a
// dispatched run would carry in its argv (rule 2), or one that is not a
// URL. Its error never quotes the endpoint. The empty endpoint is off,
// and passes.
func CheckEndpoint(endpoint string) error {
	if endpoint == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return errors.New("it is not a URL")
	}
	if u.User != nil {
		return errors.New("it holds a user name or password, which would reach each run's command line")
	}
	return nil
}

// attrValue keeps a value from breaking the list of attributes: only
// letters, digits, '-', '_' and '.' stay.
func attrValue(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return -1
	}, s)
}

// SettingsJSON is the `env` block to merge into the user's
// ~/.claude/settings.json, so that Desktop sessions export.
func SettingsJSON(endpoint string) string {
	m := map[string]string{}
	for _, kv := range Env(endpoint, PathDesktop, "") {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	b, _ := json.MarshalIndent(map[string]any{"env": m}, "", "  ")
	return string(b)
}
