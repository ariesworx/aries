package scripts_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// docsMapLink is a Markdown link's target in docs/README.md: a page of
// docs/, or of a directory under it, with any anchor left off.
var docsMapLink = regexp.MustCompile(`\]\(([A-Za-z0-9/._-]+\.md)(?:#[^)]*)?\)`)

// TestDocsMapListsEveryGuide holds docs/README.md, the map of the
// guides, to the guides there are: every page of docs/ and of
// docs/deploy/ is linked from it, every page it links is there, and its
// release notes are the newest release's.
// The design documents and release notes have maps of their own.
func TestDocsMapListsEveryGuide(t *testing.T) {
	t.Parallel()
	md, err := os.ReadFile(filepath.Join("..", "docs", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	linked := map[string]bool{}
	for _, m := range docsMapLink.FindAllSubmatch(md, -1) {
		linked[string(m[1])] = true
	}
	for target := range linked {
		if strings.HasPrefix(target, "../") {
			continue
		}
		if _, err := os.Stat(filepath.Join("..", "docs", filepath.FromSlash(target))); err != nil {
			t.Errorf("docs/README.md links %s, which is not there", target)
		}
	}
	if p := releaseNotesRowProblem(string(md), newestRelease(t)); p != "" {
		t.Error(p)
	}
	for _, dir := range []string{"", "deploy"} {
		pages, err := filepath.Glob(filepath.Join("..", "docs", dir, "*.md"))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pages {
			name := filepath.Base(p)
			if dir != "" {
				name = dir + "/" + name
			}
			if name == "README.md" {
				continue
			}
			if !linked[name] {
				t.Errorf("docs/README.md does not list docs/%s: add it to the map with a line saying what it holds", name)
			}
		}
	}
}

// releaseNotesRow is the map's Release notes row: the notes it links,
// and the release its text says they are of.
var releaseNotesRow = regexp.MustCompile(`(?m)^\| \[Release notes\]\(releases/([^)#]+)\.md\) \| What (v\d+\.\d+\.\d+) adds`)

// releaseNotesRowProblem says what is wrong with the map's Release notes
// row, given the newest release, or "" when the row links that release's
// notes and its text names it.
func releaseNotesRowProblem(md, newest string) string {
	m := releaseNotesRow.FindStringSubmatch(md)
	switch {
	case m == nil:
		return "docs/README.md has no row | [Release notes](releases/vX.Y.Z.md) | What vX.Y.Z adds …"
	case m[1] != newest:
		return fmt.Sprintf("docs/README.md's Release notes row links releases/%s.md; the newest release in CHANGELOG.md is %s", m[1], newest)
	case m[2] != newest:
		return fmt.Sprintf("docs/README.md's Release notes row says what %s adds; the newest release in CHANGELOG.md is %s", m[2], newest)
	}
	return ""
}

func TestReleaseNotesRowProblem(t *testing.T) {
	t.Parallel()
	const row = "| [Release notes](releases/%s.md) | What %s adds, breaks and supports |\n"
	for _, tc := range []struct {
		name, md string
		ok       bool
	}{
		{"current", fmt.Sprintf(row, "v0.12.0", "v0.12.0"), true},
		{"stale row", fmt.Sprintf(row, "v0.11.0", "v0.11.0"), false},
		{"stale row, newest linked elsewhere", fmt.Sprintf(row, "v0.11.0", "v0.11.0") + "See [v0.12.0](releases/v0.12.0.md).\n", false},
		{"link current, text stale", fmt.Sprintf(row, "v0.12.0", "v0.11.0"), false},
		{"no row", "See [v0.12.0](releases/v0.12.0.md).\n", false},
	} {
		got := releaseNotesRowProblem(tc.md, "v0.12.0")
		if (got == "") != tc.ok {
			t.Errorf("%s: releaseNotesRowProblem = %q, want ok %v", tc.name, got, tc.ok)
		}
	}
}
