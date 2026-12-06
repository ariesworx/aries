package scripts_test

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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
// under root, does not hold, and each file that is gone. A Go file holds
// a name it declares (a type, func, method, const, var or struct or
// interface field) or a string literal whose whole value is the name,
// such as an environment variable's; comments and uses do not count.
// Another file holds a name as a whole word.
func glossaryMisses(root string, entries []glossaryEntry) []string {
	var out []string
	for _, e := range entries {
		for _, f := range e.files {
			path := filepath.Join(root, filepath.FromSlash(f.path))
			b, err := os.ReadFile(path) //nolint:gosec // a path the guide names, in this repository
			if err != nil {
				out = append(out, fmt.Sprintf("%s: %s: %v", e.term, f.path, err))
				continue
			}
			holds := func(n string) bool { return regexp.MustCompile(`\b` + regexp.QuoteMeta(n) + `\b`).Match(b) }
			if filepath.Ext(f.path) == ".go" {
				names, err := goNames(path, b)
				if err != nil {
					out = append(out, fmt.Sprintf("%s: %s: %v", e.term, f.path, err))
					continue
				}
				holds = func(n string) bool { return names[n] }
			}
			for _, n := range f.names {
				if !holds(n) {
					out = append(out, fmt.Sprintf("%s: %s no longer holds %s", e.term, f.path, n))
				}
			}
		}
	}
	return out
}

// goNames lists what a Go file declares, at any depth (struct fields,
// interface methods, methods of types), and the whole values of its
// string literals.
func goNames(path string, src []byte) (map[string]bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	ids := func(ns []*ast.Ident) {
		for _, n := range ns {
			out[n.Name] = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch d := n.(type) {
		case *ast.FuncDecl:
			out[d.Name.Name] = true
		case *ast.TypeSpec:
			out[d.Name.Name] = true
		case *ast.ValueSpec:
			ids(d.Names)
		case *ast.Field:
			ids(d.Names)
		case *ast.BasicLit:
			if d.Kind == token.STRING {
				if s, err := strconv.Unquote(d.Value); err == nil {
					out[s] = true
				}
			}
		}
		return true
	})
	return out, nil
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

// The check fails when a name leaves its file, or the file goes. In a
// Go file a name must be declared there, or be a string literal's whole
// value: one left only in a comment, a use or a longer string fails.
func TestGlossaryCatchesDrift(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	src := `package a

// Lease was renamed; Gone too.
type Claim struct {
	Epoch int
}

func (c Claim) Renew() {}

const Kept = "landed"

var env = []string{"ARIES_SESSION", "the coordinator's part"}

func use() { _ = Missing.Field }
`
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.yaml"), []byte("ci: [build]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	md := []byte("## Glossary\n\n### Terms\n\n| Term | Meaning | In the code |\n|---|---|---|\n" +
		"| **Claim** | held | `x/a.go` `Claim` `Epoch` `Renew` `Kept` `env` `ARIES_SESSION` |\n" +
		"| **Lease** | in a comment only | `x/a.go` `Lease` |\n" +
		"| **Missing** | used, not declared | `x/a.go` `Missing` |\n" +
		"| **Coordinator** | inside a longer string | `x/a.go` `coordinator` |\n" +
		"| **Build** | a word in another file | `x/a.yaml` `build` |\n" +
		"| **Gone** | removed | `x/b.go` `Gone` |\n\n## Next\n\n| **Other** | not read | `x/a.go` `Nope` |\n")
	entries, err := parseGlossary(md)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 6 {
		t.Fatalf("parsed %d terms, want 6: %+v", len(entries), entries)
	}
	for i := range entries {
		for j := range entries[i].files {
			entries[i].files[j].path = strings.TrimPrefix(entries[i].files[j].path, "x/")
		}
	}
	got := glossaryMisses(root, entries)
	want := []string{"Lease: a.go no longer holds Lease", "Missing: a.go no longer holds Missing",
		"Coordinator: a.go no longer holds coordinator", "Gone: b.go"}
	if len(got) != len(want) {
		t.Fatalf("misses = %q, want %d: %q", got, len(want), want)
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("miss %d = %q, want it to say %q", i, got[i], want[i])
		}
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
