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

// What every ariesd process allocates before main runs, at most. sshd
// starts an `ariesd stdio` for each connection, and what initialization
// allocates is most of that bridge's own memory
// (docs/design/profile-ariesd.md, proposal 2): Aries's own packages
// allocated 1.5 MB of 2.2 MB, nearly all of it regular expressions
// compiled into package variables, before they were compiled on first use
// (internal/lazyregexp). The rest is the dependencies'.
const (
	maxOwnInitBytes = 32 << 10
	maxInitBytes    = 1 << 20
)

// initRuns is how many times TestInitAllocations runs ariesd, holding the
// least it allocated to the bounds.
const initRuns = 5

// TestInitAllocations runs the ariesd binary, built as a release is,
// with the runtime's trace of package initialization, and holds what the
// packages allocate to the bounds above. Allocations are counted, not
// memory measured: they are what the change controls, and nearly the
// same on every run and every machine. Nearly: a package variable made
// with fmt (fmt.Sprintf, fmt.Errorf) takes fmt's printer from a
// sync.Pool, which allocates or not by which processor the goroutine
// runs on and when the collector last ran, and so varied ariesd's own
// packages by up to 400 bytes from run to run, enough to fail a pull
// request that changed nothing they run (ar-tlezykip). Aries's packages
// make no such variable, and the test runs ariesd initRuns times and
// holds the least each total was to the bounds, so that what a pool
// happened to hold in one run fails nothing.
//
// The bound has headroom on purpose: ariesd's own packages allocated
// about 31,300 bytes against it, and merge queue runs failed it by a few
// dozen bytes. Since the store's stopwords were built on first use
// instead, ariesd's packages allocate about 24,500, so that the bound
// fails a regular expression or a table added at initialization, not the
// next small change (ar-3qb6scmk).
func TestInitAllocations(t *testing.T) {
	t.Parallel()
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go is not on PATH: the test builds ariesd")
	}
	exe := filepath.Join(t.TempDir(), "ariesd")
	build := exec.CommandContext(t.Context(), gobin, "build", "-trimpath", "-ldflags", "-s -w", "-o", exe, ".") //nolint:gosec // the test's own package
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	// The socket is never reached: initialization is over before stdio
	// runs, and its refusal is beside the point.
	socket := filepath.Join(t.TempDir(), "none")
	var (
		own       map[string]int // of the run whose own packages allocated least
		ownTotal  = -1
		all, pkgs = -1, 0
		ownTotals []int
	)
	for range initRuns {
		run := exec.CommandContext(t.Context(), exe, "stdio", "--socket", socket, "--principal", "alice") //nolint:gosec // the binary just built
		run.Env = append(os.Environ(), "GODEBUG=inittrace=1")
		var trace bytes.Buffer
		run.Stderr = &trace
		_ = run.Run()

		o, a, n := initBytes(t, trace.String())
		if n == 0 {
			t.Fatalf("ariesd printed no init trace lines:\n%s", trace.String())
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
		t.Errorf("aries's packages allocate at least %d bytes as ariesd initializes (%v over %d runs), want at most %d; by package: %v\n"+
			"Compile a package-level regular expression on first use (internal/lazyregexp), build tables when first needed, and make no package variable with fmt",
			ownTotal, ownTotals, initRuns, maxOwnInitBytes, own)
	}
	if all > maxInitBytes {
		t.Errorf("ariesd's %d packages allocate at least %d bytes as it initializes, want at most %d: every `ariesd stdio`, one for each connection, holds them",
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
