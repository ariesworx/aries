package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/handle"
	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// journalKey is the key jsonLogged uses when the server exports no
// telemetry. It is not a secret: it only makes handles repeatable in tests.
var journalKey = bytes.Repeat([]byte{0x11}, handle.KeyBytes)

// jsonLine is one line of the daemon's log in JSON.
type jsonLine map[string]any

// str is the line's field key as text, or "" when it is absent or not
// text.
func (l jsonLine) str(key string) string {
	s, _ := l[key].(string)
	return s
}

// jsonLogged has m's server log in JSON, at debug, through the logger
// ariesd makes, and returns where the lines go. It is called before
// the server opens a store, since a store's logger is made when it
// opens.
func jsonLogged(t *testing.T, m *multi) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	log, err := NewLogger(buf, "debug", "json")
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Logger = log
	// The production logger writes handles. A server that exports
	// telemetry uses that key, so a line and a span agree; a test
	// without one uses journalKey.
	if m.tel != nil {
		BindJournal(log, m.tel)
	} else {
		BindJournalNamer(log, handle.KeyNamer(journalKey))
	}
	return buf
}

// loggedPerson and loggedSession are what the journal writes for name
// and id when jsonLogged used journalKey.
func loggedPerson(name string) string {
	return handle.New(journalKey, handle.Person, name).String()
}

func loggedSession(id string) string {
	if id == "" {
		return ""
	}
	return handle.New(journalKey, handle.Session, id).String()
}

// loggedRule is what the journal writes for a trust rule's name when
// jsonLogged used journalKey.
func loggedRule(name string) string {
	return handle.New(journalKey, handle.TrustRule, name).String()
}

// loggedTarget is what an audit line writes for the event's target.
func loggedTarget(op store.Op, target string) string {
	if handle.TargetTrustRule(string(op)) {
		return loggedRule(target)
	}
	principal, project, ok := handle.TargetPrincipal(string(op), target)
	if !ok {
		return target
	}
	h := loggedPerson(principal)
	if project != "" {
		return project + "/" + h
	}
	return h
}

// logLines decodes the JSON lines in text.
func jsonLines(t *testing.T, text string) []jsonLine {
	t.Helper()
	var out []jsonLine
	for raw := range strings.SplitSeq(text, "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var l jsonLine
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			t.Fatalf("log line %q is not JSON: %v", raw, err)
		}
		out = append(out, l)
	}
	return out
}

// auditLines returns the lines of the audit stream among ls.
func auditLines(ls []jsonLine) []jsonLine {
	var out []jsonLine
	for _, l := range ls {
		if l[logs.KeyAudit] == true {
			out = append(out, l)
		}
	}
	return out
}

// controlEvents returns every event of m's control store with seq
// greater than after.
func controlEvents(t *testing.T, m *multi, after int64) []store.Event {
	t.Helper()
	var all []store.Event
	for {
		evs, err := m.ctl.Events(t.Context(), after, 1000)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, evs...)
		if len(evs) < 1000 {
			return all
		}
		after = evs[len(evs)-1].Seq
	}
}

