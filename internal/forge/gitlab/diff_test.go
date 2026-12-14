package gitlab

import (
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/forge"
)

const (
	versionsPath = "api projects/:id/merge_requests/8/versions?per_page=100 --paginate"
	versionPath  = "api projects/:id/merge_requests/8/versions/3"
	// the versions, newest first: 4 is of a head pushed after the merge
	// request was read, 3 of the head it was read at, 2 of an older one
	versionsOut = `[{"id":4,"head_commit_sha":"n3w"},{"id":3,"head_commit_sha":"abc"},{"id":2,"head_commit_sha":"0ld"}]`
)

// mrAt is merge request 8 at head abc, with GitLab's count of its
// changes.
func mrAt(count string) string {
	return `{"iid":8,"sha":"abc","changes_count":"` + count + `"}`
}

// version is diff version 3, of head, in state, holding diffs, with
// size as its count of files.
func version(head, state, size, diffs string) string {
	return `{"id":3,"head_commit_sha":"` + head + `","state":"` + state + `","real_size":"` + size + `","diffs":` + diffs + `}`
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
	g, _ := newFake(t, map[string]answer{mrPath: {out: mrAt("10")}, versionsPath: {out: versionsOut},
		versionPath: {out: version("abc", "collected", "10", diffs)}})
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

// A diff GitLab cut past its limits holds only some files, and a diff
// of another head is not this one's: each is refused, and the merge
// rule holds the merge request.
func TestFilesCut(t *testing.T) {
	t.Parallel()
	one := `[{"old_path":"a.go","new_path":"a.go","diff":"@@ -1 +1 @@\n-a\n+b\n"}]`
	for _, tc := range []struct {
		name, mr, versions, version, err string
	}{
		{name: "over GitLab's limits", mr: mrAt("1000+"), versions: versionsOut, version: version("abc", "collected", "1000+", one), err: `"1000+"`},
		{name: "more counted than listed", mr: mrAt("2"), versions: versionsOut, version: version("abc", "collected", "2", one), err: `"2" changed files and listed 1`},
		{name: "no count anywhere", mr: mrAt(""), versions: versionsOut, version: version("abc", "collected", "", one), err: `""`},
		{name: "overflow", mr: mrAt("1"), versions: versionsOut, version: version("abc", "overflow", "1", one), err: `"overflow"`},
		{name: "no state", mr: mrAt("1"), versions: versionsOut, version: version("abc", "", "1", one), err: `"", not collected`},
		{name: "a signed count", mr: mrAt("1"), versions: versionsOut, version: version("abc", "collected", "+1", one), err: `"+1"`},
		{name: "a negative zero", mr: mrAt("0"), versions: versionsOut, version: version("abc", "collected", "-0", "[]"), err: `"-0"`},
		{name: "no version of the head yet", mr: mrAt("1"), versions: `[{"id":2,"head_commit_sha":"0ld"}]`, err: "no stored diff of its head"},
		{name: "the version read is another head's", mr: mrAt("1"), versions: versionsOut, version: version("n3w", "collected", "1", one), err: "not of its head commit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			answers := map[string]answer{mrPath: {out: tc.mr}, versionsPath: {out: tc.versions}}
			if tc.version != "" {
				answers[versionPath] = answer{out: tc.version}
			}
			g, _ := newFake(t, answers)
			got, err := g.Files(t.Context(), 8)
			if err == nil || !strings.Contains(err.Error(), tc.err) || forge.IsUnavailable(err) {
				t.Errorf("Files = %+v, %v; want an error naming %s", got, err, tc.err)
			}
		})
	}
}

// Files reads the version of the head the merge request was read at,
// not the newest: a push between the reads cannot pair the check with
// another head's files. With no real_size, the merge request's count
// stands.
func TestFilesPinned(t *testing.T) {
	t.Parallel()
	one := `[{"old_path":"a.go","new_path":"a.go","diff":"@@ -1 +1 @@\n-a\n+b\n"}]`
	g, f := newFake(t, map[string]answer{mrPath: {out: mrAt("1")}, versionsPath: {out: versionsOut},
		versionPath: {out: `{"id":3,"head_commit_sha":"abc","state":"collected","diffs":` + one + `}`}})
	got, err := g.Files(t.Context(), 8)
	if err != nil || len(got) != 1 {
		t.Fatalf("Files = %+v, %v", got, err)
	}
	if !slices.Contains(f.calls, versionPath) || slices.Contains(f.calls, "api projects/:id/merge_requests/8/versions/4") {
		t.Errorf("read %v; want version 3, the head's, and not 4", f.calls)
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
