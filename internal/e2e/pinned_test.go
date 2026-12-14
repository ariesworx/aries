package e2e

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A test that runs once, in the gate's run over SSH, may only make worlds
// that pin their transport: one that did not would lose its run over
// HTTPS.
func TestPinnedWorld(t *testing.T) {
	t.Parallel()
	once := "TestPinnedWorldOnce" // no test of the package has this name
	runsOnce.Store(once, true)
	tests := []struct {
		name string // the test's name
		o    daemonOpts
		ok   bool
	}{
		{name: "TestPinnedWorldOther", ok: true},
		{name: "TestPinnedWorldOther", o: daemonOpts{ssh: true}, ok: true},
		{name: once, o: daemonOpts{ssh: true}, ok: true},
		{name: once, o: daemonOpts{https: true, many: true}, ok: true},
		{name: once + "/a_subtest", o: daemonOpts{https: true}, ok: true},
		{name: once},
		{name: once, o: daemonOpts{many: true, keys: true}},
		{name: once + "/a_subtest"},
	}
	for _, tc := range tests {
		err := pinnedWorld(tc.name, tc.o)
		if (err == nil) != tc.ok {
			t.Errorf("pinnedWorld(%q, ssh=%t https=%t) = %v, want ok %t", tc.name, tc.o.ssh, tc.o.https, err, tc.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "pinnedOnce") {
			t.Errorf("pinnedWorld(%q): %v does not name pinnedOnce", tc.name, err)
		}
	}
}

// pinnedOnce is called first, from a top-level test: one that has
// already made a world that does not pin its transport, or a subtest,
// is refused, so that no test's run over HTTPS is dropped by the order
// of its calls.
func TestMarkOnce(t *testing.T) {
	t.Parallel()
	late := "TestMarkOnceLate" // no test of the package has these names
	if err := pinnedWorld(late, daemonOpts{}); err != nil {
		t.Fatalf("pinnedWorld(%q) before pinnedOnce = %v", late, err)
	}
	tests := []struct {
		name string
		ok   bool
	}{
		{name: "TestMarkOnceFirst", ok: true},
		{name: late},
		{name: "TestMarkOnceFirst/a_subtest"},
	}
	for _, tc := range tests {
		err := markOnce(tc.name)
		if (err == nil) != tc.ok {
			t.Errorf("markOnce(%q) = %v, want ok %t", tc.name, err, tc.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "pinnedOnce") {
			t.Errorf("markOnce(%q): %v does not name pinnedOnce", tc.name, err)
		}
	}
}

// go test keys its cache of a package's result on the environment
// variables the tests read while they run, and a read at package
// initialization is not recorded: a variable set from the environment
// at init (ARIES_E2E_TRANSPORT's, once) lets a run with one value
// answer from the cache for a run with another. Read the environment
// in the tests (suiteTransport). This catches a direct call that reads
// the environment in a package-level variable's initializer or in an
// init function, not a read through a helper function those call.
// The package's results are rarely cached today anyway, since
// clienttest.Isolate gives each run a fresh HOME and ARIES_DATA_DIR.
func TestNoEnvAtInit(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no Go files in the package's directory")
	}
	for _, name := range files {
		src, err := os.ReadFile(name) //nolint:gosec // the package's own source
		if err != nil {
			t.Fatal(err)
		}
		found, err := envReadsAtInit(name, string(src))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			t.Errorf("%s at package initialization, which go test's cache does not record: read it in the tests", f)
		}
	}
}

