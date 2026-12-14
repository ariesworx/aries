package forge

import (
	"reflect"
	"testing"
)

const sampleDiff = `diff --git a/docs/guide.md b/docs/guide.md
index 1111111..2222222 100644
--- a/docs/guide.md
+++ b/docs/guide.md
@@ -1,3 +1,3 @@
 # Guide
-old line
+new line
 end
diff --git a/internal/proto/ops.go b/internal/x/ops.go
similarity index 98%
rename from internal/proto/ops.go
rename to internal/x/ops.go
index 3333333..4444444 100644
--- a/internal/proto/ops.go
+++ b/internal/x/ops.go
@@ -1 +1 @@
-package proto
+package x
diff --git a/internal/cli/x_test.go b/internal/cli/x_test.go
index 5555555..6666666 100644
--- a/internal/cli/x_test.go
+++ b/internal/cli/x_test.go
@@ -10,2 +10,4 @@ func TestX(t *testing.T) {
 	t.Parallel()
+	t.Skip("flaky")
+	--- not a header
 	check(t)
diff --git a/internal/cli/gone_test.go b/internal/cli/gone_test.go
deleted file mode 100644
index 7777777..0000000
--- a/internal/cli/gone_test.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package cli
-// gone
diff --git a/docs/new.md b/docs/new.md
new file mode 100644
index 0000000..8888888
--- /dev/null
+++ b/docs/new.md
@@ -0,0 +1 @@
+hello
diff --git a/img/logo.png b/img/logo.png
new file mode 100644
index 0000000..9999999
Binary files /dev/null and b/img/logo.png differ
diff --git "a/docs/caf\303\251.md" "b/docs/caf\303\251.md"
index 1111111..2222222 100644
--- "a/docs/caf\303\251.md"
+++ "b/docs/caf\303\251.md"
@@ -1 +1 @@
-a
+b
diff --git "a/odd" "b/odd"
new file mode 100644
Binary files /dev/null and "b/odd" differ
`

func TestParseDiff(t *testing.T) {
	t.Parallel()
	got, err := ParseDiff([]byte(sampleDiff))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, sampleFiles) {
		t.Errorf("ParseDiff\n got: %+v\nwant: %+v", got, sampleFiles)
	}
}

// A hunk runs to its end whatever order its lines come in: an added
// line before a removed one, an added test skip after an added line,
// and an added line whose text begins "++ " (so "+++ " in the diff),
// which is a line of the hunk, not the next file's header. Before the
// forge layer an added line without a skip ended the hunk, so what
// followed it was not counted and such a line renamed the file.
func TestParseDiffHunkOrder(t *testing.T) {
	t.Parallel()
	const diff = "diff --git a/internal/x/x_test.go b/internal/x/x_test.go\n" +
		"--- a/internal/x/x_test.go\n+++ b/internal/x/x_test.go\n" +
		"@@ -1,4 +1,5 @@\n" +
		" package x\n" +
		"+// new\n" +
		"-// old\n" +
		"+\tt.Skip(\"later\")\n" +
		"+++ not a header\n" +
		"--- not a header either\n" +
		" end\n" +
		"diff --git a/docs/a.md b/docs/a.md\n" +
		"--- a/docs/a.md\n+++ b/docs/a.md\n" +
		"@@ -1 +1 @@\n-a\n+b\n"
	got, err := ParseDiff([]byte(diff))
	if err != nil {
		t.Fatal(err)
	}
	want := []File{
		{Path: "internal/x/x_test.go", Added: 3, Removed: 2, Skips: 1},
		{Path: "docs/a.md", Added: 1, Removed: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseDiff\n got: %+v\nwant: %+v", got, want)
	}
}

// sampleFiles is what ParseDiff reads of sampleDiff. The last one's
// header cannot be read, so it is kept quoted, which the merge rule
// cannot classify and so holds (internal/merges's TestUnreadablePath).
var sampleFiles = []File{
	{Path: "docs/guide.md", Added: 1, Removed: 1},
	{Path: "internal/x/ops.go", Old: "internal/proto/ops.go", Added: 1, Removed: 1},
	{Path: "internal/cli/x_test.go", Added: 2, Skips: 1},
	{Path: "internal/cli/gone_test.go", Removed: 2},
	{Path: "docs/new.md", Added: 1},
	{Path: "img/logo.png", Binary: true},
	{Path: "docs/café.md", Added: 1, Removed: 1},
	{Path: `"\"a/odd\" \"b/odd\""`, Binary: true},
}

// A file the diff gives as binary, by git's summary line or a binary
// patch, is marked so: its lines were not counted.
func TestParseDiffBinary(t *testing.T) {
	t.Parallel()
	const diff = "diff --git a/internal/x/x_test.go b/internal/x/x_test.go\n" +
		"index 1111111..2222222 100644\n" +
		"GIT binary patch\nliteral 12\nzcmV;\n\nliteral 0\nHcmV?d00001\n\n" +
		"diff --git a/internal/y/y_test.go b/internal/y/y_test.go\n" +
		"Binary files a/internal/y/y_test.go and b/internal/y/y_test.go differ\n"
	got, err := ParseDiff([]byte(diff))
	want := []File{{Path: "internal/x/x_test.go", Binary: true}, {Path: "internal/y/y_test.go", Binary: true}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ParseDiff = %+v, %v; want %+v", got, err, want)
	}
}
