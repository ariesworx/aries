package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// record_machine: says what an event stores for the client's machine
// (design §17.7, exit criterion I4): hash by default.
func TestResolveSettingsRecordMachine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		body string
		want string
		err  string
	}{
		{name: "none: hash", body: "", want: RecordMachineHash},
		{name: "name", body: "record_machine: name\n", want: RecordMachineName},
		{name: "hash", body: "record_machine: hash\n", want: RecordMachineHash},
		{name: "off", body: "record_machine: off\n", want: RecordMachineOff},
		{name: "not a mode", body: "record_machine: plain\n", err: `record_machine: "plain" is not name, hash or off; fix: `},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-")+".yaml")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := ResolveSettings(Settings{}, path, func(string) string { return "" })
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("ResolveSettings(%q) = %v, want an error containing %q", tc.body, err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveSettings(%q) = %v", tc.body, err)
			}
			if s.RecordMachine != tc.want {
				t.Errorf("ResolveSettings(%q).RecordMachine = %q, want %q", tc.body, s.RecordMachine, tc.want)
			}
		})
	}
}
