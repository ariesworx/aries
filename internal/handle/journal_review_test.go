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
	"github.com/ariesworx/aries/internal/store"
)

func init() {
	// The journal reads the store's reserved set; it does not keep one.
	SetReserved(store.ReservedPrincipals)
}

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
	t.Run("a comma-separated string", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal()
		var buf bytes.Buffer
		j.next = slog.NewJSONHandler(&buf, nil)
		log := slog.New(j)
		log.Info("m", "admins", "alice, dana")
		log.Info("later alice and dana")
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("lines = %q", buf.String())
		}
		if strings.Contains(lines[0], "alice") || strings.Contains(lines[0], "dana") ||
			!strings.Contains(lines[0], alice.String()) || !strings.Contains(lines[0], dana.String()) {
			t.Fatalf("admins string wrote %s", lines[0])
		}
		if strings.Contains(lines[1], "alice") || strings.Contains(lines[1], "dana") ||
			!strings.Contains(lines[1], alice.String()) || !strings.Contains(lines[1], dana.String()) {
			t.Fatalf("the names were not split before they were remembered: %s", lines[1])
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

// A reserved principal is still a handle in its field. It is not
// remembered, so a later sentence can say the word. The names are the
// store's reserved set.
func TestJournalDoesNotRememberReservedPrincipals(t *testing.T) {
	t.Parallel()
	if len(store.ReservedPrincipals) == 0 {
		t.Fatal("the store has no reserved principals")
	}
	for _, name := range store.ReservedPrincipals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := newTestJournal()
			var buf bytes.Buffer
			j.next = slog.NewJSONHandler(&buf, nil)
			log := slog.New(j)
			log.Info("reaped", "by", name)
			log.Info("wait until " + name + " restarts")
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			if len(lines) != 2 {
				t.Fatalf("lines = %q", buf.String())
			}
			want, _ := KeyNamer(testKey).Principal(name)
			got := decodeObject(t, lines[0])
			if got["by"] != want.String() {
				t.Fatalf("by = %v, want %s", got["by"], want)
			}
			later := decodeObject(t, lines[1])
			if later["msg"] != "wait until "+name+" restarts" {
				t.Fatalf("msg = %v, want the reserved name left in the sentence", later["msg"])
			}
		})
	}
}

// A short name, or a word a sentence uses, is a handle in its field and
// is left in later text.
func TestJournalDoesNotRememberShortOrCommonNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"to", "or", "admin", "error", "ab", "x"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := newTestJournal()
			var buf bytes.Buffer
			j.next = slog.NewJSONHandler(&buf, nil)
			log := slog.New(j)
			log.Info("seen", "principal", name)
			log.Info("still " + name + " here")
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			if len(lines) != 2 {
				t.Fatalf("lines = %q", buf.String())
			}
			want, _ := KeyNamer(testKey).Principal(name)
			got := decodeObject(t, lines[0])
			if got["principal"] != want.String() {
				t.Fatalf("principal = %v, want %s", got["principal"], want)
			}
			later := decodeObject(t, lines[1])
			if later["msg"] != "still "+name+" here" {
				t.Fatalf("msg = %v, want the word left in the sentence", later["msg"])
			}
		})
	}
}

// The names seen as fields are bounded at principals_per_server's
// default. Past it, the least recently seen name that is no principal
// of the server's is the one a later sentence may say again; a name
// just seen is still scrubbed, and so is a principal the server knows,
// however long ago it was seen (docs/server.md, Logs).
func TestJournalForgetsTheLeastRecentlySeenName(t *testing.T) {
	t.Parallel()
	if rememberedNames != 5000 {
		t.Fatalf("rememberedNames = %d, want principals_per_server's default, 5000", rememberedNames)
	}
	j := newTestJournal()
	var buf bytes.Buffer
	j.next = slog.NewJSONHandler(&buf, nil)
	log := slog.New(j)
	name := func(i int) string { return fmt.Sprintf("n%04d", i) }
	// n0002 is a principal of the server's; n0001 is not.
	j.SetPrincipals([]string{name(2)})
	for i := range rememberedNames {
		log.Info("seen", "principal", name(i))
	}
	log.Info("again", "principal", name(0))
	log.Info("overflow", "principal", name(rememberedNames))
	log.Info("overflow", "principal", name(rememberedNames+1))
	buf.Reset()
	kept, dropped, known := name(0), name(1), name(2)
	log.Info("later " + kept + " and " + dropped + " and " + known)
	raw := buf.String()
	for _, n := range []string{kept, known} {
		h, _ := KeyNamer(testKey).Principal(n)
		if strings.Contains(raw, n) || !strings.Contains(raw, h.String()) {
			t.Fatalf("%s was not scrubbed:\n%s", n, raw)
		}
	}
	if !strings.Contains(raw, dropped) {
		t.Fatalf("the least recently seen name that is no principal was still scrubbed:\n%s", raw)
	}
}

