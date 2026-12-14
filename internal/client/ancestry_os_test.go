//go:build linux || darwin || windows

package client

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/exectest"
)

// ancestryHelperEnv makes the test binary a helper of TestAncestryOnThisOS
// instead of running tests: "parent" runs the binary named by
// ancestryBinEnv as "walk", and "walk" prints the pid and harness the
// real walk finds above it.
const (
	ancestryHelperEnv = "ARIES_TEST_ANCESTRY"
	ancestryBinEnv    = "ARIES_TEST_ANCESTRY_BIN"
)

// ancestryHelper runs the helper and exits when ancestryHelperEnv says
// so; otherwise it returns. TestMain calls it first.
func ancestryHelper() {
	switch os.Getenv(ancestryHelperEnv) {
	case "parent":
		cmd := exec.Command(os.Getenv(ancestryBinEnv)) //nolint:gosec // the test binary, named by the test
		cmd.Env = append(os.Environ(), ancestryHelperEnv+"=walk")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	case "walk":
		pid, h := processAncestorHarness()
		fmt.Printf("%d %s\n", pid, h)
		os.Exit(0)
	}
}

// The real walk on this system: a copy of the test binary named as a
// harness, or run by node with a harness's script, starts a child that
// walks, and the walk names that copy, its parent, as the harness. A
// copy named as an IDE's pty host is passed over: the walk names
// something above it, or nothing, never it. The walk may find a real
// harness further up, when an agent runs these tests, so only the
// copy's own pid is compared (ar-p4dnz5v4).
func TestAncestryOnThisOS(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self) //nolint:gosec // this test binary, from os.Executable
	if err != nil {
		t.Fatal(err)
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	tests := []struct {
		name, file string
		args       []string
		want       string
	}{
		{name: "a binary named claude", file: "claude", want: "claude-code"},
		{name: "node running Claude Code's script", file: "node",
			args: []string{filepath.Join("lib", "node_modules", "@anthropic-ai", "claude-code", "cli.js")}, want: "claude-code"},
		{name: "a binary named codex", file: "codex", want: "codex"},
		{name: "an IDE's pty host", file: "code", args: []string{"--type=ptyHost"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bin := filepath.Join(t.TempDir(), tc.file+exe)
			if err := exectest.WriteFile(bin, data, 0o700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, tc.args...) //nolint:gosec // a copy of the test binary
			cmd.Env = append(os.Environ(), ancestryHelperEnv+"=parent", ancestryBinEnv+"="+self)
			var stdout, stderr strings.Builder
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			parent := cmd.Process.Pid
			if err := cmd.Wait(); err != nil {
				t.Fatalf("helper: %v; stderr %q", err, stderr.String())
			}
			pid, got := parseWalk(t, stdout.String())
			if tc.want == "" {
				if pid == parent {
					t.Errorf("the walk took %s (pid %d) for the harness %q", tc.file, pid, got)
				}
				return
			}
			if pid != parent || got != tc.want {
				t.Errorf("the walk found %d %q, want %s's pid %d %q", pid, got, tc.file, parent, tc.want)
			}
		})
	}
}

// parseWalk reads the helper's line: the pid and the harness.
func parseWalk(t *testing.T, line string) (int, string) {
	t.Helper()
	f := strings.Fields(line)
	if len(f) == 0 {
		t.Fatalf("helper printed %q", line)
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil {
		t.Fatalf("helper printed %q", line)
	}
	if len(f) == 1 {
		return pid, ""
	}
	return pid, f[1]
}
