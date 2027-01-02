package main

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/handle"
	"github.com/ariesworx/aries/internal/server"
)

// An admin command that migrates a schema (import-bd, export-bd, control
// init) makes of its stored machines what the daemon would: it reads the
// key the daemon made, and refuses, with the fix, when under hash there
// is none. It never makes the key.
func TestAdminMachines(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	key := make([]byte, handle.KeyBytes)
	for i := range key {
		key[i] = byte(i)
	}
	keyed := filepath.Join(dir, "principals.key")
	if err := os.WriteFile(keyed, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "none", "principals.key")
	settings := func(mode, path string) server.Settings {
		var s server.Settings
		s.RecordMachine, s.Telemetry.PrincipalsKey = mode, path
		return s
	}
	want := handle.New(key, handle.Machine, "alices-macbook").String()
	for _, tc := range []struct {
		name, mode, path, want, err string
	}{
		{"hash with the key", server.RecordMachineHash, keyed, want, ""},
		{"hash with no key", server.RecordMachineHash, missing, "", "there is no key file at " + missing},
		{"name with no key", server.RecordMachineName, missing, "alices-macbook", ""},
		{"off with no key", server.RecordMachineOff, missing, server.MachineUnrecorded, ""},
	} {
		got, err := adminMachines(settings(tc.mode, tc.path))("alices-macbook")
		if got != tc.want || (tc.err == "") != (err == nil) || (err != nil && (!strings.Contains(err.Error(), tc.err) || !strings.Contains(err.Error(), "fix: "))) {
			t.Errorf("%s: = %q, %v; want %q and an error containing %q with a fix", tc.name, got, err, tc.want, tc.err)
		}
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("the key was made at %s: %v", missing, err)
	}
}

// An operator's command on the server (control init, invite, new-epoch,
// import-bd) records the server's host by its stand-in when it can read
// the key, and as unknown, never the name, when it cannot.
func TestOperatorMachine(t *testing.T) {
	t.Parallel()
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "server"
	}
	dir := t.TempDir()
	key := make([]byte, handle.KeyBytes)
	for i := range key {
		key[i] = byte(i + 2)
	}
	keyed := filepath.Join(dir, "principals.key")
	if err := os.WriteFile(keyed, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, want string
	}{
		{"readable key", keyed, handle.New(key, handle.Machine, host).String()},
		{"no key", filepath.Join(dir, "none", "principals.key"), server.MachineUnrecorded},
	} {
		var s server.Settings
		s.RecordMachine, s.Telemetry.PrincipalsKey = server.RecordMachineHash, tc.path
		if got := operatorMachine(s); got != tc.want {
			t.Errorf("%s: operatorMachine = %q; want %q", tc.name, got, tc.want)
		}
	}
}

// An admin command reads the key only when it hashes a machine, not when
// it opens a store: a read-only open (upgrade --check, export-bd) never
// migrates, and the profile it runs under need not see the key for it
// (p5-machine run 53237545026).
func TestAdminMachinesReadsTheKeyWhenHashing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "principals.key")
	var s server.Settings
	s.RecordMachine, s.Telemetry.PrincipalsKey = server.RecordMachineHash, path
	machines := adminMachines(s) // no key yet: an eager read would find none

	key := make([]byte, handle.KeyBytes)
	for i := range key {
		key[i] = byte(i + 1)
	}
	if err := os.WriteFile(path, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := handle.New(key, handle.Machine, "alices-macbook").String()
	if got, err := machines("alices-macbook"); got != want || err != nil {
		t.Errorf("machines(%q) = %q, %v; want %q: the key was read before the first machine was hashed", "alices-macbook", got, err, want)
	}

	// The key read at the first hash is kept: a recorder reads it once.
	other := make([]byte, handle.KeyBytes)
	if err := os.WriteFile(path, []byte(hex.EncodeToString(other)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := machines("alices-macbook"); got != want || err != nil {
		t.Errorf("machines(%q) after the key changed = %q, %v; want %q: the key was read again", "alices-macbook", got, err, want)
	}
}
