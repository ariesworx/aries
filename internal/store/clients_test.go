package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// A session's row records what its client said at the handshake: its
// version and protocol. A touch that says neither keeps what is known,
// and one that changes either writes at once, as a new harness does.
func TestTouchSessionRecordsTheClient(t *testing.T) {
	t.Parallel()
	s, clk := clockStore(t)
	ctx := t.Context()
	read := func() (string, int, int64) {
		t.Helper()
		var v string
		var p int
		var rev int64
		if err := s.r.QueryRowContext(ctx, `SELECT client_version, proto, rev FROM agents WHERE principal = $1 AND session = $2`,
			alice.Principal, alice.Session).Scan(&v, &p, &rev); err != nil {
			t.Fatal(err)
		}
		return v, p, rev
	}
	steps := []struct {
		name    string
		advance time.Duration
		c       Client
		version string
		proto   int
		rev     int64
	}{
		{"first touch", 0, Client{Harness: "claude-code", Version: "v0.10.0", Proto: 12}, "v0.10.0", 12, 1},
		{"the same within a minute writes nothing", time.Second, Client{Version: "v0.10.0", Proto: 12}, "v0.10.0", 12, 1},
		{"saying nothing keeps them", time.Second, Client{}, "v0.10.0", 12, 1},
		{"a new protocol writes at once", time.Second, Client{Version: "v0.11.0", Proto: 13}, "v0.11.0", 13, 2},
		{"a new version alone writes at once", time.Second, Client{Version: "v0.11.1", Proto: 13}, "v0.11.1", 13, 3},
	}
	for _, st := range steps {
		clk.add(st.advance)
		if err := s.TouchSession(ctx, alice, st.c); err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if v, p, rev := read(); v != st.version || p != st.proto || rev != st.rev {
			t.Errorf("%s: version %q, protocol %d, rev %d; want %q, %d, %d", st.name, v, p, rev, st.version, st.proto, st.rev)
		}
	}
	for _, c := range []Client{{Version: "v1 0"}, {Version: "v1\x1b"}, {Version: strings.Repeat("v", 65)}, {Proto: -1}} {
		if err := s.TouchSession(ctx, alice, c); !errors.Is(err, ErrInvalid) {
			t.Errorf("TouchSession(%+v) = %v, want ErrInvalid", c, err)
		}
	}
}

func TestClientsMigration(t *testing.T) {
	t.Parallel()
	names, err := Migrations(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) < ClientsMigration || names[ClientsMigration-1] != "0005_agent_clients" {
		t.Errorf("project migration %d is not 0005_agent_clients: %v", ClientsMigration, names)
	}
}

func TestValidClientVersion(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{
		"": true, "v0.10.0": true, "v0.11.0-rc.1+abc": true, "dev": true, "0.1_2": true,
		"(devel)": false, "v 1": false, "v1\n": false, strings.Repeat("1", 64): true, strings.Repeat("1", 65): false,
	} {
		if got := ValidClientVersion(v); got != want {
			t.Errorf("ValidClientVersion(%q) = %v, want %v", v, got, want)
		}
	}
}