// Each event of the control store's log that changes who has access to
// what is also written as one log line with audit=true, after the write
// commits: the actor, the op and the target (design §16.4, decision 30).
// The stream is read from the event log, so it is that log's copy and
// can say nothing the log does not.
func TestAuditStream(t *testing.T) {
	t.Parallel()
	m := newMulti(t, Limits{ControlWriteRate: 100000, ControlWriteBurst: 100000}, nil)
	out := jsonLogged(t, m)
	m.project(t, projA, "alice=admin")
	m.refresh(t.Context())
	// What was written before the daemon started is history it does not
	// repeat: the stream starts at the newest event there was then, as
	// New has it start.
	m.auditStart(t.Context())
	m.tick(t.Context(), false)
	if got := auditLines(jsonLines(t, out.String())); len(got) != 0 {
		t.Fatalf("%d audit lines for events from before the server started, want none: %v", len(got), got)
	}
	start, err := m.ctl.LastEventSeq(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	d := mustDialTo(t, m.Server, dana, projA)
	key := keyLine(t, "hal")
	fp := fingerprintOf(t, "hal")
	// Every op that changes access, through the server.
	mustAsk[proto.PrincipalAddResult](d, proto.OpPrincipalAdd, proto.PrincipalAddArgs{Name: "hal", Project: projA})
	mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "hal", Key: key + " hal@example.com"})
	mustAsk[proto.MemberSetResult](d, proto.OpMemberSet, proto.MemberSetArgs{Name: "hal", Project: projA, Role: "admin"})
	mustAsk[proto.CoordinatorWriteResult](d, proto.OpCoordinatorGrant, proto.CoordinatorArgs{Name: "hal", Project: projA})
	mustAsk[proto.CoordinatorWriteResult](d, proto.OpCoordinatorRevoke, proto.CoordinatorArgs{Name: "hal", Project: projA})
	mustAsk[proto.KeyResult](d, proto.OpKeyRemove, proto.KeyRemoveArgs{Fingerprint: fp})
	mustAsk[proto.MemberRemoveResult](d, proto.OpMemberRemove, proto.MemberArgs{Name: "hal", Project: projA})
	mustAsk[proto.PrincipalResult](d, proto.OpPrincipalDisable, proto.PrincipalArgs{Name: "hal"})
	mustAsk[proto.PrincipalResult](d, proto.OpPrincipalEnable, proto.PrincipalArgs{Name: "hal"})
	mustAsk[proto.PrincipalResult](d, proto.OpPrincipalSet, proto.PrincipalSetArgs{Name: "hal", DisplayName: new("Hal Example")})
	inv := mustAsk[proto.IdentityResult](d, proto.OpInviteAdd, proto.InviteAddArgs{Name: "hal", Provider: "google", Address: "hal.invited@example.com"})
	mustAsk[proto.IdentityResult](d, proto.OpInviteRemove, proto.IdentityArgs{ID: inv.ID})
	// A request that is refused writes no event, and so no line.
	if _, perr := ask[proto.PrincipalResult](d, proto.OpPrincipalDisable, proto.PrincipalArgs{Name: "nobody"}); perr == nil {
		t.Fatal("disabling a principal that does not exist succeeded")
	}
	// A change made beside the daemon, as `ariesd control init` makes
	// one, is in the stream after the reaper's next tick.
	m.project(t, projB, "erin=admin")
	before := len(auditLines(jsonLines(t, out.String())))
	m.tick(t.Context(), false)
	if after := len(auditLines(jsonLines(t, out.String()))); after <= before {
		t.Errorf("a tick wrote %d audit lines for the events written beside the daemon, want some", after-before)
	}
	// An archive and an activation, by the server again. dana's own
	// connection is to project A, so B is the one archived.
	mustAsk[proto.ProjectResult](d, proto.OpProjectArchive, proto.ProjectArgs{Project: projB})
	mustAsk[proto.ProjectResult](d, proto.OpProjectActivate, proto.ProjectArgs{Project: projB})
	m.tick(t.Context(), false) // nothing new: no line twice

	lines := auditLines(jsonLines(t, out.String()))
	var want []store.Event
	for _, e := range controlEvents(t, m, start) {
		if _, ok := logs.Audit(string(e.Op)); ok {
			want = append(want, e)
		}
	}
	if len(want) < 15 {
		t.Fatalf("the control store has %d events that change access: the test covers too little", len(want))
	}
	if len(lines) != len(want) {
		t.Fatalf("%d audit lines for %d events of the control store's log, want one each:\n%s", len(lines), len(want), out.String())
	}
	seen := map[string]bool{}
	for i, e := range want {
		l := lines[i]
		ev, _ := logs.Audit(string(e.Op))
		seen[string(e.Op)] = true
		at, _ := time.Parse(time.RFC3339Nano, l.str(logs.KeyAt))
		if l.str(logs.KeyEvent) != string(ev) || l[logs.KeySeq] != float64(e.Seq) || l.str(logs.KeyOp) != string(e.Op) ||
			l.str(logs.KeyTarget) != loggedTarget(e.Op, e.Target) || l.str(logs.KeyPrincipal) != loggedPerson(e.Actor.Principal) ||
			l.str(logs.KeySession) != loggedSession(e.Actor.Session) ||
			!at.Equal(e.At) || l.str("level") != "INFO" {
			t.Errorf("audit line %d = %v\nwant the event %+v", i, l, e)
		}
		// A line is no request's: it carries the event's seq, not an id
		// of whichever request happened to read the log.
		if l.str(logs.KeyReq) != "" {
			t.Errorf("audit line %d carries the request id %q", i, l.str(logs.KeyReq))
		}
	}
	for _, op := range []store.Op{store.OpProjectAdd, store.OpProjectActivate, store.OpProjectArchive, store.OpPrincipalAdd,
		store.OpPrincipalDisable, store.OpPrincipalEnable, store.OpKeyAdd, store.OpKeyRemove, store.OpMemberSet, store.OpMemberRemove,
		store.OpPrincipalSet, store.OpIdentityInvite, store.OpIdentityRemove, store.OpCoordinatorGrant, store.OpCoordinatorRevoke} {
		if !seen[string(op)] {
			t.Errorf("no audit line for %s: the test did not cover it", op)
		}
	}

	// What each kind of event's line says of its target.
	find := func(ev logs.Event, target string) jsonLine {
		t.Helper()
		// The newest: adding hal to the project made him a member first.
		for _, l := range slices.Backward(lines) {
			if l.str(logs.KeyEvent) == string(ev) && l.str(logs.KeyTarget) == target {
				return l
			}
		}
		t.Fatalf("no %s line for %s", ev, target)
		return nil
	}
	hal := loggedPerson("hal")
	for _, tc := range []struct {
		name   string
		ev     logs.Event
		target string
		want   map[string]string
	}{
		{"a principal added", logs.AuditPrincipalAdd, hal, map[string]string{"subject": hal, "project": "", "fingerprint": "", "role": ""}},
		{"a principal disabled", logs.AuditPrincipalDisable, hal, map[string]string{"subject": hal}},
		{"a key added", logs.AuditKeyAdd, fp, map[string]string{"subject": hal, "fingerprint": fp, "project": ""}},
		{"a key removed", logs.AuditKeyRemove, fp, map[string]string{"subject": hal, "fingerprint": fp}},
		{"a membership set", logs.AuditMemberSet, projA + "/" + hal, map[string]string{"subject": hal, "project": projA, "role": "admin"}},
		{"a membership removed", logs.AuditMemberRemove, projA + "/" + hal, map[string]string{"subject": hal, "project": projA, "role": ""}},
		{"a coordinator granted", logs.AuditCoordinatorGrant, projA + "/" + hal, map[string]string{"subject": hal, "project": projA}},
		{"a coordinator revoked", logs.AuditCoordinatorRevoke, projA + "/" + hal, map[string]string{"subject": hal, "project": projA}},
		{"a project archived", logs.AuditProjectArchive, projB, map[string]string{"subject": "", "project": projB}},
		{"a principal set", logs.AuditPrincipalSet, hal, map[string]string{"subject": hal, "project": ""}},
		{"an identity invited", logs.AuditIdentityInvite, hal, map[string]string{"subject": hal, "fingerprint": ""}},
		{"an identity removed", logs.AuditIdentityRemove, hal, map[string]string{"subject": hal}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := find(tc.ev, tc.target)
			for k, v := range tc.want {
				if l.str(k) != v {
					t.Errorf("%s = %q, want %q; line: %v", k, l.str(k), v, l)
				}
			}
		})
	}
	// Fingerprints, never keys: a key event's before and after hold the
	// key's text, and none of it reaches a line.
	b64 := strings.Fields(key)[1]
	if all := out.String(); strings.Contains(all, b64) || strings.Contains(all, "hal@example.com") {
		t.Errorf("the log holds a key's text or its comment:\n%s", all)
	}
	// Nor an invited address, or a display name: they are personal.
	if all := out.String(); strings.Contains(all, "hal.invited") || strings.Contains(all, "Hal Example") {
		t.Errorf("the log holds an invited address or a display name:\n%s", all)
	}
	// Nor a principal's name: the line carries the handle.
	for _, name := range []string{`"hal"`, `"dana"`, `"alice"`, `"erin"`} {
		if strings.Contains(out.String(), name) {
			t.Errorf("the log holds the principal name %s:\n%s", name, out.String())
		}
	}
}

