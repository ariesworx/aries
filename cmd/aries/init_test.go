package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// What every aries process allocates before main runs, at most. Every
// command pays it, hooks included, and a developer's sessions run
// thousands of them a day (docs/design/profile-aries.md, proposal 2):
// Aries's own packages allocated 446 KB of 711 KB, nearly all of it
// regular expressions compiled into package variables, before they were
// compiled on first use (internal/lazyregexp). The rest is the
// dependencies'.
const (
	maxOwnInitBytes = 32 << 10
	maxInitBytes    = 1 << 20
)

// initRuns is how many times TestInitAllocations runs aries, holding the
// least it allocated to the bounds.
const initRuns = 5

// TestInitAllocations runs the aries binary, built as a release is, with
// the runtime's trace of package initialization, and holds what the
// packages allocate to the bounds above. Allocations are counted, not
// memory measured: they are what the change controls. aries's total was
// the same on each of 50 runs, but what a sync.Pool holds (fmt's
// printer, for one) can vary with the processor a goroutine runs on and
// when the collector last ran, as it did for ariesd (ar-tlezykip). As a
// guard against that, not a fix for noise seen here, the test runs aries
// initRuns times and holds the least each total was to the bounds, as
// cmd/ariesd's test of the same name does for ariesd.
//
// The bound has headroom on purpose: aries's own packages allocated
// about 32,500 bytes against it, and a pull request that added a few
// lines of help failed it (ar-3qb6scmk). Since the two largest tables
// left initialization (help's examples became an array the linker lays
// out, and the guard's wrappers are built on first use), aries's
// packages allocate about 20,400, so that the bound fails a regular expression or a table
// added at initialization, not the next help example.
func TestInitAllocations(t *testing.T) {
	t.Parallel()
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go is not on PATH: the test builds aries")
	}
	exe := filepath.Join(t.TempDir(), "aries")
	build := exec.CommandContext(t.Context(), gobin, "build", "-trimpath", "-ldflags", "-s -w", "-o", exe, ".") //nolint:gosec // the test's own package
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	// --version reads no file and connects to nothing: what it allocates
	// is initialization and a line of output.
	home := t.TempDir()
	var (
		own       map[string]int // of the run whose own packages allocated least
		ownTotal  = -1
		all, pkgs = -1, 0
		ownTotals []int
	)
	for range initRuns {
		run := exec.CommandContext(t.Context(), exe, "--version") //nolint:gosec // the binary just built
		run.Env = []string{"GODEBUG=inittrace=1", "HOME=" + home}
		var trace bytes.Buffer
		run.Stderr = &trace
		if err := run.Run(); err != nil {
			t.Fatalf("aries --version: %v\n%s", err, trace.String())
		}

		o, a, n := initBytes(t, trace.String())
		if n == 0 {
			t.Fatalf("aries printed no init trace lines:\n%s", trace.String())
		}
		total := sum(o)
		ownTotals = append(ownTotals, total)
		if ownTotal < 0 || total < ownTotal {
			own, ownTotal = o, total
		}
		if all < 0 || a < all {
			all, pkgs = a, n
		}
	}
	if ownTotal > maxOwnInitBytes {
		t.Errorf("aries's packages allocate at least %d bytes as aries initializes (%v over %d runs), want at most %d; by package: %v\n"+
			"Compile a package-level regular expression on first use (internal/lazyregexp), build tables when first needed, and make no package variable with fmt",
			ownTotal, ownTotals, initRuns, maxOwnInitBytes, own)
	}
	if all > maxInitBytes {
		t.Errorf("aries's %d packages allocate at least %d bytes as it initializes, want at most %d: every command and hook pays them",
			pkgs, all, maxInitBytes)
	}
}

// initBytes reads GODEBUG=inittrace=1 output: the bytes each of
// Aries's own packages allocated, the bytes all packages did, and how
// many packages it read. A line is
//
//	init PACKAGE @T ms, T ms clock, BYTES bytes, ALLOCS allocs
func initBytes(t *testing.T, trace string) (own map[string]int, all, pkgs int) {
	t.Helper()
	own = map[string]int{}
	for line := range strings.Lines(trace) {
		f := strings.Fields(line)
		if len(f) < 9 || f[0] != "init" || f[len(f)-3] != "bytes," {
			continue
		}
		n, err := strconv.Atoi(f[len(f)-4])
		if err != nil {
			t.Fatalf("init trace line %q: %v", line, err)
		}
		pkgs++
		all += n
		if strings.HasPrefix(f[1], "github.com/ariesworx/aries/") && n > 0 {
			own[f[1]] = n
		}
	}
	return own, all, pkgs
}

func sum(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}
