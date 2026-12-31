package scripts_test

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// readmeStatus is README.md's status line: "> **Status: v0.12.0 is the
// current release.**". The docs site's landing page is README.md, so
// the line is the first thing a reader of either is told of a release.
var readmeStatus = regexp.MustCompile(`\*\*Status: (v\d+\.\d+\.\d+) is the current release\.`)

// readmeReleases returns every release README.md's text names in its
// status line, in order.
func readmeReleases(text string) []string {
	var out []string
	for _, m := range readmeStatus.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestReadmeReleases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"> **Status: v0.12.0 is the current release.** Aries is pre-1.0", []string{"v0.12.0"}},
		{"> **Status: v1.0.0 is the current release.**", []string{"v1.0.0"}},
		{"> **Status: v0.12.0 is the current release.**\n> **Status: v0.11.0 is the current release.**", []string{"v0.12.0", "v0.11.0"}},
		{"v0.12.0 is the current release.", nil},
		{"> **Status: v0.12 is the current release.**", nil},
		{"> **Status: the current release is v0.12.0.**", nil},
		{"", nil},
	} {
		if got := readmeReleases(tc.text); !slices.Equal(got, tc.want) {
			t.Errorf("readmeReleases(%q) = %q; want %q", tc.text, got, tc.want)
		}
	}
}

// TestReadmeNamesNewestRelease holds README.md's status line to
// CHANGELOG.md's newest released entry (ar-gvujb7yn): the README said
// v0.11.0 for a release after v0.12.0 shipped. Cutting a release adds
// its entry, and this fails until the README names it too.
func TestReadmeNamesNewestRelease(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	newest := newestRelease(t)
	got := readmeReleases(string(b))
	if len(got) != 1 {
		t.Fatalf("README.md has %d status lines (%q); want one, \"> **Status: %s is the current release.**\"", len(got), got, newest)
	}
	if got[0] != newest {
		t.Errorf("README.md's status line names %s; CHANGELOG.md's newest release is %s: update the README's status line and what it says is on main", got[0], newest)
	}
}
