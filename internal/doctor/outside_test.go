package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/agentsetup"
	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/dpop"
	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext/quotetest"
)

// checkSaid fails the test when s, one line aries printed, holds an
// unsafe character, leaves a quote open or names a planted part of a
// payload outside quotes; or, for an agent's fix, holds a shell
// metacharacter outside quotes.
func checkSaid(t *testing.T, where, s string, agentFix bool, planted ...string) {
	t.Helper()
	for _, p := range quotetest.Problems(s, agentFix, planted...) {
		t.Errorf("%s = %q, %s", where, s, p)
	}
}

// hostileURL is a server.url that parses, with a host no host name has;
// hostileBranch, a branch's name git takes. Each holds a quote, so that
// one printed between quotes of aries's own, and not as Quote writes
// it, ends its quote early.
const (
	hostileURL    = "https://a\"$(id);evil.example.com"
	hostileBranch = "x\";`id`;$(id)|sh;evil.example.com"
)

// hostileRepo makes the checkout a directory named name in the
// fixture's, with the session started there.
func hostileRepo(t *testing.T, f *fixture, name string) {
	t.Helper()
	f.repo = filepath.Join(f.repo, name)
	writeFile(t, f.repo, ".git/HEAD", "ref: refs/heads/main\n")
	f.in.Dir, f.in.Cwd = f.repo, f.repo
}

// keyConfig writes a .aries.yaml for the stand-in server s that names
// key, a path in YAML's double-quoted form.
func keyConfig(f *fixture, s *server, key string) {
	f.writeConfig(fmt.Sprintf("project: %s\nserver:\n  url: %s\n  ca: |\n    %s\nkey: %s\n",
		testProject, s.url, strings.ReplaceAll(strings.TrimSpace(s.ca), "\n", "\n    "), strconv.Quote(key)))
}