// A trust rule's name is one an admin chose, and may be a person's, so
// the journal writes the rule's stand-in for it: on the audit lines of
// trust.add, .set and .remove and in signin.granted's trust_rule alike,
// never that person's handle. The control store's event log keeps the
// name, and seq finds the event (ar-xf5egwfn).
func TestAuditStreamTrustRules(t *testing.T) {
	t.Parallel()
	out := &syncBuffer{}
	w := newWorkloadWorldWith(t, Limits{}, nil, func(cfg *Config) {
		log, err := NewLogger(out, "debug", "json")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Logger = log
		BindJournalNamer(log, handle.KeyNamer(journalKey))
	})
	start, err := w.ctl.LastEventSeq(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	admin := mustDialTo(t, w.Server, dana, projA)
	// A rule named after a principal, alice, and one that is not.
	claims := map[string]string{"repository_owner_id": "111111111", "repository_id": "123456789", "environment": "release"}
	for _, name := range []string{"alice", "ci-example-release"} {
		mustAsk[proto.TrustResult](admin, proto.OpTrustAdd, proto.TrustAddArgs{Name: name, Principal: "ci-example",
			Provider: "github-actions", Claims: claims, TokenLifetime: "90m"})
		mustAsk[proto.TrustResult](admin, proto.OpTrustSet, proto.TrustSetArgs{Name: name, TokenLifetime: "60m"})
		mustAsk[proto.TrustResult](admin, proto.OpTrustRemove, proto.TrustArgs{Name: name})
	}
	// A sign-in by the rule ci-example-main, which the world made.
	j := newJob(t)
	if ans := w.post(t, j, exchangeForm(w.token(j, nil)), ""); ans.Status != http.StatusOK {
		t.Fatalf("exchange = %+v", ans)
	}

	lines := jsonLines(t, out.String())
	byseq := map[int64]jsonLine{}
	for _, l := range auditLines(lines) {
		if seq, ok := l[logs.KeySeq].(float64); ok {
			byseq[int64(seq)] = l
		}
	}
	var n int
	for _, e := range controlEvents(t, w.multi, start) {
		if !handle.TargetTrustRule(string(e.Op)) {
			continue
		}
		n++
		l, ok := byseq[e.Seq]
		if !ok {
			t.Errorf("no audit line has seq %d, the event %s of %s", e.Seq, e.Op, e.Target)
			continue
		}
		got := l.str(logs.KeyTarget)
		if got != loggedRule(e.Target) || !handle.ValidTrustRule(got) || got == loggedPerson(e.Target) {
			t.Errorf("%s of %s: target = %q, want the rule's stand-in %q", e.Op, e.Target, got, loggedRule(e.Target))
		}
		if l.str(logs.KeySubject) != loggedPerson("ci-example") {
			t.Errorf("%s of %s: subject = %q, want ci-example's handle", e.Op, e.Target, l.str(logs.KeySubject))
		}
	}
	if n != 6 {
		t.Fatalf("%d trust events in the control store's log, want 6: the test covers too little", n)
	}
	var granted jsonLine
	for _, l := range lines {
		if l.str(logs.KeyEvent) == string(logs.SignInGranted) {
			granted = l
		}
	}
	if got := granted.str(logs.KeyTrustRule); got != loggedRule("ci-example-main") {
		t.Errorf("signin.granted's trust_rule = %q, want the rule's stand-in %q; line: %v", got, loggedRule("ci-example-main"), granted)
	}
	all := out.String()
	// alice is a member of project A too, so her handle is on lines of
	// her own; the rule's lines are held to the rule's stand-in above.
	for _, name := range []string{`"alice"`, "ci-example-release", "ci-example-main"} {
		if strings.Contains(all, name) {
			t.Errorf("the log holds %s:\n%s", name, all)
		}
	}
}

// audit_log: false writes no audit line, and changes nothing else.
func TestAuditStreamOff(t *testing.T) {
	t.Parallel()
	m := newMulti(t, Limits{}, nil)
	m.cfg.NoAudit = true
	out := jsonLogged(t, m)
	m.project(t, projA, "alice=admin")
	m.refresh(t.Context())
	d := mustDialTo(t, m.Server, dana, projA)
	mustAsk[proto.PrincipalAddResult](d, proto.OpPrincipalAdd, proto.PrincipalAddArgs{Name: "hal", Project: projA})
	m.tick(t.Context(), false)
	if got := auditLines(jsonLines(t, out.String())); len(got) != 0 {
		t.Errorf("%d audit lines with the audit log off: %v", len(got), got)
	}
	if evs := controlEvents(t, m, 0); len(evs) == 0 {
		t.Error("the control store's log is empty: it is the record whatever the setting")
	}
}
