package server

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/store"
)

// kinds: names each principal's kind on a server of one project, and
// is refused where it would mean nothing or something unsafe.
func TestResolveSettingsKinds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		body string
		want map[string]store.PrincipalKind
		err  string
	}{
		{name: "none: no kinds", body: ""},
		{name: "each kind", body: "kinds:\n  alice: person\n  worker: agent\n  ci-bot: service\n",
			want: map[string]store.PrincipalKind{"alice": store.KindPerson, "worker": store.KindAgent, "ci-bot": store.KindService}},
		{name: "not a kind", body: "kinds:\n  alice: human\n", err: `kind "human" of alice is not person, agent or service; fix: `},
		{name: "an empty kind", body: "kinds:\n  alice: \"\"\n", err: "is not person, agent or service; fix: "},
		{name: "not a principal name", body: "kinds:\n  \"Alice Example\": person\n", err: "is not a principal name, or is reserved for the server; fix: "},
		{name: "a reserved name", body: "kinds:\n  ariesd: person\n", err: "is not a principal name, or is reserved for the server; fix: "},
		{name: "a server of many projects", body: "dsn: postgres:///aries?search_path=project_one\ncontrol_schema: control\nkinds:\n  alice: person\n",
			err: "kinds: is for a server of one project; fix: remove it, and set each principal's kind with `aries admin principal set NAME --kind KIND`"},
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
			if got := s.PrincipalKinds(); !maps.Equal(got, tc.want) {
				t.Errorf("ResolveSettings(%q).PrincipalKinds() = %v, want %v", tc.body, got, tc.want)
			}
		})
	}
}