// The principals the control store knows are scrubbed from free text
// whether or not this process has seen them as a field: after a restart,
// a journal given them scrubs them on its first line.
func TestJournalScrubsKnownPrincipals(t *testing.T) {
	t.Parallel()
	carol, _ := KeyNamer(testKey).Principal("carol")
	for _, tc := range []struct {
		name  string
		known []string
		msg   string
		want  string
	}{
		{"a principal never seen as a field", []string{"carol"}, "carol is disabled", carol.String() + " is disabled"},
		{"in any case", []string{"carol"}, "Carol and CAROL", carol.String() + " and " + carol.String()},
		{"only a whole word", []string{"carol"}, "carols caroline carol, carol.example", "carols caroline " + carol.String() + ", carol.example"},
		// The words a sentence needs stay as they are, as for a name
		// seen as a field.
		{"a short name", []string{"al"}, "al is short", "al is short"},
		{"a stop word", []string{"admin"}, "ask an admin", "ask an admin"},
		{"a reserved principal", []string{"ariesd"}, "until ariesd restarts", "until ariesd restarts"},
		{"no principals given", nil, "carol is disabled", "carol is disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// A new journal, as after a restart.
			j := newTestJournal()
			var buf bytes.Buffer
			j.next = slog.NewJSONHandler(&buf, nil)
			j.SetPrincipals(tc.known)
			slog.New(j).Info(tc.msg, "event", "request.done")
			got := decodeObject(t, buf.String())
			if got["msg"] != tc.want {
				t.Fatalf("msg = %q, want %q", got["msg"], tc.want)
			}
		})
	}
}

// A new set replaces the last, and a journal derived with With shares
// it. With no key, a known principal is unavailable, never the name.
func TestJournalPrincipalsReplacedAndShared(t *testing.T) {
	t.Parallel()
	j := newTestJournal()
	var buf bytes.Buffer
	j.next = slog.NewJSONHandler(&buf, nil)
	derived := slog.New(j).With("event", "request.done")
	j.SetPrincipals([]string{"carol"})
	j.SetPrincipals([]string{"carol", "erin"})
	derived.Info("carol and erin")
	carol, _ := KeyNamer(testKey).Principal("carol")
	erin, _ := KeyNamer(testKey).Principal("erin")
	if got := decodeObject(t, buf.String())["msg"]; got != carol.String()+" and "+erin.String() {
		t.Fatalf("msg = %q", got)
	}

	buf.Reset()
	nokey := NewJournal(slog.NewJSONHandler(&buf, nil))
	nokey.SetPrincipals([]string{"carol"})
	slog.New(nokey).Info("carol is disabled", "event", "request.done")
	if raw := buf.String(); strings.Contains(raw, "carol") || !strings.Contains(raw, Unavailable+" is disabled") {
		t.Fatalf("with no key:\n%s", raw)
	}
}

// Every principal field and every session field is rewritten because of
// its kind, including one added to the log schema later.
func TestJournalRewritesByKind(t *testing.T) {
	t.Parallel()
	alice, _ := KeyNamer(testKey).Principal("alice")
	sess, _ := KeyNamer(testKey).Session("s-abcdefgh")
	var principals, sessions int
	for _, key := range logs.Keys() {
		switch logs.KindOf(key) {
		case logs.KindPrincipal:
			principals++
			t.Run(key, func(t *testing.T) {
				t.Parallel()
				j := newTestJournal()
				var buf bytes.Buffer
				j.next = slog.NewJSONHandler(&buf, nil)
				slog.New(j).Info("m", key, "alice")
				got := decodeObject(t, buf.String())
				if got[key] != alice.String() {
					t.Fatalf("%s = %v, want %s\n%s", key, got[key], alice, buf.String())
				}
			})
		case logs.KindSession:
			sessions++
			t.Run(key, func(t *testing.T) {
				t.Parallel()
				j := newTestJournal()
				var buf bytes.Buffer
				j.next = slog.NewJSONHandler(&buf, nil)
				slog.New(j).Info("m", key, "s-abcdefgh")
				got := decodeObject(t, buf.String())
				if got[key] != sess.String() {
					t.Fatalf("%s = %v, want %s\n%s", key, got[key], sess, buf.String())
				}
			})
		}
	}
	if principals == 0 || sessions == 0 {
		t.Errorf("the schema has %d principal fields and %d session fields", principals, sessions)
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
