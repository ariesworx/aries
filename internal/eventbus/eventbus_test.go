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
			if path := strings.Trim(imp.Path.Value, `"`); strings.Contains(path, ".") {
				t.Errorf("%s imports %s, want stdlib only", name, path)
			}
		}
	}
}

// TestPortTrimmed holds the port to event-export.md §3.4: no argument
// summary and no bus subject.
func TestPortTrimmed(t *testing.T) {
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
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for id := range f.Scope.Objects {
			for _, gone := range []string{"ArgSummary", "NewArgSummary", "MaxArgSummary", "Subject"} {
				if id == gone {
					t.Errorf("%s declares %s, which event-export.md §3.4 removes", name, id)
				}
			}
		}
	}
}

func TestNopPublisherSafe(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	evt := sampleEvent()

	var nilNop *NopPublisher
	for i, p := range []Publisher{NopPublisher{}, Of(nil), Of(nilNop), Of(NopPublisher{})} {
		p.Publish(ctx, evt)
		if err := p.Close(ctx); err != nil {
			t.Errorf("publisher %d Close = %v, want nil", i, err)
		}
	}
}

func TestNopPublisherNoAllocs(t *testing.T) {
	// Serial: testing.AllocsPerRun panics if the test is parallel.
	ctx := context.Background()
	evt := sampleEvent()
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
	if _, ok := Of(nil).(NopPublisher); !ok {
		t.Errorf("Of(nil) = %T, want NopPublisher", Of(nil))
	}
}

// TestPayloadsJSON holds each payload's fields to event-export.md §3.4:
// their names are kept once they ship (§3.5).
func TestPayloadsJSON(t *testing.T) {
	t.Parallel()
	env := sampleEnvelope()
	cases := []struct {
		name string
		evt  Event
		kind string
		want map[string]any
	}{
		{"request", NewRequestCompleted(env, RequestCompleted{Op: "start", Result: "ok", DurationMS: 12,
			Project: "0f9c2a8e-1111-4222-8333-944455556666", Principal: "p_abc", Session: "s_def", Harness: "claude-code"}),
			KindRequestCompleted, map[string]any{"op": "start", "result": "ok", "duration_ms": float64(12),
				"project": "0f9c2a8e-1111-4222-8333-944455556666", "principal": "p_abc", "session": "s_def", "harness": "claude-code",
				"trace_id": env.TraceID, "span_id": env.SpanID}},
		{"usage", NewUsageRecorded(env, UsageRecorded{Harness: "claude-code", Model: "(other)", InputTokens: 10, OutputTokens: 4,
			CacheReadTokens: 2, CacheWriteTokens: 1, CacheWrite1hTokens: 3, Records: 2, Principal: "p_abc", Session: "s_def"}),
			KindUsageRecorded, map[string]any{"harness": "claude-code", "model": "(other)", "input_tokens": float64(10),
				"output_tokens": float64(4), "cache_read_tokens": float64(2), "cache_write_tokens": float64(1),
				"cache_write_1h_tokens": float64(3), "records": float64(2), "principal": "p_abc", "session": "s_def"}},
		{"log", NewLogEvent(env, LogEvent{Seq: 41, Epoch: "e1", Op: "issue.create", TargetKind: "issue", Issue: "ar-abcdefgh",
			Principal: "p_abc", Session: "s_def"}),
			KindLogEvent, map[string]any{"seq": float64(41), "epoch": "e1", "op": "issue.create", "target_kind": "issue",
				"issue": "ar-abcdefgh", "principal": "p_abc", "session": "s_def"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.evt.Kind != tc.kind {
				t.Errorf("Kind = %q, want %q", tc.evt.Kind, tc.kind)
			}
			data, err := tc.evt.Data()
			if err != nil {
				t.Fatalf("Data: %v", err)
			}
			b, err := json.Marshal(data)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			var got map[string]any
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Errorf("data has %d fields, want %d: %s", len(got), len(tc.want), b)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("data[%s] = %v, want %v", k, got[k], v)
				}
			}
		})
	}
}

func TestOptionalFieldsOmitted(t *testing.T) {
	t.Parallel()
	evt := NewRequestCompleted(Envelope{}, RequestCompleted{Op: "show", Result: "not_found"})
	data, err := evt.Data()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"op":"show","result":"not_found","duration_ms":0}`; string(b) != want {
		t.Errorf("data = %s, want %s", b, want)
	}
}

func TestDataRefusesUnsent(t *testing.T) {
	t.Parallel()
	for _, evt := range []Event{
		{Kind: KindToolStarted},
		{Kind: KindGuardDecided},
		{Kind: "nonsense"},
		{Kind: KindRequestCompleted},
		{Kind: KindUsageRecorded, Log: &LogEvent{}},
	} {
		if _, err := evt.Data(); err == nil {
			t.Errorf("Data of %+v = nil error, want one", evt)
		}
	}
}

func TestConstructorsCopy(t *testing.T) {
	t.Parallel()
	p := UsageRecorded{Model: "m"}
	evt := NewUsageRecorded(Envelope{}, p)
	p.Model = "changed"
	if evt.Usage.Model != "m" {
		t.Errorf("payload aliased the caller's: %q", evt.Usage.Model)
	}
}

func TestLogEventID(t *testing.T) {
	t.Parallel()
	const project, epoch = "0f9c2a8e-1111-4222-8333-944455556666", "0123456789abcdef0123456789abcdef"
	if got, want := LogEventID(project, epoch, 42), project+":"+epoch+":42"; got != want {
		t.Errorf("LogEventID = %q, want %q", got, want)
	}
}

func sampleEnvelope() Envelope {
	return Envelope{
		OccurredAt: time.Date(2026, 12, 29, 17, 0, 0, 123456789, time.UTC),
		Subject:    "0f9c2a8e-1111-4222-8333-944455556666",
		TraceID:    "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:     "00f067aa0ba902b7",
	}
}

func sampleEvent() Event {
	return NewRequestCompleted(sampleEnvelope(), RequestCompleted{Op: "start", Result: "ok", DurationMS: 3})
}
