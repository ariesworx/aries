package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

// readClients reads a real project's registry, as the locked-down role
// ariesd connects as, beside the store that wrote it.
func TestReadClientsRealDatabase(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	st, err := store.Open(t.Context(), dsn, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, s := range []struct {
		who, session string
		c            store.Client
	}{
		{"alice", "s-a", store.Client{Version: "v0.10.0", Proto: 12}},
		{"bob", "s-b", store.Client{Version: "v0.8.0", Proto: 11}},
		{"carol", "s-c", store.Client{}},
	} {
		if err := st.TouchSession(t.Context(), store.Actor{Principal: s.who, Session: s.session, Machine: "m"}, s.c); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(t.TempDir(), "ariesd.yaml")
	if err := os.WriteFile(cfg, []byte("project: "+upgradeProject+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := adminEnv{getenv: func(k string) string {
		if k == server.EnvDSN {
			return dsn
		}
		return ""
	}}
	got, err := readClients(t.Context(), env, server.Settings{}, cfg, protoRange{12, 13}, defaultClientsSince)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].label != "project "+upgradeProject || len(got[0].report.Outside) != 1 ||
		got[0].report.Outside[0].Principal != "bob" || got[0].report.Outside[0].Proto != 11 || got[0].report.Unknown != 1 {
		t.Errorf("readClients = %+v, want bob's protocol 11 refused and carol's unknown", got)
	}
}

func TestProtocolsCommand(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := protocolsCmd(adminEnv{stdout: &out}, nil); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("protocols %d %d\n", proto.ProtoMin, proto.ProtoMax); out.String() != want {
		t.Errorf("ariesd protocols printed %q, want %q", out.String(), want)
	}
	got, err := parseProtocols(out.Bytes())
	if err != nil || got != (protoRange{proto.ProtoMin, proto.ProtoMax}) {
		t.Errorf("parseProtocols(%q) = %+v, %v", out.String(), got, err)
	}
	var ue usageError
	if err := protocolsCmd(adminEnv{stdout: &out}, []string{"x"}); !errors.As(err, &ue) {
		t.Errorf("protocols x = %v, want a usage error", err)
	}
	for _, bad := range []string{"", "protocols 12\n", "protocols 13 12\n", "protocols 0 1\n", "protocols a b\n",
		"protocols 12 13\nprotocols 12 13\n", "proto 12 13\n", "protocols 12 13 14\n", "protocols +12 13\n", "protocols 12 +13\n"} {
		if r, err := parseProtocols([]byte(bad)); err == nil {
			t.Errorf("parseProtocols(%q) = %+v, want an error", bad, r)
		}
	}
}

// upgrade --check asks the staged release which protocols it accepts,
// and names the sessions each project's registry saw in the window that
// it would refuse: a principal's sessions of one client on a line.
func TestUpgradeCheckListsClientsRefused(t *testing.T) {
	t.Parallel()
	seen := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var asked struct {
		path   string
		r      protoRange
		window time.Duration
	}
	newCheck := func(t *testing.T) *upgradeRig {
		t.Helper()
		r := newRig(t, "v0.2.0", "v0.3.0", "")
		r.d.euid = func() int { return 0 }
		r.d.protocols = func(_ context.Context, path string) (protoRange, error) {
			asked.path = path
			return protoRange{12, 13}, nil
		}
		r.d.clients = func(_ context.Context, _ adminEnv, _ server.Settings, _ string, pr protoRange, window time.Duration) ([]clientsAt, error) {
			asked.r, asked.window = pr, window
			return []clientsAt{
				{label: "project web", report: store.ClientReport{Outside: []store.ClientsSeen{
					{Principal: "alice", Version: "v0.7.0", Proto: 10, Sessions: 1, LastSeen: seen.Add(time.Hour)},
					{Principal: "bob", Version: "", Proto: 11, Sessions: 2, LastSeen: seen},
					{Principal: "erin", Version: "v0.4.0", Proto: 14, Sessions: 1, LastSeen: seen},
				}, More: 3, Unknown: 4}},
				{label: "project api"},
				{label: "project docs", report: store.ClientReport{Unknown: 1}},
				{label: "project old", report: store.ClientReport{NotRecorded: true}},
				{label: "project lost", err: errors.New("schema project_lost: connection reset")},
			}, nil
		}
		return r
	}

	r := newCheck(t)
	out, err := r.run(t, "--check")
	if err != nil {
		t.Fatal(err)
	}
	want := "ariesd v0.2.0, latest v0.3.0: run ariesd upgrade\n" +
		"migrations: none to run, so upgrade takes no dump\n" +
		"clients: v0.3.0 accepts protocols 12 to 13, and would refuse these clients, seen in the 7d up to each project's latest session:\n" +
		"  project web: alice, aries v0.7.0 (protocol 10), 1 session, last seen 2026-12-09 13:00 UTC; older: aries upgrade\n" +
		"  project web: bob, aries of unknown version (protocol 11), 2 sessions, last seen 2026-12-09 12:00 UTC; older: aries upgrade\n" +
		"  project web: erin, aries v0.4.0 (protocol 14), 1 session, last seen 2026-12-09 12:00 UTC; newer than v0.3.0\n" +
		"  project web: 3 more principals or versions\n" +
		"  project web: 4 sessions of unknown protocol, seen before ariesd recorded it\n" +
		"  project docs: 1 session of unknown protocol, seen before ariesd recorded it\n" +
		"  project old: not recorded: its schema has not run migration 0005, which records clients\n" +
		"  project lost: not checked: schema project_lost: connection reset\n"
	if out != want {
		t.Errorf("stdout\n%s\nwant\n%s", out, want)
	}
	if asked.r != (protoRange{12, 13}) || asked.window != 7*24*time.Hour || !strings.Contains(asked.path, ".new-") {
		t.Errorf("asked the staged release %q, then for %+v over %s; want the staged binary, 12 to 13, over 7d", asked.path, asked.r, asked.window)
	}
	if r.exeHolds(t) != "v0.2.0" {
		t.Error("--check changed something")
	}
	assertOnlyExe(t, r)

	// --since widens the window.
	if _, err := r.run(t, "--check", "--since", "30d"); err != nil || asked.window != 30*24*time.Hour {
		t.Errorf("--since 30d: window %s, %v", asked.window, err)
	}

	// None refused.
	r.d.clients = func(context.Context, adminEnv, server.Settings, string, protoRange, time.Duration) ([]clientsAt, error) {
		return []clientsAt{{label: "project web"}}, nil
	}
	if out, err := r.run(t, "--check"); err != nil ||
		!strings.HasSuffix(out, "clients: v0.3.0 accepts protocols 12 to 13, and would refuse none of the clients seen in the 7d up to each project's latest session\n") {
		t.Errorf("none refused: %q, %v", out, err)
	}

	// None refused among the projects read, beside one not read: the
	// line does not claim the whole server.
	r.d.clients = func(context.Context, adminEnv, server.Settings, string, protoRange, time.Duration) ([]clientsAt, error) {
		return []clientsAt{{label: "project web"}, {label: "project old", report: store.ClientReport{NotRecorded: true}},
			{label: "project lost", err: errors.New("connection reset")}}, nil
	}
	if out, err := r.run(t, "--check"); err != nil || !strings.HasSuffix(out,
		"clients: v0.3.0 accepts protocols 12 to 13, and would refuse none of the clients it could read, seen in the 7d up to each project's latest session:\n"+
			"  project old: not recorded: its schema has not run migration 0005, which records clients\n"+
			"  project lost: not checked: connection reset\n") {
		t.Errorf("none refused, some unread: %q, %v", out, err)
	}

	// A release that cannot say, and a registry that cannot be read.
	r.d.protocols = func(context.Context, string) (protoRange, error) { return protoRange{}, errors.New("exit status 2") }
	if out, err := r.run(t, "--check"); err != nil ||
		!strings.HasSuffix(out, "clients: not checked: v0.3.0 cannot say which protocols it accepts (exit status 2)\n") {
		t.Errorf("release cannot say: %q, %v", out, err)
	}
	r = newCheck(t)
	r.d.clients = func(context.Context, adminEnv, server.Settings, string, protoRange, time.Duration) ([]clientsAt, error) {
		return nil, errors.New("connection refused")
	}
	if out, err := r.run(t, "--check"); err != nil || !strings.HasSuffix(out, "clients: not checked: connection refused\n") {
		t.Errorf("registry unread: %q, %v", out, err)
	}

	// Up to date: nothing to compare.
	r = newCheck(t)
	r.d.current = "v0.3.0"
	if out, err := r.run(t, "--check"); err != nil || strings.Contains(out, "clients:") {
		t.Errorf("up to date: %q, %v; want no clients line", out, err)
	}

	for _, args := range [][]string{{"--since", "7d"}, {"--check", "--since", "soon"}, {"--check", "--since", "0s"}, {"--rollback", "--since", "1d"}} {
		var ue usageError
		if _, err := newCheck(t).run(t, args...); !errors.As(err, &ue) {
			t.Errorf("%v: %v, want a usage error", args, err)
		}
	}
}
