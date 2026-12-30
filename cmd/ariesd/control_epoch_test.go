package main

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/store"
)

// epochOf reads the log's epoch of the project at dsn, beside whatever
// else has it open.
func epochOf(t *testing.T, dsn string) string {
	t.Helper()
	st, err := store.Open(t.Context(), dsn, store.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	e, err := st.LogEpoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// A server of one project: new-epoch renews its schema's epoch, and is
// refused while the daemon writes it.
func TestControlNewEpochOneProject(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	// The daemon makes the schema; while it serves, new-epoch is refused.
	daemon, err := store.Open(t.Context(), dsn, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	before := epochOf(t, dsn)
	got := admin(t, dsn, "", controlNewEpoch)
	if got.err == nil || !strings.Contains(got.err.Error(), "fix: stop ariesd") {
		t.Fatalf("new-epoch beside the daemon = %+v, want it refused with a fix that says to stop ariesd", got)
	}
	if err := daemon.Close(); err != nil {
		t.Fatal(err)
	}
	if e := epochOf(t, dsn); e != before {
		t.Fatalf("a refused new-epoch changed the epoch from %s to %s", before, e)
	}

	got = admin(t, dsn, "", controlNewEpoch)
	if got.err != nil {
		t.Fatalf("new-epoch: %v\n%s", got.err, got.stderr)
	}
	after := epochOf(t, dsn)
	if after == before {
		t.Fatalf("new-epoch left the epoch at %s", before)
	}
	if want := "new epoch " + after + " (was " + before + ")\n"; got.stdout != want {
		t.Errorf("stdout = %q, want %q", got.stdout, want)
	}
	if p := admin(t, dsn, "", controlNewEpoch, "--project", adopted); p.err == nil || !strings.Contains(p.err.Error(), "no control_schema") {
		t.Errorf("--project on a server of one = %+v, want a usage error", p)
	}
	if extra := admin(t, dsn, "", controlNewEpoch, "now"); extra.err == nil {
		t.Errorf("new-epoch with an argument = %+v, want a usage error", extra)
	}
}

// A server of many projects: new-epoch renews every project's epoch, or
// the one --project names.
func TestControlNewEpochManyProjects(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	initSite(t, s)
	// An archived project, whose restored log is renewed as an active
	// one's: a restore of the whole database brings both back.
	c := s.control(t)
	dana := store.Actor{Principal: "dana", Session: "s", Machine: "m"}
	const shelved = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	if _, err := c.AddProject(t.Context(), dana, store.NewProject{ID: shelved, Name: "shelved", Prefix: "sh", Account: "internal", Schema: "aries_shelved"}); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSchema(t.Context(), dana, shelved); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ArchiveProject(t.Context(), dana, shelved); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	shelvedDSN, err := store.SchemaDSN(s.dsn, "aries_shelved")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := store.Open(t.Context(), shelvedDSN, store.Options{Prefix: "sh"}); err != nil { // made as a daemon makes it
		t.Fatal(err)
	} else if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	before, shelvedBefore := epochOf(t, s.dsn), epochOf(t, shelvedDSN)
	got := s.run(t, "", controlCmd, "new-epoch")
	if got.err != nil {
		t.Fatalf("new-epoch: %v\n%s", got.err, got.stderr)
	}
	after, shelvedAfter := epochOf(t, s.dsn), epochOf(t, shelvedDSN)
	if after == before || shelvedAfter == shelvedBefore {
		t.Fatalf("new-epoch left an epoch: %s to %s, and the archived %s to %s", before, after, shelvedBefore, shelvedAfter)
	}
	if want := "project " + adopted + ": new epoch " + after + " (was " + before + ")\n" +
		"project " + shelved + ": new epoch " + shelvedAfter + " (was " + shelvedBefore + ")\n"; got.stdout != want {
		t.Errorf("stdout = %q, want %q", got.stdout, want)
	}
	one := s.run(t, "", controlCmd, "new-epoch", "--project", adopted)
	if one.err != nil || epochOf(t, s.dsn) == after {
		t.Errorf("new-epoch --project = %+v, want the project's epoch renewed again", one)
	}
	const other = "00000000-0000-4000-8000-000000000099"
	if bad := s.run(t, "", controlCmd, "new-epoch", "--project", other); bad.err == nil || !strings.Contains(bad.err.Error(), "is not one of this server's") {
		t.Errorf("new-epoch --project of another server's = %+v, want it refused", bad)
	}
}
