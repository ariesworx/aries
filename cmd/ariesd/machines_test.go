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