func TestEnvReadsAtInit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  string // the file after its package clause
		want int    // the reads found
	}{
		{name: "var", src: `import "os"; var v = os.Getenv("X")`, want: 1},
		{name: "function value in a group", src: `import "os"; var (a = 1; v = os.LookupEnv)`, want: 0},
		{name: "call in a group", src: `import "os"; var (a = 1; v = os.Getenv("X"))`, want: 1},
		{name: "lookup", src: `import "os"; var v, ok = os.LookupEnv("X")`, want: 1},
		{name: "environ", src: `import "os"; var v = os.Environ()`, want: 1},
		{name: "expand env", src: `import "os"; var v = os.ExpandEnv("$X")`, want: 1},
		{name: "expand", src: `import "os"; var v = os.Expand("$X", os.Getenv)`, want: 1},
		{name: "nested", src: `import ("cmp"; "os"); var v = cmp.Or(os.Getenv("X"), "ssh")`, want: 1},
		{name: "renamed import", src: `import osx "os"; var v = osx.Getenv("X")`, want: 1},
		{name: "dot import", src: `import . "os"; var v = Getenv("X")`, want: 1},
		{name: "syscall", src: `import "syscall"; var v, _ = syscall.Getenv("X")`, want: 1},
		{name: "init", src: `import "os"; var v string; func init() { v = os.Getenv("X") }`, want: 1},
		{name: "called literal", src: `import "os"; var v = func() string { return os.Getenv("X") }()`, want: 1},
		{name: "function value", src: `import "os"; var getenv = os.Getenv`, want: 0},
		{name: "literal not called", src: `import "os"; var f = func() string { return os.Getenv("X") }`, want: 0},
		{name: "function", src: `import "os"; func f() string { return os.Getenv("X") }`, want: 0},
		{name: "method on init", src: `import "os"; type T struct{}; func (T) init() { _ = os.Getenv("X") }`, want: 0},
		{name: "another os", src: `import os "example.com/os"; var v = os.Getenv("X")`, want: 0},
		{name: "no import", src: `var os struct{ Getenv func(string) string }; var v = os.Getenv("X")`, want: 0},
		{name: "blank import", src: `import _ "os"; var v = os.Getenv("X")`, want: 0},
		{name: "two reads", src: `import "os"; var a, b = os.Getenv("A"), os.Getenv("B")`, want: 2},
	}
	for _, tc := range tests {
		got, err := envReadsAtInit("x.go", "package x\n"+tc.src)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(got) != tc.want {
			t.Errorf("%s: found %q, want %d", tc.name, got, tc.want)
		}
	}
}

// envReads are the functions that read the environment, by import path.
var envReads = map[string]map[string]bool{
	"os":      {"Getenv": true, "LookupEnv": true, "Environ": true, "ExpandEnv": true, "Expand": true},
	"syscall": {"Getenv": true, "Environ": true},
}

// envReadsAtInit returns each call in src that reads the environment
// directly in a package-level variable's initializer or an init
// function, as "file:line:col: os.Getenv".
func envReadsAtInit(name, src string) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	named := map[string]string{} // an import's name in the file: its path
	dot := map[string]bool{}     // the paths imported with "."
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || envReads[path] == nil {
			continue
		}
		switch {
		case imp.Name == nil:
			named[path] = path // os and syscall are named as their paths
		case imp.Name.Name == ".":
			dot[path] = true
		case imp.Name.Name != "_":
			named[imp.Name.Name] = path
		}
	}
	var found []string
	read := func(n ast.Node) {
		called := map[*ast.FuncLit]bool{}
		ast.Inspect(n, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				return called[n] // a literal not called here runs later
			case *ast.CallExpr:
				fun := ast.Unparen(n.Fun)
				if lit, ok := fun.(*ast.FuncLit); ok {
					called[lit] = true
				}
				if fn := envRead(fun, named, dot); fn != "" {
					found = append(found, fmt.Sprintf("%s: %s", fset.Position(n.Pos()), fn))
				}
			}
			return true
		})
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			if d.Tok == token.VAR {
				read(d)
			}
		case *ast.FuncDecl:
			if d.Name.Name == "init" && d.Recv == nil && d.Body != nil {
				read(d.Body)
			}
		}
	}
	return found, nil
}

// envRead names the function fun calls if it reads the environment, or
// returns "".
func envRead(fun ast.Expr, named map[string]string, dot map[string]bool) string {
	switch fun := fun.(type) {
	case *ast.SelectorExpr:
		x, ok := fun.X.(*ast.Ident)
		if !ok {
			return ""
		}
		if path, ok := named[x.Name]; ok && envReads[path][fun.Sel.Name] {
			return path + "." + fun.Sel.Name
		}
	case *ast.Ident:
		for path := range dot {
			if envReads[path][fun.Name] {
				return path + "." + fun.Name
			}
		}
	}
	return ""
}
