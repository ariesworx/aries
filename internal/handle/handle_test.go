package handle

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

// testKey is a fixed key for tests. It is not a secret: it only makes
// handles repeatable, and it never appears in a log line.
var testKey = bytes.Repeat([]byte{0x11}, KeyBytes)

func TestNewHandle(t *testing.T) {
	t.Parallel()
	alice := New(testKey, Person, "alice")
	if alice.String() != "p_ea497bac56964937" || alice.IsZero() || !Valid(alice.String()) {
		t.Fatalf("New(alice) = %q, zero %t", alice, alice.IsZero())
	}
	// The same name under the same key is the same handle, and another
	// name is another handle.
	if again := New(testKey, Person, "alice"); again != alice {
		t.Fatalf("New(alice) again = %q, want %q", again, alice)
	}
	if dana := New(testKey, Person, "dana"); dana.String() == alice.String() || dana.String() != "p_43dba3c2fa8cf6a3" {
		t.Fatalf("New(dana) = %q", dana)
	}
	// A session uses the same key and a different domain, so a session
	// id that equals a principal's name is not that principal's handle.
	sess := New(testKey, Session, "alice")
	if sess.String() == alice.String() || !strings.HasPrefix(sess.String(), "s_") || !ValidSession(sess.String()) {
		t.Fatalf("a session handle = %q, principal = %q", sess, alice)
	}
	if got := New(testKey, Session, "s-abcdefgh"); got.String() != "s_bfa08f3a9857b6d8" {
		t.Fatalf("session handle = %q", got)
	}
	// A machine has a domain of its own too: a machine named as a
	// principal or a session is neither's handle.
	mach := New(testKey, Machine, "alice")
	if !strings.HasPrefix(mach.String(), "m_") || !ValidMachine(mach.String()) ||
		mach.String()[2:] == alice.String()[2:] || mach.String()[2:] == sess.String()[2:] {
		t.Fatalf("a machine handle = %q, principal = %q, session = %q", mach, alice, sess)
	}
	if Valid(mach.String()) || ValidSession(mach.String()) || ValidMachine(alice.String()) {
		t.Fatalf("a machine handle passes as another kind, or another kind as a machine's")
	}
	// A trust rule has a domain of its own: a rule an admin named after
	// a principal is not that principal's handle, nor a session's or a
	// machine's of the same text.
	rule := New(testKey, TrustRule, "alice")
	if !strings.HasPrefix(rule.String(), "t_") || !ValidTrustRule(rule.String()) ||
		rule.String()[2:] == alice.String()[2:] || rule.String()[2:] == sess.String()[2:] || rule.String()[2:] == mach.String()[2:] {
		t.Fatalf("a trust rule's stand-in = %q, principal = %q, session = %q, machine = %q", rule, alice, sess, mach)
	}
	if again := New(testKey, TrustRule, "alice"); again != rule {
		t.Fatalf("New(TrustRule, alice) again = %q, want %q", again, rule)
	}
	if other := New(testKey, TrustRule, "deploy"); other == rule {
		t.Fatalf("two rules share the stand-in %q", rule)
	}
	if Valid(rule.String()) || ValidSession(rule.String()) || ValidMachine(rule.String()) || ValidTrustRule(alice.String()) {
		t.Fatalf("a trust rule's stand-in passes as another kind, or another kind as a rule's")
	}
	for _, tc := range []struct {
		name string
		key  []byte
		kind Kind
		val  string
	}{
		{"no key", nil, Person, "alice"},
		{"a short key", testKey[:16], Person, "alice"},
		{"a long key", append(testKey, 1), Person, "alice"},
		{"no name", testKey, Person, ""},
		{"an unknown kind", testKey, Kind(9), "alice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if h := New(tc.key, tc.kind, tc.val); !h.IsZero() || h.String() != "" {
				t.Fatalf("New = %q, want the zero handle", h)
			}
		})
	}
}

func TestValidHandle(t *testing.T) {
	t.Parallel()
	if !Valid("p_ea497bac56964937") || Valid("p_EA497BAC56964937") || Valid("p_ea497bac5696493") || Valid("s_bfa08f3a9857b6d8") || Valid("alice") {
		t.Fatal("Valid does not accept exactly p_ and 16 lowercase hex digits")
	}
	if !ValidSession("s_bfa08f3a9857b6d8") || ValidSession("p_ea497bac56964937") || ValidSession("s_BFA08F3A9857B6D8") {
		t.Fatal("ValidSession does not accept exactly s_ and 16 lowercase hex digits")
	}
	if !ValidTrustRule("t_bfa08f3a9857b6d8") || ValidTrustRule("p_ea497bac56964937") || ValidTrustRule("t_BFA08F3A9857B6D8") || ValidTrustRule("t_bfa08f3a9857b6d") {
		t.Fatal("ValidTrustRule does not accept exactly t_ and 16 lowercase hex digits")
	}
}

