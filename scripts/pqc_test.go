package scripts_test

// Go's hybrid key exchange is held (docs/design/pqc.md §5.2, P1): Go
// offers X25519MLKEM768 first by default, and nothing in the module may
// take that away.

import (
	"cmp"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// hybridGroups are crypto/tls's hybrid key exchanges; a CurvePreferences
// the module sets must name one of them.
var hybridGroups = []string{"X25519MLKEM768", "SecP256r1MLKEM768", "SecP384r1MLKEM1024"}

// pqtlsFile is the one file that sets CurvePreferences from lists of
// its own (TestHybridKeyExchangeHeld).
const pqtlsFile = "../internal/pqtls/pqtls.go"

// hybridDebug are the GODEBUG settings that turn the hybrids off, or
// bring back RSA key exchange.
var hybridDebug = regexp.MustCompile(`\b(tlsmlkem|tlssecpmlkem|tlskex)\s*=`)

// moduleFiles lists the module's files below the repository's root
// whose names end in suffix, outside the spikes (kept as evidence, not
// built into anything) and git's own directory.
func moduleFiles(t *testing.T, suffix string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch filepath.ToSlash(p) {
			case "../.git", "../spike", "../.claude", "../wt": // wt: agents' worktrees in a main checkout
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, suffix) {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestHybridKeyExchangeHeld fails if code other than a test sets a
// tls.Config's CurvePreferences without a hybrid group, or a go.mod or a
// //go:debug line sets a GODEBUG that drops the hybrids.
func TestHybridKeyExchangeHeld(t *testing.T) {
	t.Parallel()
	files := moduleFiles(t, ".go")
	if len(files) < 100 {
		t.Fatalf("found %d Go files; want the whole module", len(files))
	}
	fset := token.NewFileSet()
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // a file of this repository
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(line, "//go:debug") && hybridDebug.MatchString(line) {
				t.Errorf("%s:%d: %s turns off Go's hybrid key exchange (docs/design/pqc.md §5.2)", f, i+1, line)
			}
		}
		// internal/pqtls sets CurvePreferences from its own lists of
		// post-quantum groups, by a key_exchange: setting (P2,
		// docs/design/pqc.md §5.3); its tests hold each policy's groups,
		// and every other file is held here.
		if !strings.HasSuffix(f, "_test.go") && filepath.ToSlash(f) != pqtlsFile {
			checkCurves(t, fset, f, src)
		}
	}
	for _, f := range moduleFiles(t, "go.mod") {
		src, err := os.ReadFile(f) //nolint:gosec // a file of this repository
		if err != nil {
			t.Fatal(err)
		}
		if m := hybridDebug.FindString(string(src)); m != "" {
			t.Errorf("%s sets %s, which turns off Go's hybrid key exchange (docs/design/pqc.md §5.2)", f, strings.TrimRight(m, " ="))
		}
	}
}

// checkCurves fails t for each CurvePreferences that f, whose text is
// src, sets without a hybrid group.
func checkCurves(t *testing.T, fset *token.FileSet, f string, src []byte) {
	t.Helper()
	if !strings.Contains(string(src), "CurvePreferences") {
		return
	}
	file, err := parser.ParseFile(fset, f, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		var val ast.Expr
		switch n := n.(type) {
		case *ast.KeyValueExpr:
			if id, ok := n.Key.(*ast.Ident); ok && id.Name == "CurvePreferences" {
				val = n.Value
			}
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				if s, ok := l.(*ast.SelectorExpr); ok && s.Sel.Name == "CurvePreferences" && i < len(n.Rhs) {
					val = n.Rhs[i]
				}
			}
		}
		if val != nil && !namesHybrid(val) {
			t.Errorf("%s: CurvePreferences is set without a hybrid group (%s); Go's default offers X25519MLKEM768 first (docs/design/pqc.md §5.2)",
				fset.Position(val.Pos()), strings.Join(hybridGroups, ", "))
		}
		return true
	})
}

// tlsModules are the modules the binaries link that make TLS
// connections of their own: pgx to Postgres, x/crypto's autocert for
// ACME, and nats.go for aries-relay's NATS adapter.
var tlsModules = []string{"github.com/jackc/pgx/v5", "golang.org/x/crypto", "github.com/nats-io/nats.go"}

// TestDependenciesKeepHybrid holds the modules that make TLS connections
// to the check above: none may set CurvePreferences without a hybrid, so
// an update that would drop it fails here (docs/design/pqc.md §5.2).
func TestDependenciesKeepHybrid(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	for _, m := range tlsModules {
		// go mod download takes the version go.mod requires, checks it
		// against go.sum and fetches it into the module cache when it is
		// not there, as go test does not for a module it does not build.
		cmd := exec.CommandContext(t.Context(), "go", "mod", "download", "-json", m) //nolint:gosec // m is one of tlsModules, a fixed list
		cmd.Dir = ".."
		if modCache == "" {
			t.Skip("go env GOMODCACHE said nothing before HOME was isolated, so go mod download would fill a cache under the temporary home")
		}
		// The real cache, not one under the isolated HOME (modCache).
		cmd.Env = append(os.Environ(), "GOMODCACHE="+modCache)
		out, err := cmd.Output()
		var mod struct{ Version, Dir, Error string }
		if jerr := json.Unmarshal(out, &mod); err != nil || jerr != nil || mod.Error != "" || mod.Dir == "" {
			// No module proxy reachable (GOPROXY=off, no network) and the
			// module not in the cache: its source cannot be read here.
			t.Skipf("go mod download %s: %v %s; its source cannot be read without the module proxy or the cache", m, cmp.Or(err, jerr), mod.Error)
		}
		dir := mod.Dir
		n := 0
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			src, err := os.ReadFile(p) //nolint:gosec // a file of the module cache
			if err != nil {
				return err
			}
			n++
			checkCurves(t, fset, p, src)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Errorf("%s: no Go files in %s", m, dir)
		}
	}
}

// namesHybrid reports whether e is a literal list that names a hybrid
// group as tls.NAME.
func namesHybrid(e ast.Expr) bool {
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return false
	}
	for _, el := range cl.Elts {
		if s, ok := el.(*ast.SelectorExpr); ok {
			for _, g := range hybridGroups {
				if s.Sel.Name == g {
					return true
				}
			}
		}
	}
	return false
}

// TestHybridCheckCatches holds the check above to what it must catch.
func TestHybridCheckCatches(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		src  string
		want bool
	}{
		{"[]tls.CurveID{tls.X25519MLKEM768, tls.X25519}", true},
		{"[]tls.CurveID{tls.SecP384r1MLKEM1024}", true},
		{"[]tls.CurveID{tls.X25519, tls.CurveP256}", false},
		{"curves", false},
	} {
		e, err := parser.ParseExpr(tc.src)
		if err != nil {
			t.Fatal(err)
		}
		if got := namesHybrid(e); got != tc.want {
			t.Errorf("namesHybrid(%s) = %v, want %v", tc.src, got, tc.want)
		}
	}
	for _, s := range []string{"godebug tlsmlkem=0", "//go:debug tlssecpmlkem=0", "godebug (\n\ttlskex=1\n)"} {
		if !hybridDebug.MatchString(s) {
			t.Errorf("hybridDebug misses %q", s)
		}
	}
}
