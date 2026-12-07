package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// The event kinds are declared in events.go, grouped by context, and the
// inbox kinds in inbox.go (docs/design/domain-review.md, R5), so that a
// reader finds every kind the log and an inbox hold in one place. A new
// Op or InboxKind declared beside the code that writes it fails here.
func TestKindsAreCollected(t *testing.T) {
	t.Parallel()
	home := map[string]string{"Op": "events.go", "InboxKind": "inbox.go"}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, s := range gd.Specs {
				vs := s.(*ast.ValueSpec)
				id, ok := vs.Type.(*ast.Ident)
				if !ok || home[id.Name] == "" {
					continue
				}
				for _, n := range vs.Names {
					if !n.IsExported() {
						continue // not a kind a log or an inbox holds
					}
					found[id.Name]++
					if name != home[id.Name] {
						t.Errorf("%s %s is declared in %s, want %s", id.Name, n.Name, name, home[id.Name])
					}
				}
			}
		}
	}
	for kind, file := range home {
		if found[kind] == 0 {
			t.Errorf("no %s constants found in %s: the test reads nothing", kind, file)
		}
	}
}