// A line of the journal, and of the audit stream, carries the handle
// and never the principal's name (decision 97). The table is what a
// caller logs; the sink is what is written.
func TestJournalOmitsPrincipalNames(t *testing.T) {
	t.Parallel()
	keyHex := "1111111111111111111111111111111111111111111111111111111111111111"
	namer := KeyNamer(testKey)
	alice, _ := namer.Principal("alice")
	dana, _ := namer.Principal("dana")
	bob, _ := namer.Principal("bob")
	sess, _ := namer.Session("s-abcdefgh")
	// A rule named after a principal, and one that is not.
	ruleAlice, _ := namer.TrustRule("alice")
	ruleDeploy, _ := namer.TrustRule("deploy-main")
	proj := "0190a8a0-0000-7000-8000-00000000000a"

	for _, tc := range []struct {
		name string
		// namer is set unless none is.
		namer bool
		attrs []any
		// want is the fields the line carries. An absent field is "".
		want map[string]string
		// absent are names and the key that the whole line must not hold.
		absent []string
	}{
		{
			name:   "a request",
			namer:  true,
			attrs:  []any{"event", "request.done", "principal", "alice", "session", "s-abcdefgh", "by", "dana"},
			want:   map[string]string{"principal": alice.String(), "session": sess.String(), "by": dana.String()},
			absent: []string{"alice", "dana", "s-abcdefgh", keyHex},
		},
		{
			name:  "an audit line for a principal",
			namer: true,
			attrs: []any{"event", "audit.principal.add", "audit", true, "op", "principal.add",
				"principal", "dana", "session", "cli", "subject", "alice", "target", "alice"},
			want:   map[string]string{"principal": dana.String(), "subject": alice.String(), "target": alice.String()},
			absent: []string{"alice", "dana", keyHex},
		},
		{
			name:  "an audit line for a membership",
			namer: true,
			attrs: []any{"event", "audit.member.set", "op", "member.set", "principal", "dana",
				"subject", "bob", "target", proj + "/bob", "project", proj, "role", "member"},
			want: map[string]string{"principal": dana.String(), "subject": bob.String(),
				"target": proj + "/" + bob.String(), "project": proj, "role": "member"},
			absent: []string{"bob", "dana", keyHex},
		},
		{
			name:  "an audit line for a key keeps the fingerprint",
			namer: true,
			attrs: []any{"event", "audit.key.add", "op", "key.add", "principal", "dana",
				"subject", "alice", "target", "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
				"fingerprint", "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},
			want:   map[string]string{"subject": alice.String(), "target": "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},
			absent: []string{"alice", "dana"},
		},
		{
			name:  "an audit line for the role @coordinators",
			namer: true,
			attrs: []any{"event", "audit.coordinator.grant", "op", "coordinator.grant", "principal", "dana",
				"subject", "bob", "target", proj + "/bob", "project", proj},
			want: map[string]string{"principal": dana.String(), "subject": bob.String(),
				"target": proj + "/" + bob.String(), "project": proj},
			absent: []string{"bob", "dana", keyHex},
		},
		{
			name:  "a coordinator revoked",
			namer: true,
			attrs: []any{"event", "audit.coordinator.revoke", "op", "coordinator.revoke", "principal", "dana",
				"subject", "bob", "target", proj + "/bob", "project", proj},
			want:   map[string]string{"target": proj + "/" + bob.String()},
			absent: []string{"bob", "dana", keyHex},
		},
		{
			name:  "a trust rule named after a principal",
			namer: true,
			attrs: []any{"event", "audit.trust.add", "audit", true, "seq", 41, "op", "trust.add", "principal", "dana",
				"subject", "bob", "target", "alice"},
			// The rule's stand-in, never alice's handle: the rule is not
			// alice. seq is as logged, and finds the control event.
			want:   map[string]string{"principal": dana.String(), "subject": bob.String(), "target": ruleAlice.String(), "seq": "41"},
			absent: []string{"alice", alice.String(), "dana", "bob", keyHex},
		},
		{
			name:  "a trust rule set",
			namer: true,
			attrs: []any{"event", "audit.trust.set", "op", "trust.set", "principal", "dana",
				"subject", "bob", "target", "deploy-main"},
			want:   map[string]string{"subject": bob.String(), "target": ruleDeploy.String()},
			absent: []string{"deploy-main", "dana", "bob", keyHex},
		},
		{
			name:   "a trust rule removed",
			namer:  true,
			attrs:  []any{"event", "audit.trust.remove", "op", "trust.remove", "principal", "dana", "target", "deploy-main"},
			want:   map[string]string{"target": ruleDeploy.String()},
			absent: []string{"deploy-main", "dana", keyHex},
		},
		{
			name:  "a workload's sign-in names its rule by the same stand-in",
			namer: true,
			attrs: []any{"event", "signin.granted", "principal", "bob", "provider", "github", "grant", "g1",
				"flow", "workload", "trust_rule", "alice"},
			want:   map[string]string{"principal": bob.String(), "trust_rule": ruleAlice.String(), "provider": "github"},
			absent: []string{"alice", alice.String(), "bob", keyHex},
		},
		{
			name:  "a project's target is left as it is",
			namer: true,
			attrs: []any{"event", "audit.project.add", "op", "project.add", "principal", "dana", "target", proj, "project", proj},
			want:  map[string]string{"target": proj, "project": proj},
		},
		{
			name:   "the configured admins",
			namer:  true,
			attrs:  []any{"event", "daemon.serving", "admins", []string{"alice", "dana"}},
			want:   map[string]string{"admins": alice.String() + " " + dana.String()},
			absent: []string{"alice", "dana", keyHex},
		},
		{
			name:  "an error that quotes the principal on the line",
			namer: true,
			attrs: []any{"event", "handshake.failed", "principal", "alice",
				"err", "alice is disabled on this server; ask a server admin to run `aries admin principal enable alice`"},
			want: map[string]string{"principal": alice.String(),
				"err": alice.String() + " is disabled on this server; ask a server admin to run `aries admin principal enable " + alice.String() + "`"},
			absent: []string{"alice", keyHex},
		},
		{
			name:  "no key: the name is left out, never written",
			namer: false,
			attrs: []any{"event", "request.done", "principal", "alice", "session", "s-abcdefgh", "subject", "dana", "op", "principal.add", "target", "alice",
				"err", "alice is disabled"},
			want: map[string]string{"principal": Unavailable, "session": Unavailable, "subject": Unavailable, "target": Unavailable,
				"err": Unavailable + " is disabled"},
			absent: []string{"alice", "dana", "s-abcdefgh"},
		},
		{
			name:  "no key: a trust rule's name is left out too",
			namer: false,
			attrs: []any{"event", "audit.trust.add", "op", "trust.add", "principal", "dana", "target", "deploy-main",
				"trust_rule", "deploy-main"},
			want:   map[string]string{"target": Unavailable, "trust_rule": Unavailable},
			absent: []string{"deploy-main", "dana"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			j := NewJournal(slog.NewJSONHandler(&buf, nil))
			if tc.namer {
				j.SetNamer(namer)
			}
			slog.New(j).Info("a line", tc.attrs...)
			got := decodeObject(t, buf.String())
			for k, want := range tc.want {
				s := fieldText(got[k])
				if k == "admins" {
					// The slice is written as JSON. Either order of the
					// two handles is the same people.
					if !strings.Contains(s, alice.String()) || !strings.Contains(s, dana.String()) || strings.Contains(s, "alice") {
						t.Errorf("admins = %q, want the two handles", s)
					}
					continue
				}
				if s != want {
					t.Errorf("%s = %q, want %q", k, s, want)
				}
			}
			line := buf.String()
			for _, bad := range tc.absent {
				if strings.Contains(line, bad) {
					t.Errorf("the line holds %q:\n%s", bad, line)
				}
			}
		})
	}
}

// fieldText is a decoded JSON value as the text the test compares.
func TestJournalRewritesALoggerThatAlreadyNamesSomeone(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	j := NewJournal(slog.NewJSONHandler(&buf, nil))
	j.SetNamer(KeyNamer(testKey))
	alice, _ := KeyNamer(testKey).Principal("alice")
	slog.New(j).With("principal", "alice", "session", "s-abcdefgh").Info("connected", "event", "conn.opened")
	if strings.Contains(buf.String(), "alice") || strings.Contains(buf.String(), "s-abcdefgh") || !strings.Contains(buf.String(), alice.String()) {
		t.Fatalf("a logger that already carries the principal wrote %s", buf.String())
	}
}

func fieldText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}
