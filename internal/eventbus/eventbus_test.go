package eventbus

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
	"time"
)

func TestStdlibOnly(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "github.com/nats-io/nats.go" || strings.HasPrefix(path, "github.com/nats-io/") {
				t.Errorf("%s imports %s, want stdlib only", name, path)
			}
			if strings.Contains(path, ".") {
				t.Errorf("%s imports %s, want stdlib only", name, path)
			}
		}
	}
}

func TestNopPublisherSafe(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	evt := sampleEvent(t)

	var pubs []Publisher
	pubs = append(pubs, NopPublisher{})
	pubs = append(pubs, Of(nil))
	var nilNop *NopPublisher
	pubs = append(pubs, Of(nilNop))
	pubs = append(pubs, Of(NopPublisher{}))

	for i, p := range pubs {
		p.Publish(ctx, evt)
		if err := p.Close(ctx); err != nil {
			t.Errorf("publisher %d Close = %v, want nil", i, err)
		}
	}
}

func TestNopPublisherNoAllocs(t *testing.T) {
	// Serial: testing.AllocsPerRun panics if the test is parallel.
	ctx := context.Background()
	evt := sampleEvent(t)
	p := Publisher(NopPublisher{})
	allocs := testing.AllocsPerRun(1000, func() {
		p.Publish(ctx, evt)
	})
	if allocs != 0 {
		t.Errorf("NopPublisher.Publish allocs = %v, want 0", allocs)
	}
}

func TestOfNilIsNop(t *testing.T) {
	t.Parallel()
	p := Of(nil)
	if _, ok := p.(NopPublisher); !ok {
		t.Errorf("Of(nil) = %T, want NopPublisher", p)
	}
}

func TestEventJSONSchemaVersion(t *testing.T) {
	t.Parallel()
	evt := sampleEvent(t)
	b, err := json.Marshal(evt)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("Unmarshal map: %v", err)
	}
	if got, ok := raw["schema_version"].(float64); !ok || got != 1 {
		t.Errorf("schema_version = %v, want 1", raw["schema_version"])
	}
	if SchemaVersion != 1 {
		t.Errorf("SchemaVersion = %d, want 1", SchemaVersion)
	}
	if evt.SchemaVersion != 1 {
		t.Errorf("Event.SchemaVersion = %d, want 1", evt.SchemaVersion)
	}

	var back Event
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("Unmarshal Event: %v", err)
	}
	if back.SchemaVersion != 1 {
		t.Errorf("unmarshaled schema_version = %d, want 1", back.SchemaVersion)
	}
	if back.EventID != evt.EventID || back.EventType != evt.EventType {
		t.Errorf("round trip id/type = %q/%q, want %q/%q", back.EventID, back.EventType, evt.EventID, evt.EventType)
	}
	if back.Source != SourceAriesd {
		t.Errorf("source = %q, want %q", back.Source, SourceAriesd)
	}
	if back.OccurredAt.Location() != time.UTC {
		t.Errorf("occurred_at location = %v, want UTC", back.OccurredAt.Location())
	}
	wantAt := evt.OccurredAt.UTC().Format(time.RFC3339Nano)
	if got := back.OccurredAt.UTC().Format(time.RFC3339Nano); got != wantAt {
		t.Errorf("occurred_at = %q, want %q", got, wantAt)
	}
	if !strings.Contains(string(b), `"occurred_at":"`+wantAt+`"`) {
		t.Errorf("JSON %s missing occurred_at %s", b, wantAt)
	}
}

