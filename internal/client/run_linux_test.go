package client

import (
	"strings"
	"testing"
)

func TestParseStat(t *testing.T) {
	t.Parallel()
	rest := make([]string, 20)
	for i := range rest {
		rest[i] = "0"
	}
	rest[0] = "S"
	rest[1] = "42"
	rest[19] = "999"
	line := "7 (bash) " + strings.Join(rest, " ")
	ppid, start, err := parseStat([]byte(line))
	if err != nil || ppid != 42 || start != 999 {
		t.Fatalf("parseStat(bash) = %d, %d, %v; want 42, 999", ppid, start, err)
	}
	line = "7 (my (cmd) name) " + strings.Join(rest, " ")
	ppid, start, err = parseStat([]byte(line))
	if err != nil || ppid != 42 || start != 999 {
		t.Fatalf("parseStat(comm with parens) = %d, %d, %v; want 42, 999", ppid, start, err)
	}
	if _, _, err := parseStat([]byte("no paren")); err == nil {
		t.Fatal("parseStat(no paren) succeeded")
	}
}

func TestRunTokenOnLinux(t *testing.T) {
	t.Parallel()
	a, b := RunToken(), RunToken()
	if a == "" || a != b || !validRun(a) {
		t.Fatalf("RunToken() = %q then %q, want one 16-hex token", a, b)
	}
}

func TestShellCommand(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"bash", "/bin/bash", "Bash", "pwsh.exe", "sh"} {
		if !shellCommand(name) {
			t.Errorf("shellCommand(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"cursor", "node", "gemini", "claude", ""} {
		if shellCommand(name) {
			t.Errorf("shellCommand(%q) = true, want false", name)
		}
	}
}
