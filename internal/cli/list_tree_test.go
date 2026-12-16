package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// list nests each child under its parent, keeping the server's order
// within each level, marks every type but task, and names the parent of
// a child whose parent the page does not hold.
func TestPrintListTree(t *testing.T) {
	t.Parallel()
	due := time.Date(2026, 10, 20, 17, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		issues []proto.Summary
		want   []string
	}{
		{
			name: "no parents",
			issues: []proto.Summary{
				{ID: "ar-a1", Priority: 2, Status: "open", Type: "task", Title: "plain"},
				{ID: "ar-a2", Priority: 1, Status: "open", Type: "bug", Title: "broken", Due: &due},
			},
			want: []string{
				"ar-a1  P2  open  plain",
				"ar-a2  P1  open  [bug] broken  due 2026-10-20 17:00 UTC",
			},
		},
		{
			name: "children under their parent, in order",
			issues: []proto.Summary{
				{ID: "ar-e1", Priority: 2, Status: "open", Type: "epic", Title: "The board"},
				{ID: "ar-x1", Priority: 1, Status: "open", Type: "task", Title: "Elsewhere"},
				{ID: "ar-g1", Priority: 2, Status: "open", Type: "gate", Title: "Approve ar-e1", Parent: "ar-e1"},
				{ID: "ar-c1", Priority: 2, Status: "in_progress", Type: "task", Title: "Draw it", Parent: "ar-e1"},
			},
			want: []string{
				"ar-e1    P2  open         [epic] The board",
				"  ar-g1  P2  open         [gate] Approve ar-e1",
				"  ar-c1  P2  in_progress  Draw it",
				"ar-x1    P1  open         Elsewhere",
			},
		},
		{
			name: "more than one level",
			issues: []proto.Summary{
				{ID: "ar-e1", Priority: 1, Status: "open", Type: "epic", Title: "Epic"},
				{ID: "ar-f1", Priority: 2, Status: "open", Type: "feature", Title: "Feature", Parent: "ar-e1"},
				{ID: "ar-t1", Priority: 2, Status: "open", Type: "task", Title: "Leaf", Parent: "ar-f1"},
				{ID: "ar-f2", Priority: 3, Status: "open", Type: "feature", Title: "Second", Parent: "ar-e1"},
				{ID: "ar-t2", Priority: 2, Status: "open", Type: "task", Title: "Deep", Parent: "ar-t1"},
			},
			want: []string{
				"ar-e1        P1  open  [epic] Epic",
				"  ar-f1      P2  open  [feature] Feature",
				"    ar-t1    P2  open  Leaf",
				"      ar-t2  P2  open  Deep",
				"  ar-f2      P3  open  [feature] Second",
			},
		},
		{
			// The counts are the server's, closed children included,
			// whether or not the children are on the page.
			name: "children's counts",
			issues: []proto.Summary{
				{ID: "ar-e1", Priority: 2, Status: "open", Type: "epic", Title: "Epic", OpenChildren: 3, TotalChildren: 5},
				{ID: "ar-t1", Priority: 2, Status: "open", Type: "task", Title: "Task", Parent: "ar-e1", OpenChildren: 1, TotalChildren: 1},
				{ID: "ar-f1", Priority: 2, Status: "open", Type: "feature", Title: "All done", TotalChildren: 2},
			},
			want: []string{
				"ar-e1    P2  open  [epic 3/5 open] Epic",
				"  ar-t1  P2  open  [1/1 open] Task",
				"ar-f1    P2  open  [feature 0/2 open] All done",
			},
		},
		{
			name: "a child before its parent",
			issues: []proto.Summary{
				{ID: "ar-c1", Priority: 2, Status: "open", Type: "task", Title: "Moved under", Parent: "ar-e1"},
				{ID: "ar-e1", Priority: 2, Status: "open", Type: "epic", Title: "Later epic"},
			},
			want: []string{
				"ar-e1    P2  open  [epic] Later epic",
				"  ar-c1  P2  open  Moved under",
			},
		},
		{
			name: "a parent not in the page",
			issues: []proto.Summary{
				{ID: "ar-c1", Priority: 2, Status: "open", Type: "task", Title: "Orphan", Parent: "ar-gone", Due: &due},
				{ID: "ar-c2", Priority: 2, Status: "open", Type: "task", Title: "Its child", Parent: "ar-c1"},
			},
			want: []string{
				"ar-c1    P2  open  Orphan (parent ar-gone)  due 2026-10-20 17:00 UTC",
				"  ar-c2  P2  open  Its child",
			},
		},
		{
			name: "an old server gives neither field",
			issues: []proto.Summary{
				{ID: "ar-a1", Priority: 2, Status: "open", Title: "plain"},
			},
			want: []string{"ar-a1  P2  open  plain"},
		},
		{
			// Not a tree the store allows; shown flat rather than lost.
			name: "a cycle",
			issues: []proto.Summary{
				{ID: "ar-a1", Priority: 2, Status: "open", Type: "task", Title: "one", Parent: "ar-a2"},
				{ID: "ar-a2", Priority: 2, Status: "open", Type: "task", Title: "two", Parent: "ar-a1"},
			},
			want: []string{
				"ar-a1    P2  open  one (parent ar-a2)",
				"  ar-a2  P2  open  two",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var b bytes.Buffer
			printTree(&b, tc.issues)
			if want := strings.Join(tc.want, "\n") + "\n"; b.String() != want {
				t.Errorf("printTree =\n%s\nwant\n%s", b.String(), want)
			}
		})
	}
}

// The tree escapes what the server sent, the parent and type included.
func TestPrintListTreeEscapes(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	printTree(&b, []proto.Summary{{ID: "ar-c1", Priority: 2, Status: "open", Type: "epic\x1b[2J", Title: "t",
		Parent: "ar-p\x1b[31m"}})
	if strings.Contains(b.String(), "\x1b") {
		t.Errorf("printTree printed an escape: %q", b.String())
	}
}

// --flat is the list as it was before nesting: one row per issue in the
// server's order, with no marker or note, for scripts that read it.
func TestPrintListFlat(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	printList(&b, []proto.Summary{{ID: "ar-e1", Priority: 2, Status: "open", Type: "epic", Title: "Epic", OpenChildren: 1, TotalChildren: 1},
		{ID: "ar-c1", Priority: 2, Status: "open", Type: "task", Title: "Child", Parent: "ar-e1"}})
	if want := "ar-e1  P2  open  Epic\nar-c1  P2  open  Child\n"; b.String() != want {
		t.Errorf("printList =\n%s\nwant\n%s", b.String(), want)
	}
}

// The tree reaches its writer in one write, as the flat table does.
func TestPrintListTreeOneWrite(t *testing.T) {
	t.Parallel()
	var w countingWriter
	printTree(&w, []proto.Summary{{ID: "ar-e1", Type: "epic"}, {ID: "ar-c1", Parent: "ar-e1"}})
	if w.writes != 1 {
		t.Errorf("printTree made %d writes, want 1", w.writes)
	}
}