func TestTypedPayloadsJSON(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 19, 17, 0, 0, 123456789, time.UTC)
	env := Envelope{
		EventID:    "evt-1",
		OccurredAt: at,
		Source:     SourceAriesMCP,
		ProjectID:  "aries",
		Principal:  "alice",
		SessionID:  "sess-1",
		Harness:    "cursor",
		TraceID:    "trace-1",
		SpanID:     "span-1",
	}

	started := NewToolStarted(env, ToolCallStarted{CallID: "c1", ToolOrOp: "start", Kind: "mcp"})
	completed := NewToolCompleted(env, ToolCallCompleted{
		CallID: "c1", ToolOrOp: "start", Kind: "mcp", ResultCode: "ok", DurationMS: 12, Cached: true, Queued: false,
	})
	usage := NewUsageRecorded(env, UsageRecorded{
		Harness: "cursor", Model: "example-model", InputTokens: 10, OutputTokens: 4, CacheReadTokens: 2, CacheWriteTokens: 1, Count: 1,
	})
	guard := NewGuardDecided(env, GuardDecided{Harness: "cursor", Tool: "Bash", Decision: "deny", Rule: "deny-rm"})

	cases := []struct {
		name string
		evt  Event
		typ  string
		want map[string]any
	}{
		{"started", started, KindToolStarted, map[string]any{"call_id": "c1", "tool_or_op": "start", "kind": "mcp"}},
		{"completed", completed, KindToolCompleted, map[string]any{
			"call_id": "c1", "tool_or_op": "start", "kind": "mcp", "result_code": "ok", "duration_ms": float64(12), "cached": true, "queued": false,
		}},
		{"usage", usage, KindUsageRecorded, map[string]any{
			"harness": "cursor", "model": "example-model", "input_tokens": float64(10), "output_tokens": float64(4),
			"cache_read_tokens": float64(2), "cache_write_tokens": float64(1), "count": float64(1),
		}},
		{"guard", guard, KindGuardDecided, map[string]any{"harness": "cursor", "tool": "Bash", "decision": "deny", "rule": "deny-rm"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.evt.EventType != tc.typ {
				t.Errorf("event_type = %q, want %q", tc.evt.EventType, tc.typ)
			}
			if tc.evt.SchemaVersion != 1 {
				t.Errorf("schema_version = %d, want 1", tc.evt.SchemaVersion)
			}
			b, err := json.Marshal(tc.evt)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			var raw map[string]any
			if err := json.Unmarshal(b, &raw); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			payload, ok := raw["payload"].(map[string]any)
			if !ok {
				t.Fatalf("payload = %T, want object; json %s", raw["payload"], b)
			}
			for k, v := range tc.want {
				if payload[k] != v {
					t.Errorf("payload[%s] = %v, want %v", k, payload[k], v)
				}
			}
			if _, has := payload["args"]; has {
				t.Errorf("default payload includes args: %s", b)
			}
			if strings.Contains(string(b), "secret") || strings.Contains(string(b), "password") {
				t.Errorf("default JSON leaked credential-like text: %s", b)
			}
		})
	}
}

