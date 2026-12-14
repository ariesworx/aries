package gitlab

import (
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/forge"
)

const diffsPath = "api projects/:id/merge_requests/8/diffs?per_page=100 --paginate"

// mrDiff is merge request 8 at head abc with GitLab's count of its
// changes and the head its stored diff is of.
func mrDiff(count, diffHead string) string {
	return `{"iid":8,"sha":"abc","changes_count":"` + count + `","diff_refs":{"head_sha":"` + diffHead + `"}}`
}

func TestFiles(t *testing.T) {
	t.Parallel()
	diffs := `[
	 {"old_path":"a.go","new_path":"a.go","a_mode":"100644","b_mode":"100644","diff":"@@ -1,3 +1,3 @@\n ctx\n-old\n+new\n+\tt.Skip(\"x\")\n"},
	 {"old_path":"old.go","new_path":"new name.go","a_mode":"100644","b_mode":"100644","renamed_file":true,"diff":"@@ -1 +1 @@\n-a\n+b\n"},
	 {"old_path":"gone_test.go","new_path":"gone_test.go","a_mode":"100644","b_mode":"0","deleted_file":true,"diff":"@@ -1,2 +0,0 @@\n-a\n-b\n"},
	 {"old_path":"big_test.go","new_path":"big_test.go","a_mode":"100644","b_mode":"0","deleted_file":true,"diff":""},
	 {"old_path":"was_test.go","new_path":"now_test.go","a_mode":"100644","b_mode":"100644","renamed_file":true,"diff":""},
	 {"old_path":"new_test.go","new_path":"new_test.go","a_mode":"0","b_mode":"100644","new_file":true,"diff":""},
	 {"old_path":"cut_test.go","new_path":"cut_test.go","a_mode":"100644","b_mode":"100644","too_large":true,"diff":"@@ -1 +1 @@\n-a\n+b\n"},
	 {"old_path":"img.png","new_path":"img.png","a_mode":"100644","b_mode":"100644","diff":"Binary files a/img.png and b/img.png differ\n"},
	 {"old_path":"run.sh","new_path":"run.sh","a_mode":"100644","b_mode":"100755","diff":""},
	 {"old_path":"odd.go","new_path":"odd.go","a_mode":"100644","b_mode":"100644","diff":"not a hunk\n+x\n"}
	]`
	g, _ := newFake(t, map[string]answer{mrPath: {out: mrDiff("10", "abc")}, diffsPath: {out: diffs}})
	got, err := g.Files(t.Context(), 8)
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.File{
		{Path: "a.go", Added: 2, Removed: 1, Skips: 1},
		{Path: "new name.go", Old: "old.go", Added: 1, Removed: 1},
		{Path: "gone_test.go", Removed: 2},
		// an empty diff is never trusted: a deleted, renamed or added
		// test file GitLab blanked holds
		{Path: "big_test.go", Binary: true},
		{Path: "now_test.go", Old: "was_test.go", Binary: true},
		{Path: "new_test.go", Binary: true},
		{Path: "cut_test.go", Binary: true},
		{Path: "img.png", Binary: true},
		{Path: "run.sh", Binary: true},
		{Path: "odd.go", Binary: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Files =\n%+v\nwant\n%+v", got, want)
	}
}

// A diff GitLab cut past its limits lists only the files it stored, so
// one whose count is not the list's, or whose stored diff is of
// another commit, is refused: the merge rule holds it.
func TestFilesCut(t *testing.T) {
	t.Parallel()
	one := `[{"old_path":"a.go","new_path":"a.go","diff":"@@ -1 +1 @@\n-a\n+b\n"}]`
	for _, tc := range []struct {
		name, mr, err string
		diffs         bool
	}{
		{name: "over GitLab's limits", mr: mrDiff("1000+", "abc"), err: `"1000+"`, diffs: true},
		{name: "more counted than listed", mr: mrDiff("2", "abc"), err: `"2" changed files and listed 1`, diffs: true},
		{name: "no count", mr: mrDiff("", "abc"), err: `""`, diffs: true},
		{name: "the stored diff is an older head's", mr: mrDiff("1", "0ld"), err: "not of its head commit"},
		{name: "no stored diff", mr: `{"iid":8,"sha":"abc","changes_count":"1"}`, err: "not of its head commit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			answers := map[string]answer{mrPath: {out: tc.mr}}
			if tc.diffs {
				answers[diffsPath] = answer{out: one}
			}
			g, _ := newFake(t, answers)
			got, err := g.Files(t.Context(), 8)
			if err == nil || !strings.Contains(err.Error(), tc.err) || forge.IsUnavailable(err) {
				t.Errorf("Files = %+v, %v; want an error naming %s", got, err, tc.err)
			}
		})
	}
	ok, _ := newFake(t, map[string]answer{mrPath: {out: mrDiff("1", "abc")}, diffsPath: {out: one}})
	if got, err := ok.Files(t.Context(), 8); err != nil || len(got) != 1 {
		t.Errorf("Files of a whole diff = %+v, %v", got, err)
	}
}

// Whatever hunks GitLab sends, a file is read as the one its entry
// names, and nothing panics.
func FuzzDiffFile(f *testing.F) {
	f.Add("@@ -1 +1 @@\n-a\n+b\n")
	f.Add("diff --git a/x b/y\n@@ -1 +1 @@\n+z\n")
	f.Add("Binary files a/x and b/x differ\n")
	f.Add("@@\n+++ b/other\n")
	f.Add("")
	f.Fuzz(func(t *testing.T, body string) {
		d := glDiff{OldPath: "p", NewPath: "p", Diff: body}
		got, err := d.file()
		if err != nil {
			return
		}
		if got.Path != "p" || got.Old != "" {
			t.Errorf("file() = %+v; want path p alone", got)
		}
		if got.Added < 0 || got.Removed < 0 || got.Skips > got.Added {
			t.Errorf("file() = %+v: counts out of range", got)
		}
		if body == "" && !got.Binary {
			t.Errorf("file() of an empty diff = %+v; want Binary", got)
		}
	})
}
