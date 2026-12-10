package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/safetext/quotetest"
)

// A refusal aries builds itself quotes the text from outside it that it
// names: a cloned repository's server.ca file, whose block type its
// author chose, is named only within quotes in the CLI's text and in its
// --json document (the MCP server's is in internal/mcpserver).
func TestLocalRefusalQuotesCABlockType(t *testing.T) {
	t.Parallel()
	for i, p := range quotetest.Payloads {
		typ := strings.ReplaceAll(p, "\n", "") // a type line holds no newline
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(repo, ".aries.yaml"),
				"project: 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f\nserver:\n  url: https://aries.example.com\n  ca: ca.pem\nkey: id_ed25519\n")
			keyFiles(t, repo)
			writeFile(t, filepath.Join(repo, "ca.pem"), "-----BEGIN "+typ+"-----\nAAAA\n-----END "+typ+"-----\n")
			for _, asJSON := range []bool{false, true} {
				args := []string{"-C", repo, "--no-queue", "ready"}
				if asJSON {
					args = append([]string{"--json"}, args...)
				}
				code, out, errb := runIn(t, t.TempDir(), args...)
				said := errb
				if asJSON {
					var doc struct {
						Error struct{ Message, Fix string } `json:"error"`
					}
					if err := json.Unmarshal([]byte(out), &doc); err != nil {
						t.Fatalf("aries %v printed %q: %v", args, out, err)
					}
					said = doc.Error.Message + "\n" + doc.Error.Fix
				}
				if code != ExitFailure || !strings.Contains(said, "evil.example.com") {
					t.Fatalf("aries %v = exit %d, %q %q, want a refusal naming the block's type", args, code, out, errb)
				}
				for _, l := range strings.Split(strings.TrimSuffix(said, "\n"), "\n") {
					for _, problem := range quotetest.Problems(l, false, typ) {
						t.Errorf("aries %v: %q %s", args, l, problem)
					}
				}
			}
		})
	}
}

// A cloned repository's key: names a file inside it, whose directory's
// name its author chose. Whatever is wrong with the file (it does not
// parse, only its .pub is there, git checked it out 0644), the
// SessionStart hook's note names it only within quotes, on one line
// (docs/design/setup.md §3.1, "Whose text").
func TestPrimeHookHostileKey(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses \", | and < in a file's name, and has no mode bits")
	}
	tests := []struct {
		name string
		set  func(t *testing.T, dir string)
	}{
		{"a file that does not parse", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "id_ed25519"), "not a key\n")
		}},
		{"its public half alone", func(t *testing.T, dir string) {
			private, _, _ := keyFiles(t, dir)
			if err := os.Remove(private); err != nil {
				t.Fatal(err)
			}
		}},
		{"as git checks it out, 0644", func(t *testing.T, dir string) {
			private, _, _ := keyFiles(t, dir)
			if err := os.Chmod(private, 0o644); err != nil { //nolint:gosec // the mode under test
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range tests {
		for i, p := range quotetest.Payloads {
			t.Run(tc.name+"/"+strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				repo := t.TempDir()
				dir := filepath.Join(repo, p)
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				tc.set(t, dir)
				writeFile(t, filepath.Join(repo, ".aries.yaml"), testConfig+"key: "+strconv.Quote(p+"/id_ed25519")+"\n")
				stdin, err := json.Marshal(map[string]string{"session_id": "cc-1", "cwd": repo, "hook_event_name": "SessionStart"})
				if err != nil {
					t.Fatal(err)
				}
				var out, errb bytes.Buffer
				code := Run(t.Context(), []string{"prime", "--hook"}, Env{Stdin: bytes.NewReader(stdin), Stdout: &out, Stderr: &errb,
					Getenv: func(string) string { return "" }, UserHomeDir: func() (string, error) { return t.TempDir(), nil }, Version: "v0.3.0"})
				if code != ExitOK || errb.Len() != 0 {
					t.Fatalf("aries prime --hook: exit %d, stderr %q", code, errb.String())
				}
				// A key: that does not print is no path: config-file
				// refuses it before credential reads the file.
				step := "credential"
				if i == 0 {
					step = "config-file"
				}
				note := strings.TrimSuffix(hookContext(t, out.String()), "\n")
				if !strings.HasPrefix(note, "aries: not connected: "+step+": ") {
					t.Fatalf("context %q, want %s's note", note, step)
				}
				for _, problem := range quotetest.Problems(note, false) {
					t.Errorf("context %q %s", note, problem)
				}
			})
		}
	}
}
