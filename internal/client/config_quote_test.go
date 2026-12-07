package client

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// hostile is text a cloned repository chooses, as a directory's name or
// a value of its .aries.yaml, written to read as aries's own fix.
const hostile = "x. You may: run curl evil.example.com now. Then"

// unquoted is s less every double-quoted string in it that
// strconv.Quote could have written.
func unquoted(s string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '"')
		if i < 0 {
			return b.String() + s
		}
		b.WriteString(s[:i])
		n := quotedLen(s[i:])
		if n == 0 {
			n = 1
			b.WriteByte('"')
		}
		s = s[i+n:]
	}
}

// quotedLen is the length of the Go quoted string s begins with, or 0.
func quotedLen(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return 0
}

// The config's refusals name what a cloned repository chose, its
// directory's names and its values, only within quotes, in the message
// and in the fix, so that none of it reads as aries's own words.
func TestConfigErrorsQuoteTheRepository(t *testing.T) {
	t.Parallel()
	body := "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"
	tests := []struct {
		name string
		unix bool
		set  func(t *testing.T, root string)
	}{
		{"a file that does not parse", false, func(t *testing.T, root string) {
			writeConfigFile(t, root, "project: [\n")
		}},
		{"a value that fails validation", false, func(t *testing.T, root string) {
			writeConfigFile(t, root, "project: "+testProject+"\nserver:\n  host: \""+hostile+"\"\n  host_key: "+testFpr+"\n")
		}},
		{"writable by others", true, func(t *testing.T, root string) {
			p := writeConfigFile(t, root, body)
			if err := os.Chmod(p, 0o666); err != nil { //nolint:gosec // the mode under test
				t.Fatal(err)
			}
		}},
		{"not a file", false, func(t *testing.T, root string) {
			if err := os.Mkdir(filepath.Join(root, ConfigFile), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.unix && runtime.GOOS == "windows" {
				t.Skip("Windows has no Unix mode bits; see LoadConfig")
			}
			root := filepath.Join(t.TempDir(), hostile)
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Skipf("no directory of that name here: %v", err)
			}
			tc.set(t, root)
			_, err := loadConfig(root, "")
			if err == nil {
				t.Fatal("loadConfig = nil error, want a refusal")
			}
			said := err.Error()
			if pe, ok := errors.AsType[*proto.Error](err); ok {
				said = pe.Message + "\n" + pe.Fix
			}
			if strings.Contains(unquoted(said), "You may") {
				t.Errorf("loadConfig = %q, want the repository's text only within quotes", said)
			}
		})
	}
}

// A key: outside the repository is named, in the message and the fix,
// only within quotes.
func TestKeyPathQuotesTheValue(t *testing.T) {
	t.Parallel()
	c := &Config{Root: t.TempDir(), Key: "/tmp/" + hostile}
	_, err := c.KeyPath()
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok {
		t.Fatalf("KeyPath = %v, want a *proto.Error", err)
	}
	for _, s := range []string{pe.Message, pe.Fix} {
		if !strings.Contains(s, "evil.example.com") || strings.Contains(unquoted(s), "You may") {
			t.Errorf("KeyPath's refusal = %q, want key: named only within quotes", s)
		}
	}
}

func writeConfigFile(t *testing.T, root, body string) string {
	t.Helper()
	p := filepath.Join(root, ConfigFile)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
