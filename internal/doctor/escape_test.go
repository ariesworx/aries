package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/safetext"
)

// planted is text that would move the cursor, clear the screen and turn
// what follows right to left (U+202E, written as its UTF-8 bytes), were
// it printed raw; shown is how doctor prints it.
const (
	rlo     = "\xe2\x80\xae"
	planted = "corp\x1b[2J" + rlo + "evil"
	shown   = `corp\x1b[2J\` + "u202eevil"
)

// failingConn is a connection whose every write fails with err, so that
// a TLS handshake over it fails saying err.
type failingConn struct {
	net.Conn
	err error
}

func (c failingConn) Write([]byte) (int, error)       { return 0, c.err }
func (c failingConn) Read([]byte) (int, error)        { return 0, c.err }
func (c failingConn) Close() error                    { return nil }
func (c failingConn) SetDeadline(time.Time) error     { return nil }
func (c failingConn) SetReadDeadline(time.Time) error { return nil }
func (c failingConn) LocalAddr() net.Addr             { return &net.TCPAddr{} }
func (c failingConn) RemoteAddr() net.Addr            { return &net.TCPAddr{} }

// TestEscapesWhatItPrints plants control and bidi characters where doctor
// prints text it did not write, the server's, the network's or the file
// system's, and holds the text and the JSON to their escapes.
func TestEscapesWhatItPrints(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		step string
		set  func(f *fixture)
	}{
		{"a provider's and a workload's names", "sign-in-methods", func(f *fixture) {
			f.serveHTTPS()
			f.in.ServerInfo = func(context.Context, *client.Config) (*client.ServerInfo, error) {
				return &client.ServerInfo{Transports: []string{"https\x1b[1m"}, Providers: []client.ProviderInfo{{Name: planted, Kind: "oidc"}},
					Workloads: []client.WorkloadInfo{{Name: "ci" + rlo + "work"}}}, nil
			}
		}},
		{"a kept sign-in's provider", "sign-in-methods", func(f *fixture) {
			s := f.serveHTTPS("corp")
			f.keepSignIn(s.url, planted, "tok-1", time.Now().Add(time.Hour))
		}},
		{"a DNS error", "reach", func(f *fixture) {
			f.serveHTTPS()
			f.writeConfig("project: " + testProject + "\nserver:\n  url: https://aries.example.com\nkey: id_ed25519\n")
			f.in.LookupHost = func(context.Context, string) ([]string, error) { return nil, errors.New(planted) }
		}},
		{"a TCP error", "reach", func(f *fixture) {
			f.serveHTTPS()
			f.in.DialTCP = func(context.Context, string) (net.Conn, error) { return nil, errors.New(planted) }
		}},
		{"a TLS error", "reach", func(f *fixture) {
			f.serveHTTPS()
			f.in.DialTCP = func(context.Context, string) (net.Conn, error) { return failingConn{err: errors.New(planted)}, nil }
		}},
		{"a directory's name, in found", "config", func(f *fixture) {
			f.in.Dir, f.in.DirGiven = filepath.Join(f.repo, planted), true
		}},
		{"a directory's name, in a fix", "config", func(f *fixture) {
			writeFile(t, f.repo, planted+"/.aries.yaml", "project: "+testProject+"\n")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			tc.set(f)
			r, text, doc := f.run()
			s := step(t, r, tc.step)
			out := s.Found
			for _, fx := range s.Fixes {
				out += "\n" + fx.Fix
			}
			if !strings.Contains(out, shown) {
				t.Errorf("%s = %s %q, fixes %v, want the planted text shown as %s", tc.step, s.Status, s.Found, s.Fixes, shown)
			}
			if strings.ContainsAny(text, "\x1b"+rlo) {
				t.Errorf("text holds a raw control or bidi character:\n%q", text)
			}
			var got Report
			if err := json.Unmarshal([]byte(doc), &got); err != nil {
				t.Fatal(err)
			}
			for _, s := range got.Steps {
				if !safetext.ValidLine(s.Found) {
					t.Errorf("JSON: %s found %q holds an unsafe character", s.Step, s.Found)
				}
				for _, fx := range s.Fixes {
					if !safetext.ValidLine(fx.Fix) {
						t.Errorf("JSON: %s fix %q holds an unsafe character", s.Step, fx.Fix)
					}
				}
			}
		})
	}
}

// TestCapFound pins the cap on what a step found: cut at a space, so no
// path is cut through, and never through an escape safetext.Line wrote.
func TestCapFound(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", maxFound)
	tests := []struct {
		name, in, want string
	}{
		{"short", "a b", "a b"},
		{"at a space", "the path " + long, "the path…"},
		{"no space, an escape across the cap", safetext.Line(long[:maxFound-2] + "\x1b" + long), long[:maxFound-2] + "…"},
		{"no space, a long escape across the cap", safetext.Line(long[:maxFound-4] + rlo + long), long[:maxFound-4] + "…"},
		{"no space, an escape that fits", safetext.Line(long[:maxFound-4] + "\x1b" + long), long[:maxFound-4] + `\x1b` + "…"},
		{"no space, plain", long + "y", long + "…"},
		// A quoted path is kept whole, or left out whole: a space within
		// it is no place to cut.
		{"a quoted path across the cap, with spaces in it", "names " + strconv.Quote(long[:195]+" a b c") + " and then some more words", "names…"},
		{"a quoted path that leads, longer than the cap", strconv.Quote(long+" x") + " is one directory down; " + long,
			strconv.Quote(long+" x") + " is one directory down…"},
		{"a quoted text far longer than the cap", "found " + strconv.Quote(strings.Repeat("y ", 4*maxFound)), "found…"},
		// A checkout's path may be longer than maxQuoted: it is kept whole
		// rather than cut open.
		{"a quoted path that leads, longer than maxQuoted", strconv.Quote(strings.Repeat("d/", maxQuoted)) + " is one directory down",
			strconv.Quote(strings.Repeat("d/", maxQuoted)) + "…"},
		{"a shell word across the cap", "run aries -C '" + long[:150] + " it'\\''s " + long[:60] + "' doctor", "run aries -C…"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := capFound(tc.in); got != tc.want {
				t.Errorf("capFound(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
