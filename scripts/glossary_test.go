package scripts_test

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// glossaryCode finds the backticked parts of a glossary row's last cell:
// a file, then the names that file must hold.
var glossaryCode = regexp.MustCompile("`([^`]+)`")

// glossaryEntry is one row of the glossary's table of terms: the term,
// and the names each cited file must hold.
type glossaryEntry struct {
	term  string
	files []glossaryFile
}

type glossaryFile struct {
	path  string
	names []string
}

// parseGlossary reads the table under "## Glossary", "### Terms" in a
// guide. A row's last cell is a file in backticks followed by one or
// more names in backticks, and may name more files the same way.
func parseGlossary(md []byte) ([]glossaryEntry, error) {
	var out []glossaryEntry
	section, sub, fence := false, false, false
	sc := bufio.NewScanner(bytes.NewReader(md))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		switch {
		case strings.HasPrefix(line, "## "):
			section, sub = line == "## Glossary", false
			continue
		case strings.HasPrefix(line, "### "):
			sub = section && line == "### Terms"
			continue
		}
		if !sub || !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 3 {
			return nil, fmt.Errorf("glossary row %q: want 3 cells, have %d", line, len(cells))
		}
		term := strings.TrimSpace(cells[0])
		if term == "Term" || strings.HasPrefix(term, "---") {
			continue
		}
		e := glossaryEntry{term: strings.Trim(term, "*")}
		for _, m := range glossaryCode.FindAllStringSubmatch(cells[2], -1) {
			tok := m[1]
			if strings.Contains(tok, "/") && filepath.Ext(tok) != "" {
				e.files = append(e.files, glossaryFile{path: tok})
				continue
			}
			if len(e.files) == 0 {
				return nil, fmt.Errorf("glossary term %q: %q comes before any file", e.term, tok)
			}
			f := &e.files[len(e.files)-1]
			f.names = append(f.names, tok)
		}
		if len(e.files) == 0 {
			return nil, fmt.Errorf("glossary term %q names no file", e.term)
		}
		for _, f := range e.files {
			if len(f.names) == 0 {
				return nil, fmt.Errorf("glossary term %q: %s names nothing in it", e.term, f.path)
			}
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

// glossaryMisses lists each name a glossary entry cites that its file,
// under root, does not hold as a whole word, and each file that is gone.
func glossaryMisses(root string, entries []glossaryEntry) []string {
	var out []string
	for _, e := range entries {
		for _, f := range e.files {
			b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.path))) //nolint:gosec // a path the guide names, in this repository
			if err != nil {
				out = append(out, fmt.Sprintf("%s: %s: %v", e.term, f.path, err))
				continue
			}
			for _, n := range f.names {
				if !regexp.MustCompile(`\b` + regexp.QuoteMeta(n) + `\b`).Match(b) {
					out = append(out, fmt.Sprintf("%s: %s no longer holds %s", e.term, f.path, n))
				}
			}
		}
	}
	return out
}

// TestGlossary holds docs/concepts.md's glossary to the code: every term
// names a file and a name in it, and fails when the name leaves the
// file (design domain-review.md §8, question 2).
func TestGlossary(t *testing.T) {
	t.Parallel()
	md, err := os.ReadFile(filepath.Join("..", "docs", "concepts.md"))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := parseGlossary(md)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 30 {
		t.Fatalf("docs/concepts.md's glossary has %d terms; want the table under ## Glossary, ### Terms", len(entries))
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if seen[e.term] {
			t.Errorf("glossary term %q is defined twice", e.term)
		}
		seen[e.term] = true
	}
	for _, m := range glossaryMisses("..", entries) {
		t.Errorf("docs/concepts.md, Glossary: %s; change the guide with the code", m)
	}
}

// The check fails when a name leaves its file, or the file goes.
func TestGlossaryCatchesDrift(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n\ntype Claim struct{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	md := []byte("## Glossary\n\n### Terms\n\n| Term | Meaning | In the code |\n|---|---|---|\n" +
		"| **Claim** | held | `x/a.go` `Claim` |\n" +
		"| **Lease** | how long | `x/a.go` `Lease` |\n" +
		"| **Gone** | removed | `x/b.go` `Gone` |\n\n## Next\n\n| **Other** | not read | `x/a.go` `Nope` |\n")
	entries, err := parseGlossary(md)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("parsed %d terms, want 3: %+v", len(entries), entries)
	}
	for i := range entries {
		for j := range entries[i].files {
			entries[i].files[j].path = strings.TrimPrefix(entries[i].files[j].path, "x/")
		}
	}
	got := glossaryMisses(root, entries)
	if len(got) != 2 || !strings.Contains(got[0], "Lease: a.go no longer holds Lease") || !strings.Contains(got[1], "Gone: b.go") {
		t.Errorf("misses = %q, want Lease's name and Gone's file", got)
	}
	for _, bad := range []string{
		"## Glossary\n### Terms\n| **X** | y | `Name` |\n",
		"## Glossary\n### Terms\n| **X** | y | none |\n",
		"## Glossary\n### Terms\n| **X** | y | `a/b.go` |\n",
	} {
		if _, err := parseGlossary([]byte(bad)); err == nil {
			t.Errorf("parseGlossary(%q) = nil error, want a refusal", bad)
		}
	}
}