func TestArgSummaryOmittedByDefault(t *testing.T) {
	t.Parallel()
	evt := NewToolStarted(sampleEnvelope(), ToolCallStarted{CallID: "c1", ToolOrOp: "show", Kind: "mcp"})
	b, err := json.Marshal(evt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"args"`) {
		t.Errorf("default started event JSON includes args: %s", b)
	}
	if evt.Started == nil || evt.Started.Args != nil {
		t.Errorf("default Started.Args = %#v, want nil", evt.Started)
	}
}

func TestArgSummarySerializedWhenSet(t *testing.T) {
	t.Parallel()
	sum, err := NewArgSummary("id=ar-5jf4abce")
	if err != nil {
		t.Fatalf("NewArgSummary: %v", err)
	}
	started := NewToolStarted(sampleEnvelope(), ToolCallStarted{
		CallID: "c1", ToolOrOp: "show", Kind: "mcp", Args: &sum,
	})
	b, err := json.Marshal(started)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"args"`) || !strings.Contains(string(b), "id=ar-5jf4abce") {
		t.Errorf("started JSON missing args summary: %s", b)
	}

	completed := NewToolCompleted(sampleEnvelope(), ToolCallCompleted{
		CallID: "c1", ToolOrOp: "show", Kind: "mcp", ResultCode: "ok", Args: &sum,
	})
	b, err = json.Marshal(completed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"args"`) {
		t.Errorf("completed JSON missing args summary: %s", b)
	}
}

func TestArgSummaryPrivacy(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", MaxArgSummary+50)
	sum, err := NewArgSummary(long)
	if err != nil {
		t.Fatalf("NewArgSummary(long): %v", err)
	}
	if len(sum.Summary) > MaxArgSummary {
		t.Errorf("summary len = %d, want <= %d", len(sum.Summary), MaxArgSummary)
	}

	for _, raw := range []string{
		"password=hunter2",
		"Authorization: Bearer abc.def.ghi",
		"-----BEGIN PRIVATE KEY-----\nMII\n-----END PRIVATE KEY-----",
		"token=ghp_abcdefghijklmnopqrstuv",
	} {
		got, err := NewArgSummary(raw)
		if err != nil {
			t.Fatalf("NewArgSummary(%q): %v", raw, err)
		}
		if strings.Contains(got.Summary, "hunter2") || strings.Contains(got.Summary, "BEGIN PRIVATE KEY") || strings.Contains(got.Summary, "ghp_") {
			t.Errorf("NewArgSummary(%q) = %q, want redacted", raw, got.Summary)
		}
		if got.Summary == raw {
			t.Errorf("NewArgSummary(%q) kept raw credential text", raw)
		}
	}
}

func TestSubject(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, prefix, project, kind, want string
		ok                                bool
	}{
		{"started", "aries", "proj", KindToolStarted, "aries.v1.proj.tool.started", true},
		{"completed", "aries", "proj", KindToolCompleted, "aries.v1.proj.tool.completed", true},
		{"usage", "aries", "proj", KindUsageRecorded, "aries.v1.proj.usage.recorded", true},
		{"guard", "aries", "proj", KindGuardDecided, "aries.v1.proj.guard.decided", true},
		{"dot in project", "aries", "foo.bar", KindToolStarted, "aries.v1.foo_bar.tool.started", true},
		{"star in project", "aries", "foo*bar", KindToolStarted, "aries.v1.foo_bar.tool.started", true},
		{"gt in prefix", "ari>es", "proj", KindToolStarted, "ari_es.v1.proj.tool.started", true},
		{"space in project", "aries", "foo bar", KindToolStarted, "aries.v1.foo_bar.tool.started", true},
		{"tab in project", "aries", "foo\tbar", KindToolStarted, "aries.v1.foo_bar.tool.started", true},
		{"empty prefix", "", "proj", KindToolStarted, "", false},
		{"empty project", "aries", "", KindToolStarted, "", false},
		{"dots only prefix", "...", "proj", KindToolStarted, "", false},
		{"stars only project", "aries", "***", KindToolStarted, "", false},
		{"unknown kind", "aries", "proj", "tool.other", "", false},
		{"kind with wildcard", "aries", "proj", "tool.*", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Subject(tc.prefix, tc.project, tc.kind)
			if tc.ok {
				if err != nil {
					t.Fatalf("Subject(%q, %q, %q) = %v, want %q", tc.prefix, tc.project, tc.kind, err, tc.want)
				}
				if got != tc.want {
					t.Errorf("Subject(%q, %q, %q) = %q, want %q", tc.prefix, tc.project, tc.kind, got, tc.want)
				}
				if strings.ContainsAny(got, "*> \t") {
					t.Errorf("Subject(%q, %q, %q) = %q still has wildcard or whitespace", tc.prefix, tc.project, tc.kind, got)
				}
				return
			}
			if err == nil {
				t.Errorf("Subject(%q, %q, %q) = %q, want error", tc.prefix, tc.project, tc.kind, got)
			}
		})
	}
}

func TestSubjectKeepsAllowedRunes(t *testing.T) {
	t.Parallel()
	got, err := Subject("Aries_1", "Proj-2", KindUsageRecorded)
	if err != nil {
		t.Fatal(err)
	}
	if got != "Aries_1.v1.Proj-2.usage.recorded" {
		t.Errorf("Subject = %q, want Aries_1.v1.Proj-2.usage.recorded", got)
	}
}

func FuzzSubject(f *testing.F) {
	f.Add("aries", "proj", KindToolStarted)
	f.Add("a.b", "c*d", KindGuardDecided)
	f.Add("", "", "")
	f.Fuzz(func(t *testing.T, prefix, project, kind string) {
		got, err := Subject(prefix, project, kind)
		if err != nil {
			return
		}
		parts := strings.Split(got, ".")
		if len(parts) < 4 {
			t.Errorf("Subject(%q, %q, %q) = %q, want at least 4 tokens", prefix, project, kind, got)
		}
		if parts[1] != "v1" {
			t.Errorf("Subject version token = %q, want v1", parts[1])
		}
		for _, tok := range []string{parts[0], parts[2]} {
			if tok == "" {
				t.Errorf("empty sanitized token in %q", got)
			}
			for _, r := range tok {
				if !subjectRuneOK(r) {
					t.Errorf("token %q in %q has rune %q", tok, got, r)
				}
			}
		}
		if strings.ContainsAny(got, "*>") || strings.ContainsAny(got, " \t\n") {
			t.Errorf("Subject(%q, %q, %q) = %q contains wildcard or whitespace", prefix, project, kind, got)
		}
	})
}

func subjectRuneOK(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
}

func sampleEnvelope() Envelope {
	return Envelope{
		EventID:    "evt-1",
		OccurredAt: time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC),
		Source:     SourceAriesd,
		ProjectID:  "aries",
		Principal:  "alice",
		SessionID:  "sess-1",
		Harness:    "cursor",
		TraceID:    "tr",
		SpanID:     "sp",
	}
}

func sampleEvent(t *testing.T) Event {
	t.Helper()
	return NewToolStarted(sampleEnvelope(), ToolCallStarted{CallID: "c1", ToolOrOp: "prime", Kind: "mcp"})
}
