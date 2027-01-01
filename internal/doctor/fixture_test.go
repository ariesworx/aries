package doctor

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/dpop"
	"github.com/ariesworx/aries/internal/offline"
)

func TestMain(m *testing.M) {
	restore := clienttest.Isolate()
	restoreGit := clienttest.IsolateGit()
	code := m.Run()
	restoreGit()
	restore()
	os.Exit(code)
}

const testProject = "6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"

// fixture is one machine doctor runs on: a home directory, a checkout,
// the environment, and stand-ins for the server and the programs it
// runs. Its fields are set before run.
type fixture struct {
	t          *testing.T
	env        map[string]string
	home, repo string
	exe        string
	in         Input
	// dialed counts the connections access made.
	dialed atomic.Int32
	// access is what Connect answers, and refuse, when set, its refusal.
	access Access
	refuse error
	// paths are the programs on PATH, by name.
	paths map[string]string
	// fail names the programs, by their argv joined with spaces, that
	// exit non-zero.
	fail map[string]bool
	// curves, when set, are the only groups serveHTTPS's server offers.
	curves []tls.CurveID
	// kex, when set, is serveHTTPS's config's server.key_exchange.
	kex string
}

// newFixture is a machine with aries on PATH, an empty home and a
// checkout with no .aries.yaml yet, and no harness.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, env: map[string]string{}, home: t.TempDir(), repo: t.TempDir(), fail: map[string]bool{}}
	if err := os.Mkdir(filepath.Join(f.repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	if err := os.Chmod(data, 0o700); err != nil { //nolint:gosec // a directory: 0700 is owner-only
		t.Fatal(err)
	}
	f.env[offline.EnvDataDir] = data
	f.exe = filepath.Join(t.TempDir(), "aries")
	if err := os.WriteFile(f.exe, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.paths = map[string]string{"aries": f.exe, "gh": "/usr/bin/gh", "git": "/usr/bin/git"}
	f.access = Access{Principal: "alice", Session: "s-1"}
	f.in = Input{
		Dir: f.repo, Cwd: f.repo, Version: "v1.2.3", GOOS: runtime.GOOS,
		Getenv:     func(k string) string { return f.env[k] },
		Home:       func() (string, error) { return f.home, nil },
		Executable: func() (string, error) { return f.exe, nil },
		LookPath: func(name string) (string, error) {
			if p, ok := f.paths[name]; ok {
				return p, nil
			}
			return "", exec.ErrNotFound
		},
		Run: func(_ context.Context, name string, args ...string) error {
			if f.fail[strings.Join(append([]string{name}, args...), " ")] {
				return errors.New("exit status 1")
			}
			return nil
		},
		LookupHost: func(context.Context, string) ([]string, error) { return []string{"127.0.0.1"}, nil },
		Connect: func(context.Context, *client.Config) (Access, error) {
			f.dialed.Add(1)
			return f.access, f.refuse
		},
	}
	return f
}

// newClaudeFixture is newFixture run in a Claude Code session, so that
// the agent's steps report as they do to an agent, with no note for a
// harness not found.
func newClaudeFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.in.Harness = "claude-code"
	return f
}

// writeFile writes body to path, relative to root, making its directory.
func writeFile(t *testing.T, root, path, body string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil { //nolint:gosec // under the test's own temporary directory
		t.Fatal(err)
	}
	return p
}

// newKey writes an unencrypted P-384 private key to path, the type a
// server takes by default (docs/design/pqc.md §5.4), and returns its
// PEM text and its fingerprint.
func newKey(t *testing.T, path string) (pemText, fingerprint string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return writeKey(t, path, priv)
}

// newEd25519Key is newKey for an Ed25519 key, a type a server refuses
// unless crypto: legacy_signing: allow is set.
func newEd25519Key(t *testing.T, path string) (pemText, fingerprint string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return writeKey(t, path, priv)
}

// writeKey writes priv, unencrypted, to path, and returns its PEM text
// and its fingerprint.
func writeKey(t *testing.T, path string, priv crypto.Signer) (pemText, fingerprint string) {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	b := pem.EncodeToMemory(block)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return string(b), ssh.FingerprintSHA256(signer.PublicKey())
}

// server is a stand-in for an Aries server's HTTPS front.
type server struct {
	url, ca   string
	providers []string
	// reason, when set, is the reason phrase of a 502 that
	// /.well-known/aries answers with, as a proxy in front may.
	reason atomic.Pointer[string]
}

// serveHTTPS starts a stand-in server and writes a .aries.yaml naming
// it, with its CA, and a key in the checkout.
func (f *fixture) serveHTTPS(providers ...string) *server {
	f.t.Helper()
	s := &server{providers: providers}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/aries", func(w http.ResponseWriter, _ *http.Request) {
		if reason := s.reason.Load(); reason != nil {
			c, buf, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
			_, _ = buf.WriteString("HTTP/1.1 502 " + *reason + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			_ = buf.Flush()
			return
		}
		var ps []map[string]string
		for _, p := range s.providers {
			ps = append(ps, map[string]string{"name": p, "kind": "oidc"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.2.3", "transports": []string{"https"}, "auth": []string{"key", "signin"}, "providers": ps})
	})
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	if f.curves != nil {
		srv.TLS = &tls.Config{CurvePreferences: f.curves, MinVersion: tls.VersionTLS12}
	}
	srv.StartTLS()
	f.t.Cleanup(srv.Close)
	s.url = srv.URL
	s.ca = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	var kex string
	if f.kex != "" {
		kex = "  key_exchange: " + f.kex + "\n"
	}
	f.writeConfig(fmt.Sprintf("project: %s\nserver:\n  url: %s\n%s  ca: |\n    %s\nkey: id_ed25519\n",
		testProject, s.url, kex, strings.ReplaceAll(strings.TrimSpace(s.ca), "\n", "\n    ")))
	newKey(f.t, filepath.Join(f.repo, "id_ed25519"))
	return s
}

// serveSSH starts a listener that accepts and closes connections, as far
// as reach goes, and writes a .aries.yaml naming it for SSH.
func (f *fixture) serveSSH() string {
	f.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		f.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	f.t.Cleanup(func() { _ = ln.Close(); <-done })
	port := ln.Addr().(*net.TCPAddr).Port
	f.writeConfig(fmt.Sprintf("project: %s\nserver:\n  host: 127.0.0.1\n  port: %d\n  host_key: SHA256:et6CqkKsyU2BxzA7Ws+V18rXrtM9Gj6dk1/m0C5TqvU\nkey: id_ed25519\n", testProject, port))
	newKey(f.t, filepath.Join(f.repo, "id_ed25519"))
	return ln.Addr().String()
}

func (f *fixture) writeConfig(body string) {
	f.t.Helper()
	writeFile(f.t, f.repo, ".aries.yaml", body)
}

// setUpClaude writes what `aries setup claude-code --write` writes that
// doctor reads: the checkout's .mcp.json and its SessionStart hook.
func (f *fixture) setUpClaude() {
	f.t.Helper()
	writeFile(f.t, f.repo, ".mcp.json", `{"mcpServers":{"aries":{"type":"stdio","command":"aries","args":["mcp"],"env":{"ARIES_HARNESS":"claude-code"}}}}`)
	writeFile(f.t, f.repo, ".claude/settings.json", `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"aries prime --hook"}]}]}}`)
}

// run runs doctor and returns the report, its text and its JSON.
func (f *fixture) run() (*Report, string, string) {
	f.t.Helper()
	r := Run(f.t.Context(), f.in)
	var text bytes.Buffer
	r.WriteText(&text)
	b, err := json.Marshal(r)
	if err != nil {
		f.t.Fatal(err)
	}
	return r, text.String(), string(b)
}

// runReport runs doctor and returns the report alone.
func (f *fixture) runReport() *Report {
	f.t.Helper()
	r, _, _ := f.run()
	return r
}

// step is the result of the step named name, failing the test when the
// report has none.
func step(t *testing.T, r *Report, name string) Result {
	t.Helper()
	for _, s := range r.Steps {
		if s.Step == name {
			return s
		}
	}
	t.Fatalf("the report has no step %s: %+v", name, r.Steps)
	return Result{}
}

// liveSignIn keeps a sign-in for the server at url in the data
// directory, with token as its token.
func (f *fixture) keepSignIn(url, provider, token string, expires time.Time) {
	f.t.Helper()
	key, err := dpop.NewKey()
	if err != nil {
		f.t.Fatal(err)
	}
	s := &client.SignIn{Server: url, Token: token, ExpiresAt: expires, Scopes: []string{"cli", "mcp"},
		Principal: "alice", Provider: provider, Grant: "g-1", Key: key}
	if err := client.SaveSignIn(f.env[offline.EnvDataDir], s); err != nil {
		f.t.Fatal(err)
	}
}
