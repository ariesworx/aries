package scripts_test

import (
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
	notes := "releases/" + newestRelease(t) + ".md"
	if !linked[notes] {
		t.Errorf("docs/README.md's Release notes row does not link %s, the newest release's notes in CHANGELOG.md", notes)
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
