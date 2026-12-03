package handle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/proto"
)

func newTestJournal() *Journal {
	j := NewJournal(slog.DiscardHandler)
	j.SetNamer(KeyNamer(testKey))
	return j
}

// An error value is what the call sites pass (`"err", err`), and slog
// records it as KindAny. The name inside it is still a name.
func TestJournalScrubsErrorValues(t *testing.T) {
	t.Parallel()
	alice, _ := KeyNamer(testKey).Principal("alice")
	wrapped := fmt.Errorf("handshake: %w", errors.New("alice is disabled"))
	protoErr := proto.Errf(proto.CodeForbidden, "ask a server admin to enable alice", "alice is disabled on this server")
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"a real error", errors.New("alice is disabled")},
		{"a wrapped error", wrapped},
		{"a proto error", protoErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			j := newTestJournal()
			var buf bytes.Buffer
			j.next = slog.NewJSONHandler(&buf, nil)
			slog.New(j).Info("m", "principal", "alice", "err", tc.err)
			if strings.Contains(buf.String(), "alice") {
				t.Fatalf("the line holds the name:\n%s", buf.String())
			}
			if !strings.Contains(buf.String(), alice.String()) {
				t.Fatalf("the line has no handle:\n%s", buf.String())
			}
			got, _ := decodeFirst(t, buf.String())
			errText := fieldText(got["err"])
			if !strings.Contains(errText, alice.String()) || strings.Contains(errText, "alice") {
				t.Fatalf("err = %q, want the handle in place of the name", errText)
			}
		})
	}
}

// A fmt.Stringer and a LogValuer are text too, once resolved.
func TestJournalScrubsStringerAndLogValuer(t *testing.T) {
	t.Parallel()
	alice, _ := KeyNamer(testKey).Principal("alice")
	j := newTestJournal()
	var buf bytes.Buffer
	j.next = slog.NewJSONHandler(&buf, nil)
	slog.New(j).Info("m", "principal", "alice", "err", stringer("alice is disabled"), "cause", valuer("cause: alice"))
	if strings.Contains(buf.String(), "alice") {
		t.Fatalf("the line holds the name:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), alice.String()) {
		t.Fatalf("the line has no handle:\n%s", buf.String())
	}
}

type stringer string

func (s stringer) String() string { return string(s) }

type valuer string

func (v valuer) LogValue() slog.Value { return slog.StringValue(string(v)) }

// A group, and WithGroup, hide the key logs.KindOf would recognize.
func TestJournalGroups(t *testing.T) {
	t.Parallel()
	alice, _ := KeyNamer(testKey).Principal("alice")
	t.Run("group", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal()
		var buf bytes.Buffer
		j.next = slog.NewJSONHandler(&buf, nil)
		slog.New(j).Info("m", slog.Group("g", "principal", "alice"))
		if strings.Contains(buf.String(), "alice") || !strings.Contains(buf.String(), alice.String()) {
			t.Fatalf("group wrote %s", buf.String())
		}
	})
	t.Run("with group", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal()
		var buf bytes.Buffer
		j.next = slog.NewJSONHandler(&buf, nil)
		slog.New(j).WithGroup("g").Info("m", "principal", "alice")
		if strings.Contains(buf.String(), "alice") || !strings.Contains(buf.String(), alice.String()) {
			t.Fatalf("WithGroup wrote %s", buf.String())
		}
	})
}

// admins is not only a []string.
func TestJournalAdminsShapes(t *testing.T) {
	t.Parallel()
	alice, _ := KeyNamer(testKey).Principal("alice")
	dana, _ := KeyNamer(testKey).Principal("dana")
	t.Run("a string", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal()
		var buf bytes.Buffer
		j.next = slog.NewJSONHandler(&buf, nil)
		slog.New(j).Info("m", "admins", "alice")
		if strings.Contains(buf.String(), "alice") || !strings.Contains(buf.String(), alice.String()) {
			t.Fatalf("admins string wrote %s", buf.String())
		}
	})
	t.Run("a slice of any", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal()
		var buf bytes.Buffer
		j.next = slog.NewJSONHandler(&buf, nil)
		slog.New(j).Info("m", "admins", []any{"alice", "dana"})
		if strings.Contains(buf.String(), "alice") || strings.Contains(buf.String(), "dana") ||
			!strings.Contains(buf.String(), alice.String()) || !strings.Contains(buf.String(), dana.String()) {
			t.Fatalf("admins []any wrote %s", buf.String())
		}
	})
}

