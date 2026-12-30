package relay

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "relay.yaml")
	if err := os.WriteFile(path, []byte(base), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		code int
		out  string
		err  string
	}{
		{"version", []string{"-version"}, ExitOK, "aries-relay v0.2.0\n", ""},
		{"check", []string{"-config", path, "-check"}, ExitOK, "is good: 1 project, read every 30s, to stdout, no receiver", ""},
		{"an argument", []string{"run"}, ExitUsage, "", `takes no argument, and was given "run"`},
		{"a flag it does not know", []string{"-interval", "5s"}, ExitUsage, "", "flag provided but not defined"},
		{"no config", []string{"-config", filepath.Join(t.TempDir(), "none.yaml"), "-check"}, ExitFailure, "", "fix: name relay.yaml with -config"},
		{"help", []string{"-h"}, ExitOK, "", "usage: aries-relay"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out, errb bytes.Buffer
			code := Command(t.Context(), tc.args, CommandEnv{Stdout: &out, Stderr: &errb, Version: "v0.2.0"})
			if code != tc.code || !strings.Contains(out.String(), tc.out) || !strings.Contains(errb.String(), tc.err) {
				t.Errorf("Command(%q) = %d\nstdout %q\nstderr %q", tc.args, code, out.String(), errb.String())
			}
		})
	}
}
