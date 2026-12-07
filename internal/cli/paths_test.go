package cli

import (
	"bytes"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

func TestPrintFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files *proto.Files
		want  string
	}{
		{"none", nil, ""},
		{"paths and overlaps", &proto.Files{
			Paths: []proto.FilePath{{Path: "internal/store/", Source: proto.PathDeclared},
				{Path: "a b.go", Source: proto.PathCommit}},
			More:     3,
			Overlaps: []proto.Overlap{{Issue: "ar-a1b2", By: "alice", Session: "s1"}, {Issue: "ar-c3d4", By: "bob", Session: "s2"}}},
			"\nlikely files:\n  internal/store/ (declared)\n  a b.go\n  and 3 more\n" +
				"overlaps ar-a1b2, held by alice (s1)\noverlaps ar-c3d4, held by bob (s2)\n"},
		{"overlaps alone", &proto.Files{Overlaps: []proto.Overlap{{Issue: "ar-a1b2", By: "alice", Session: "s1"}}},
			"\noverlaps ar-a1b2, held by alice (s1)\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			printFiles(&b, tc.files)
			if got := b.String(); got != tc.want {
				t.Errorf("printFiles(%+v) =\n%q\nwant\n%q", tc.files, got, tc.want)
			}
		})
	}
}

func TestPrintReady(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	at := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	printReady(&b, []proto.Summary{{ID: "ar-a1b2", Priority: 1, Status: "open", Title: "free"},
		{ID: "ar-c3d4", Priority: 0, Status: "open", Title: "contested", Overlaps: []string{"ar-e5f6", "ar-g7h8"}},
		{ID: "ar-i9j0", Priority: 0, Status: "open", Title: "merged", HandedOff: &at}})
	want := "ar-a1b2  P1  open  free\nar-c3d4  P0  open  contested  overlaps ar-e5f6, ar-g7h8\n" +
		"ar-i9j0  P0  open  merged     awaiting landing, handed off 2026-12-01 09:30 UTC\n"
	if got := b.String(); got != want {
		t.Errorf("printReady =\n%q\nwant\n%q", got, want)
	}
}
