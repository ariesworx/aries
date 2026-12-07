package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// The event kinds are declared in events.go, grouped by context, and the
// inbox kinds in inbox.go (docs/design/domain-review.md, R5), so that a
// reader finds every kind the log and an inbox hold in one place. A new
// Op or InboxKind declared beside the code that writes it fails here.
var kindHome = map[string]string{"Op": "events.go", "InboxKind": "inbox.go"}

// kindsIn returns the exported constants of src of type Op or InboxKind,
// as "Type Name" in source order, whether declared as `X Op = "x"`,
// `X = Op("x")` or in a block of either.
func kindsIn(t *testing.T, name, src string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	var out []string
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, s := range gd.Specs {
			vs := s.(*ast.ValueSpec)
			var kinds []string
			if id, ok := vs.Type.(*ast.Ident); ok {
				kinds = append(kinds, id.Name)
			}
			for _, v := range vs.Values {
				if call, ok := v.(*ast.CallExpr); ok {
					if id, ok := call.Fun.(*ast.Ident); ok {
						kinds = append(kinds, id.Name)
					}
				}
			}
			for _, kind := range kinds {
				if kindHome[kind] == "" {
					continue
				}
				for _, n := range vs.Names {
					if n.IsExported() { // an unexported one is no kind a log or an inbox holds
						out = append(out, kind+" "+n.Name)
					}
				}
			}
		}
	}
	return out
}

func TestKindsAreCollected(t *testing.T) {
	t.Parallel()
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
		src, err := os.ReadFile(name) //nolint:gosec // a source file of this package, listed by os.ReadDir
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range kindsIn(t, name, string(src)) {
			kind, id, _ := strings.Cut(k, " ")
			found[kind]++
			if name != kindHome[kind] {
				t.Errorf("%s %s is declared in %s, want %s", kind, id, name, kindHome[kind])
			}
		}
	}
	for kind, file := range kindHome {
		if found[kind] == 0 {
			t.Errorf("no %s constants found in %s: the test reads nothing", kind, file)
		}
	}
}

// The check sees a kind however it is declared, so that one cannot be
// added elsewhere in a form the check misses.
func TestKindsInSeesEveryForm(t *testing.T) {
	t.Parallel()
	const src = `package store
const OpTyped Op = "a.typed"
const OpConverted = Op("a.converted")
const (
	OpBlock Op = "a.block"
	OpBlockConverted = Op("a.block.converted")
	InboxConverted = InboxKind("a.inbox")
	InboxTyped InboxKind = "a.inbox.typed"
	opHidden Op = "hidden"
	notAKind = "x"
	GateOK GateOutcome = "ok"
)
`
	want := []string{
		"Op OpTyped", "Op OpConverted", "Op OpBlock", "Op OpBlockConverted",
		"InboxKind InboxConverted", "InboxKind InboxTyped",
	}
	got := kindsIn(t, "x.go", src)
	if !slices.Equal(got, want) {
		t.Errorf("kindsIn = %q, want %q", got, want)
	}
}