// ClientsOutside names the sessions seen within the window whose
// protocol a release accepting lo to hi would refuse, a principal's
// sessions of one client together, and counts those seen that never
// said. The window ends at the latest session seen in the schema, a
// time the store wrote, not at this machine's clock.
func TestClientsOutside(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	clk := &clock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	s := openStore(t, dsn, Options{Now: clk.now})
	ctx := t.Context()
	touch := func(principal, session string, c Client) {
		t.Helper()
		if err := s.TouchSession(ctx, Actor{Principal: principal, Session: session, Machine: "m"}, c); err != nil {
			t.Fatal(err)
		}
	}
	old := Client{Version: "v0.8.0", Proto: 11}
	touch("carol", "s-c1", old) // ten days before the latest: out of a week's window
	clk.add(8 * 24 * time.Hour)
	touch("bob", "s-b1", old)
	touch("bob", "s-b2", old)
	touch("dave", "s-d1", Client{}) // recorded before ariesd kept protocols
	clk.add(time.Hour)
	touch("bob", "s-b3", Client{Version: "v0.10.0", Proto: 12})
	touch("alice", "s-a1", Client{Version: "v0.7.0", Proto: 10})
	touch("erin", "s-e1", Client{Version: "v0.12.0", Proto: 14})
	clk.add(2 * 24 * time.Hour)
	touch("alice", "s-a2", Client{Version: "v0.11.0", Proto: 13})
	latest := clk.now()

	db := testDB(t, dsn)
	d, err := ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	week := 7 * 24 * time.Hour
	got, err := db.ClientsOutside(ctx, d.Schema, 12, 13, week, 10)
	if err != nil {
		t.Fatal(err)
	}
	seenB := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	want := []ClientsSeen{
		{Principal: "alice", Version: "v0.7.0", Proto: 10, Sessions: 1, LastSeen: seenB.Add(time.Hour)},
		{Principal: "bob", Version: "v0.8.0", Proto: 11, Sessions: 2, LastSeen: seenB},
		{Principal: "erin", Version: "v0.12.0", Proto: 14, Sessions: 1, LastSeen: seenB.Add(time.Hour)},
	}
	if !slices.Equal(got.Outside, want) || got.More != 0 || got.Unknown != 1 || !got.Latest.Equal(latest) {
		t.Errorf("ClientsOutside = %+v\nwant outside %+v, none more, one unknown, latest %s", got, want, latest)
	}
	if got, err := db.ClientsOutside(ctx, d.Schema, 10, 14, week, 10); err != nil || len(got.Outside) != 0 {
		t.Errorf("ClientsOutside(10 to 14) = %+v, %v; want none", got, err)
	}
	// A month reaches carol's session too.
	got, err = db.ClientsOutside(ctx, d.Schema, 12, 13, 30*24*time.Hour, 10)
	if err != nil || len(got.Outside) != 4 || got.Outside[2].Principal != "carol" {
		t.Errorf("ClientsOutside(30d) = %+v, %v; want alice, bob, carol and erin", got, err)
	}
	// Past the limit, the rest are counted.
	got, err = db.ClientsOutside(ctx, d.Schema, 12, 13, week, 2)
	if err != nil || !slices.Equal(got.Outside, want[:2]) || got.More != 1 {
		t.Errorf("ClientsOutside(limit 2) = %+v, %v; want alice and bob, and 1 more", got, err)
	}
	for _, tc := range []struct {
		window time.Duration
		limit  int
	}{{0, 10}, {-time.Hour, 10}, {week, 0}} {
		if _, err := db.ClientsOutside(ctx, d.Schema, 12, 13, tc.window, tc.limit); !errors.Is(err, ErrInvalid) {
			t.Errorf("ClientsOutside(window %s, limit %d) = %v, want ErrInvalid", tc.window, tc.limit, err)
		}
	}
	// A schema the store has not migrated to record clients says so,
	// whether it is at the migration before or was never opened, and
	// is not queried.
	older := newDSN(t)
	prev := openStore(t, older, Options{})
	if _, err := prev.w.ExecContext(ctx, `ALTER TABLE agents DROP COLUMN client_version, DROP COLUMN proto`); err != nil {
		t.Fatal(err)
	}
	if _, err := prev.w.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= $1`, ClientsMigration); err != nil {
		t.Fatal(err)
	}
	do, err := ParseDSN(older)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := testDB(t, older).ClientsOutside(ctx, do.Schema, 12, 13, week, 10); err != nil || !got.NotRecorded || len(got.Outside) != 0 {
		t.Errorf("ClientsOutside on a schema at migration %d = %+v, %v; want not recorded", ClientsMigration-1, got, err)
	}
	if got, err := db.ClientsOutside(ctx, "never_opened", 12, 13, week, 10); err != nil || !got.NotRecorded {
		t.Errorf("ClientsOutside on a schema never opened = %+v, %v; want not recorded", got, err)
	}
	// A schema no session has reached reports nothing.
	empty := newDSN(t)
	openStore(t, empty, Options{})
	de, err := ParseDSN(empty)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := testDB(t, empty).ClientsOutside(ctx, de.Schema, 12, 13, week, 10); err != nil || len(got.Outside) != 0 ||
		got.Unknown != 0 || !got.Latest.IsZero() {
		t.Errorf("ClientsOutside on a schema with no sessions = %+v, %v; want nothing", got, err)
	}
}
