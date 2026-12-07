package e2e

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// `aries list` nests children under their parents through a real
// server; a filter that leaves a parent out names it on the child; and
// --flat and --json keep one row per issue.
func TestListNests(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice := w.newUser("alice", "")
	epic := strings.TrimSpace(alice.ok("create", "The board", "-t", "epic"))
	feature := strings.TrimSpace(alice.ok("create", "Draw it", "-t", "feature", "--parent", epic))
	leaf := strings.TrimSpace(alice.ok("create", "One frame", "--parent", feature))
	other := strings.TrimSpace(alice.ok("create", "Elsewhere"))

	rows := func(args ...string) []string {
		t.Helper()
		return strings.Split(strings.TrimSuffix(alice.ok(append([]string{"list"}, args...)...), "\n"), "\n")
	}
	check := func(name string, got []string, want [][2]string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %d rows, want %d:\n%s", name, len(got), len(want), strings.Join(got, "\n"))
		}
		for i, w := range want {
			if !strings.HasPrefix(got[i], w[0]+" ") || !strings.Contains(got[i], w[1]) {
				t.Errorf("%s: row %d is %q, want it to start %q and hold %q", name, i, got[i], w[0], w[1])
			}
		}
	}
	check("list", rows(), [][2]string{
		{epic, "[epic] The board"},
		{"  " + feature, "[feature] Draw it"},
		{"    " + leaf, "  One frame"},
		{other, "  Elsewhere"},
	})
	check("list -t task", rows("-t", "task"), [][2]string{
		{leaf, "One frame (parent " + feature + ")"},
		{other, "Elsewhere"},
	})
	check("list --parent", rows("--parent", epic), [][2]string{
		{feature, "[feature] Draw it (parent " + epic + ")"},
	})
	flat := rows("--flat")
	check("list --flat", flat, [][2]string{{epic, "The board"}, {feature, "Draw it"}, {leaf, "One frame"}, {other, "Elsewhere"}})
	if s := strings.Join(flat, "\n"); strings.Contains(s, "[") || strings.Contains(s, "(parent") {
		t.Errorf("list --flat marks or notes:\n%s", s)
	}

	l := decode[proto.ListResult](t, alice.ok("list", "--json"))
	want := map[string][2]string{epic: {"epic", ""}, feature: {"feature", epic}, leaf: {"task", feature}, other: {"task", ""}}
	if len(l.Issues) != len(want) {
		t.Fatalf("list --json: %+v", l.Issues)
	}
	for _, sm := range l.Issues {
		if got := [2]string{sm.Type, sm.Parent}; got != want[sm.ID] {
			t.Errorf("list --json: %s has type and parent %q, want %q", sm.ID, got, want[sm.ID])
		}
	}
}
