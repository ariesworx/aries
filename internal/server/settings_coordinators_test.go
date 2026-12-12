package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// coordinators: is a server of one project's list of the role
// @coordinators; a server of many keeps the grants in its control store.
func TestSettingsCoordinators(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, tc := range []struct {
		name, body string
		want       []string
		err        string
	}{
		{name: "none", body: ""},
		{name: "a list", body: "coordinators: [alice, worker-1]\n", want: []string{"alice", "worker-1"}},
		{name: "not a principal name", body: "coordinators: [\"Alice Example\"]\n", err: "is not a principal name, or is reserved for the server; fix: "},
		{name: "a reserved name", body: "coordinators: [ariesd]\n", err: "is not a principal name, or is reserved for the server; fix: "},
		{name: "a server of many projects", body: "dsn: postgres:///aries?search_path=project_one\ncontrol_schema: control\ncoordinators: [alice]\n",
			err: "coordinators: is for a server of one project; fix: remove it, and grant the role with `aries admin coordinator grant NAME`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			if !slices.Equal(s.Coordinators, tc.want) {
				t.Errorf("ResolveSettings(%q).Coordinators = %v, want %v", tc.body, s.Coordinators, tc.want)
			}
		})
	}
}