// The message is scrubbed, and the match ignores case and stops at a
// word boundary.
func TestJournalScrubsMessage(t *testing.T) {
	t.Parallel()
	alice, _ := KeyNamer(testKey).Principal("alice")
	j := newTestJournal()
	var buf bytes.Buffer
	j.next = slog.NewJSONHandler(&buf, nil)
	slog.New(j).Info("Alice signed in", "principal", "alice", "err", "ALICE is disabled, alice-laptop is not")
	raw := buf.String()
	if strings.Contains(raw, "Alice") || strings.Contains(raw, "ALICE") || strings.Contains(raw, `"alice"`) {
		t.Fatalf("the line holds the name:\n%s", raw)
	}
	if !strings.Contains(raw, alice.String()) {
		t.Fatalf("the line has no handle:\n%s", raw)
	}
	if !strings.Contains(raw, "alice-laptop") {
		t.Fatalf("a longer token was rewritten:\n%s", raw)
	}
}

// A name seen on an earlier line is scrubbed from a later line that
// does not name the principal again. A name never seen is left, which
// is the limit docs/server.md states.
func TestJournalScrubsNamesSeenEarlier(t *testing.T) {
	t.Parallel()
	alice, _ := KeyNamer(testKey).Principal("alice")
	j := newTestJournal()
	var buf bytes.Buffer
	j.next = slog.NewJSONHandler(&buf, nil)
	slog.New(j).Info("connected", "principal", "alice")
	slog.New(j).Info("ALICE dropped the lock")
	slog.New(j).Info("carol was not a field")
	raw := buf.String()
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) < 3 {
		t.Fatalf("lines = %q", raw)
	}
	if strings.Contains(lines[1], "ALICE") || strings.Contains(lines[1], "alice") || !strings.Contains(lines[1], alice.String()) {
		t.Fatalf("the later line holds the name or lacks the handle: %s", lines[1])
	}
	if !strings.Contains(lines[2], "carol") {
		t.Fatalf("a name that was never a field was removed: %s", lines[2])
	}
}

// lock and check are text a person chose. They stay as logged, even
// when the same text is a principal's name.
func TestJournalLeavesLockAndCheckRaw(t *testing.T) {
	t.Parallel()
	j := newTestJournal()
	var buf bytes.Buffer
	j.next = slog.NewJSONHandler(&buf, nil)
	slog.New(j).Info("m", "principal", "alice", "lock", "alice", "check", "alice")
	got := decodeObject(t, buf.String())
	if got["lock"] != "alice" || got["check"] != "alice" {
		t.Fatalf("lock = %q, check = %q, want both left as logged", got["lock"], got["check"])
	}
	if got["principal"] == "alice" {
		t.Fatalf("principal was left as the name: %s", buf.String())
	}
}

// With no key, an audit line still records who acted, as the
// placeholder, and the journal says once why. The name is not written.
func TestJournalAuditWithoutKeyUsesPlaceholder(t *testing.T) {
	t.Parallel()
	j := NewJournal(slog.DiscardHandler)
	var buf bytes.Buffer
	j.next = slog.NewJSONHandler(&buf, nil)
	args := []any{"event", "audit.principal.add", "op", "principal.add", "principal", "alice", "session", "s-d", "target", "alice", "err", errors.New("alice is disabled")}
	slog.New(j).Info("audit", args...)
	slog.New(j).Info("audit", args...)
	raw := buf.String()
	if strings.Contains(raw, "alice") || strings.Contains(raw, "s-d") {
		t.Fatalf("the line holds a name or a session id:\n%s", raw)
	}
	nUnavailable, nWarn := 0, 0
	for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		if strings.Contains(line, `"principal":"unavailable"`) && strings.Contains(line, `"target":"unavailable"`) && strings.Contains(line, `"session":"unavailable"`) {
			nUnavailable++
		}
		if strings.Contains(line, string(logs.TelemetryKeyUnavailable)) {
			nWarn++
		}
	}
	if nUnavailable != 2 {
		t.Fatalf("%d audit lines with the placeholder, want 2:\n%s", nUnavailable, raw)
	}
	if nWarn != 1 {
		t.Fatalf("%d warnings, want 1:\n%s", nWarn, raw)
	}
}

func decodeFirst(t *testing.T, raw string) (map[string]any, string) {
	t.Helper()
	return decodeObject(t, raw), raw
}

func decodeObject(t *testing.T, raw string) map[string]any {
	t.Helper()
	var got map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("line %q is not JSON: %v", raw, err)
	}
	return got
}