// TestOutsideQuoted plants each payload at every source of text from
// outside aries that doctor, the hook's notes and the client's refusals
// they carry name, runs every step, and holds what each prints, in text
// and in JSON, and the hook's notes, to name it only within quotes, and
// every agent's fix to run nothing but the command it names
// (docs/design/setup.md §3.1, "Whose text").
func TestOutsideQuoted(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses \", | and < in a file's name")
	}
	tests := []struct {
		name string
		set  func(t *testing.T, f *fixture, p string)
		// err is the failed dial's error NotConnected and PrimeFailed
		// read, which holds the payload; nil reads a plain one, and has
		// doctor name the payload.
		err func(p string) error
	}{
		{"the checkout's directory", func(t *testing.T, f *fixture, p string) {
			hostileRepo(t, f, p)
			f.serveHTTPS()
			f.setUpClaude()
			f.env["CLAUDE_CODE_SESSION_ID"] = "s-1"
		}, nil},
		{"the checkout's directory, with nothing set up", func(t *testing.T, f *fixture, p string) {
			hostileRepo(t, f, p)
			f.in.Harness = "claude-code"
			writeFile(t, f.repo, ".mcp.json", `{"mcpServers":{"aries":{"type":"stdio","command":"aries","args":["mcp"]}}}`)
		}, nil},
		{"-C naming no directory", func(_ *testing.T, f *fixture, p string) {
			f.in.Dir, f.in.DirGiven = filepath.Join(f.repo, p, "app"), true
		}, nil},
		{"the session's directory gone", func(_ *testing.T, f *fixture, p string) {
			f.in.Dir = filepath.Join(f.repo, p)
		}, nil},
		{"a .aries.yaml one directory down", func(t *testing.T, f *fixture, p string) {
			writeFile(t, f.repo, p+"/.aries.yaml", "project: "+testProject+"\n")
			f.in.Harness = "claude-code"
		}, nil},
		{"a .aries.yaml writable by others", func(t *testing.T, f *fixture, p string) {
			hostileRepo(t, f, p)
			f.serveHTTPS()
			if err := os.Chmod(filepath.Join(f.repo, client.ConfigFile), 0o666); err != nil { //nolint:gosec // the mode under test
				t.Fatal(err)
			}
		}, nil},
		{"a .aries.yaml's unknown key", func(_ *testing.T, f *fixture, p string) {
			f.writeConfig("project: " + testProject + "\nserver:\n  url: https://aries.example.com\n" + strconv.Quote(p) + ": 1\n")
		}, nil},
		// A URL's host holds no space or newline: what parses as one is
		// planted. The config's refusal names it, and doctor quotes that
		// whole; TestServerURLRefusalQuotesIt (internal/client) holds the
		// refusal itself.
		{"server.url", func(_ *testing.T, f *fixture, _ string) {
			f.writeConfig("project: " + testProject + "\nserver:\n  url: " + hostileURL + "\n")
		}, nil},
		{"key: in the checkout, not there", func(_ *testing.T, f *fixture, p string) {
			keyConfig(f, f.serveHTTPS(), p+"/id")
		}, nil},
		{"key: in the checkout, not a key", func(t *testing.T, f *fixture, p string) {
			s := f.serveHTTPS()
			writeFile(t, f.repo, p+"/id", "not a key\n")
			keyConfig(f, s, p+"/id")
		}, nil},
		{"key: in the checkout, its public half alone", func(t *testing.T, f *fixture, p string) {
			s := f.serveHTTPS()
			writeFile(t, f.repo, p+"/id.pub", publicHalf(t, filepath.Join(f.repo, "id_ed25519")))
			keyConfig(f, s, p+"/id")
		}, nil},
		{"key: in the checkout, as git checks it out (0644)", func(t *testing.T, f *fixture, p string) {
			s := f.serveHTTPS()
			path := filepath.Join(f.repo, p, "id")
			newKey(t, path)
			if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the mode under test
				t.Fatal(err)
			}
			keyConfig(f, s, p+"/id")
		}, nil},
		{"key: outside the checkout", func(_ *testing.T, f *fixture, p string) {
			keyConfig(f, f.serveHTTPS(), filepath.Join(os.TempDir(), p, "id"))
		}, nil},
		{"ARIES_KEY_FILE, not there", func(_ *testing.T, f *fixture, p string) {
			f.serveHTTPS()
			f.env[client.EnvKeyFile] = filepath.Join(f.home, p, "id")
		}, nil},
		{"ARIES_KEY_FILE, not a key", func(t *testing.T, f *fixture, p string) {
			f.serveHTTPS()
			f.env[client.EnvKeyFile] = writeFile(t, f.home, p+"/id", "not a key\n")
		}, nil},
		{"a key in ~/.ssh that nothing names", func(t *testing.T, f *fixture, p string) {
			s := f.serveHTTPS("corp")
			newKey(t, filepath.Join(f.home, ".ssh", p))
			f.writeConfig(fmt.Sprintf("project: %s\nserver:\n  url: %s\n  ca: |\n    %s\n",
				testProject, s.url, strings.ReplaceAll(strings.TrimSpace(s.ca), "\n", "\n    ")))
		}, nil},
		{"the home directory, a default identity others can read", func(t *testing.T, f *fixture, p string) {
			s := f.serveHTTPS()
			f.home = filepath.Join(f.home, p)
			path := filepath.Join(f.home, ".ssh", "id_ed25519")
			newKey(t, path)
			if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the mode under test
				t.Fatal(err)
			}
			f.writeConfig(fmt.Sprintf("project: %s\nserver:\n  url: %s\n  ca: |\n    %s\n",
				testProject, s.url, strings.ReplaceAll(strings.TrimSpace(s.ca), "\n", "\n    ")))
		}, nil},
		{"the server's names for its providers", func(_ *testing.T, f *fixture, p string) {
			f.serveHTTPS()
			f.in.ServerInfo = func(context.Context, *client.Config) (*client.ServerInfo, error) {
				return &client.ServerInfo{Transports: []string{p}, Auth: []string{p}, Providers: []client.ProviderInfo{{Name: p, Kind: "oidc"}},
					Workloads: []client.WorkloadInfo{{Name: p}}}, nil
			}
		}, nil},
		{"a kept sign-in's provider and id", func(t *testing.T, f *fixture, p string) {
			s := f.serveHTTPS(p)
			keepSignIn(t, f, s.url, p, time.Now().Add(time.Hour))
		}, nil},
		{"a kept sign-in from a provider no longer offered", func(t *testing.T, f *fixture, p string) {
			s := f.serveHTTPS("corp")
			keepSignIn(t, f, s.url, p, time.Now().Add(time.Hour))
		}, nil},
		{"a proxy's status line", func(_ *testing.T, f *fixture, p string) {
			s := f.serveHTTPS()
			reason := strings.ReplaceAll(p, "\n", "")
			s.reason.Store(&reason)
		}, nil},
		{"DNS, TCP and TLS errors", func(_ *testing.T, f *fixture, p string) {
			f.writeConfig("project: " + testProject + "\nserver:\n  url: https://aries.example.com\nkey: id_ed25519\n")
			f.in.LookupHost = func(context.Context, string) ([]string, error) { return nil, errors.New(p) }
		}, nil},
		{"a TLS error", func(_ *testing.T, f *fixture, p string) {
			f.serveHTTPS()
			f.in.DialTCP = func(context.Context, string) (net.Conn, error) { return failingConn{err: errors.New(p)}, nil }
		}, nil},
		{"the principal and session the server names", func(_ *testing.T, f *fixture, p string) {
			f.serveHTTPS()
			f.access = Access{Principal: p, Session: p}
		}, nil},
		{"the server's refusal", func(_ *testing.T, f *fixture, p string) {
			f.serveHTTPS()
			f.refuse = serverWords{proto.Errf(proto.CodeForbidden, p, p)}
		}, func(p string) error { return serverWords{proto.Errf(proto.CodeForbidden, p, p)} }},
		{"a dial's error", func(_ *testing.T, f *fixture, _ string) {
			f.serveHTTPS()
		}, func(p string) error { return proto.Errf(proto.CodeUnavailable, "retry", "ssh: "+p) }},
		{"a key the server refused", func(_ *testing.T, f *fixture, _ string) {
			f.serveHTTPS()
		}, func(p string) error {
			return proto.Errf(proto.CodeAuth, "check which key the server knows", "127.0.0.1:22 accepted no key (ssh said: "+p+")")
		}},
		{"this aries's path", func(_ *testing.T, f *fixture, p string) {
			f.exe = filepath.Join(f.home, p, "aries")
			f.paths["aries"] = f.exe
		}, nil},
		{"another aries first on PATH", func(_ *testing.T, f *fixture, p string) {
			f.exe = filepath.Join(f.home, p, "aries")
			f.paths["aries"] = filepath.Join(f.home, p, "bin", "aries")
		}, nil},
		{"no aries on PATH", func(_ *testing.T, f *fixture, p string) {
			f.exe = filepath.Join(f.home, p, "aries")
			delete(f.paths, "aries")
		}, nil},
		{"ARIES_HARNESS", func(_ *testing.T, f *fixture, p string) {
			f.env["ARIES_HARNESS"] = p
		}, nil},
		{"a guard policy's key", func(t *testing.T, f *fixture, p string) {
			f.repo = gitRepo(t, "version: 1\nenv:\n  "+strconv.Quote(p)+": {}\n")
			f.in.Dir, f.in.Cwd = f.repo, f.repo
		}, nil},
		// A verbatim tag's %-escapes decode to any text, which YAML's error
		// quotes.
		{"a guard policy's YAML tag", func(t *testing.T, f *fixture, p string) {
			f.repo = gitRepo(t, "version: !<"+url.PathEscape(p)+"> 1\n")
			f.in.Dir, f.in.Cwd, f.in.Harness = f.repo, f.repo, "claude-code"
		}, nil},
		{"a permissions rule's file", func(t *testing.T, f *fixture, p string) {
			hostileRepo(t, f, p)
			writeFile(t, f.repo, ".claude/settings.json", `{"permissions":{"deny":["Bash(git push:*)"]}}`)
		}, nil},
		// A ref's name holds no space or colon: what git takes as one is
		// planted.
		{"origin's default branch", func(t *testing.T, f *fixture, _ string) {
			f.repo = gitRepo(t, "")
			gitIn(t, f.repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+hostileBranch)
			f.in.Dir, f.in.Cwd, f.in.Harness = f.repo, f.repo, "claude-code"
		}, nil},
		{"a project's .mcp.json, approved", func(t *testing.T, f *fixture, p string) {
			hostileRepo(t, f, p)
			f.setUpClaude()
			f.in.Harness = "claude-code"
			b, err := json.Marshal(map[string]any{"projects": map[string]any{f.repo: map[string]any{"enabledMcpjsonServers": []string{"aries"}}}})
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, f.home, ".claude.json", string(b))
		}, nil},
		{"the hook's file, above the session's directory", func(t *testing.T, f *fixture, p string) {
			hostileRepo(t, f, p)
			f.setUpClaude()
			sub := filepath.Join(f.repo, "sub")
			if err := os.Mkdir(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			f.in.Dir, f.in.Cwd, f.in.Harness = sub, sub, "claude-code"
		}, nil},
		{"server.ca's block type", func(t *testing.T, f *fixture, p string) {
			s := f.serveHTTPS()
			f.writeConfig("project: " + testProject + "\nserver:\n  url: " + s.url + "\n  ca: ca.pem\nkey: id_ed25519\n")
			writeFile(t, f.repo, "ca.pem", hostilePEM(p))
		}, nil},
		{"a desktop app's entry", func(t *testing.T, f *fixture, p string) {
			f.in.GOOS, f.in.Harness = "windows", "claude-desktop"
			f.env["APPDATA"] = filepath.Join(f.home, p)
			// On Windows a directory; here one file's name, under home.
			writeFile(t, f.home, p+`\Claude\claude_desktop_config.json`,
				`{"mcpServers":{"`+agentsetup.ServerKey(f.repo)+`":{"command":"aries","args":["mcp"]}}}`)
		}, nil},
	}
	for _, tc := range tests {
		for i, p := range quotetest.Payloads {
			t.Run(fmt.Sprintf("%s/%d", tc.name, i), func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				tc.set(t, f, p)
				planted := p
				switch tc.name {
				case "server.url":
					planted = hostileURL
				case "origin's default branch":
					planted = hostileBranch
				}
				_, text, doc := f.run()
				for _, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
					checkSaid(t, "text line", l, false, planted)
				}
				var got Report
				if err := json.Unmarshal([]byte(doc), &got); err != nil {
					t.Fatalf("doctor --json = %s: %v", doc, err)
				}
				all, cut := "", false
				for _, s := range got.Steps {
					checkSaid(t, s.Step+" found", s.Found, false, planted)
					all += s.Found
					cut = cut || strings.HasSuffix(s.Found, "…")
					for _, fx := range s.Fixes {
						checkSaid(t, s.Step+" fix ("+string(fx.Who)+")", fx.Fix, fx.Who == WhoAgent, planted)
						all += fx.Fix
					}
				}
				// A payload that prints reaches what doctor says, unless
				// found's cap dropped the quoted path that holds it, as a long
				// temporary directory makes it; one that does not print may be
				// refused before it is named.
				if i > 0 && tc.err == nil && !cut && !strings.Contains(all, "evil.example.com") {
					t.Errorf("doctor names nothing of the payload; the source was not planted:\n%s", text)
				}
				dialErr := error(proto.Errf(proto.CodeAuth, "check which key the server knows", "127.0.0.1:443 accepted no key"))
				if tc.err != nil {
					dialErr = tc.err(p)
				}
				for _, note := range []string{NotConnected(t.Context(), f.in, dialErr), Wanted(t.Context(), f.in), PrimeFailed(dialErr)} {
					if len(note) > MaxNote || strings.Contains(note, "\n") {
						t.Errorf("note = %q, %d bytes, want one line of at most %d", note, len(note), MaxNote)
					}
					b, _ := quotetest.Bare(note)
					checkSaid(t, "note", note, strings.Contains(b, " You may: "), planted)
				}
			})
		}
	}
}

// hostilePEM is a PEM block whose type is p, less its newlines, which a
// type line cannot hold.
func hostilePEM(p string) string {
	p = strings.ReplaceAll(p, "\n", "")
	return "-----BEGIN " + p + "-----\nAAAA\n-----END " + p + "-----\n"
}

// publicHalf is the authorized_keys line of the private key at path.
func publicHalf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // the test's own key
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.ParsePrivateKey(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(ssh.MarshalAuthorizedKey(s.PublicKey()))
}

// keepSignIn keeps a live sign-in for the server at url, from provider,
// whose id is the provider's name too.
func keepSignIn(t *testing.T, f *fixture, url, provider string, expires time.Time) {
	t.Helper()
	key, err := dpop.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	s := &client.SignIn{Server: url, Token: "tok-1", ExpiresAt: expires, Scopes: []string{"cli", "mcp"},
		Principal: provider, Provider: provider, Grant: provider, Key: key}
	if err := client.SaveSignIn(f.env[offline.EnvDataDir], s); err != nil {
		t.Fatal(err)
	}
}
