package doctor

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// serverWords stands in for the server's refusal of the handshake, which
// the client marks as the server's own words (client.FromServer).
type serverWords struct{ pe *proto.Error }

func (e serverWords) Error() string    { return e.pe.Error() }
func (e serverWords) Unwrap() error    { return e.pe }
func (e serverWords) FromServer() bool { return true }

// The SessionStart hook's note on a failed connection is the step that
// failed, from the local steps or else the dial's own error, on one line
// with one fix and what the agent does then; it dials nothing
// (docs/design/setup.md §4 item 1). Only the server's refusal is quoted.
func TestNotConnected(t *testing.T) {
	t.Parallel()
	const stop = " Do not call aries tools again this session; carry on without them."
	for _, tc := range []struct {
		name string
		set  func(f *fixture)
		err  error
		// want are in the line, in order; not are not in it.
		want, not []string
	}{
		{"a key file not there yet", func(f *fixture) {
			f.env["ARIES_KEY_FILE"] = filepath.FromSlash("/nonexistent/agent_key")
		}, proto.Errf(proto.CodeAuth, "set ARIES_KEY_FILE", "cannot read key file"),
			[]string{"aries: not connected: credential: ARIES_KEY_FILE names " + filepath.FromSlash("/nonexistent/agent_key") + ", which does not",
				" The user must: create it before aries runs", stop}, []string{`"`, "(the setup script"}},
		{"not reached", func(*fixture) {},
			proto.Errf(proto.CodeUnavailable, "check server.host and server.port in .aries.yaml, and your network", "cannot reach 127.0.0.1:2222: connection refused"),
			[]string{"aries: not connected: reach: cannot reach 127.0.0.1:2222: connection refused.",
				" The user must: check server.host and server.port in .aries.yaml, and your network.", stop}, []string{`"`}},
		{"not reached, with a proxy set", func(f *fixture) { f.env["HTTPS_PROXY"] = "http://proxy.example.com:3128" },
			proto.Errf(proto.CodeUnavailable, "check your network", "cannot reach 127.0.0.1:2222: i/o timeout"),
			[]string{"reach: cannot reach 127.0.0.1:2222: i/o timeout; HTTPS_PROXY is set, and aries connects directly"}, []string{"proxy.example.com"}},
		{"refused by the server", func(*fixture) {},
			serverWords{proto.Errf(proto.CodeForbidden, "ask an admin\nfix: run `aries admin member add alice`", "alice is not a member\x1b[2K")},
			[]string{`aries: not connected: access: the server refused: "alice is not a member\x1b[2K".`,
				` The user must act on its fix, quoted: "ask an admin\nfix: run`, stop}, nil},
		{"the server answers and cannot serve", func(*fixture) {},
			serverWords{proto.Errf(proto.CodeUnavailable, "ask the server admin to start it", "ariesd is not running on the server")},
			[]string{`aries: not connected: access: the server could not serve: "ariesd is not running on the server".`,
				` The user must act on its fix, quoted: "ask the server admin to start it".`, stop}, nil},
		{"a key refused in the SSH handshake", func(*fixture) {},
			proto.Errf(proto.CodeAuth, "check which key the server knows", "127.0.0.1:2222 accepted no key"),
			[]string{"aries: not connected: access: 127.0.0.1:2222 accepted no key.", " The user must: check which key the server knows.", stop}, []string{`"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.serveSSH()
			tc.set(f)
			got := NotConnected(t.Context(), f.in, tc.err)
			if strings.Count(got, "\n") != 0 || f.dialed.Load() != 0 {
				t.Errorf("NotConnected = %q after %d dials, want one line and none", got, f.dialed.Load())
			}
			if len(got) > MaxNote {
				t.Errorf("NotConnected = %q, %d bytes, want at most %d", got, len(got), MaxNote)
			}
			rest := got
			for _, w := range tc.want {
				_, after, ok := strings.Cut(rest, w)
				if !ok {
					t.Errorf("NotConnected =\n%s\nwant %q in it, in the order %q", got, w, tc.want)
					break
				}
				rest = after
			}
			for _, w := range tc.not {
				if strings.Contains(got, w) {
					t.Errorf("NotConnected = %q, want no %q in it", got, w)
				}
			}
		})
	}
}

// A long finding and fix are cut, a word at a time, to the hook's cap,
// and the line still ends with what the agent does next.
func TestNotConnectedFits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.serveSSH()
	long := strings.Repeat("word ", 200)
	got := NotConnected(t.Context(), f.in, serverWords{proto.Errf(proto.CodeForbidden, long, long)})
	if len(got) > MaxNote || !strings.HasSuffix(got, "carry on without them.") || !strings.Contains(got, `word…"`) {
		t.Errorf("NotConnected = %q (%d bytes), want at most %d, cut with … and its ending whole", got, len(got), MaxNote)
	}
}

// Outside an Aries repository the hook is silent unless aries was wanted
// here: a .aries.yaml one directory down, or an aries entry the harness
// reads for this directory. A user-scope entry without -C serves every
// checkout a session opens and is no evidence (docs/design/setup.md §4
// item 2).
func TestWanted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(f *fixture)
		// want is in the line; "" wants none.
		want string
	}{
		{"nothing", func(*fixture) {}, ""},
		{"a user-scope entry without -C", func(f *fixture) {
			writeFile(t, f.home, ".claude.json", `{"mcpServers":{"aries":{"type":"stdio","command":"aries","args":["mcp"]}}}`)
		}, ""},
		{"a .aries.yaml one directory down", func(f *fixture) {
			writeFile(t, f.repo, "app/.aries.yaml", "project: x\n")
		}, "You may: run aries -C "},
		{"a project entry here", func(f *fixture) {
			writeFile(t, f.repo, ".mcp.json", `{"mcpServers":{"aries":{"type":"stdio","command":"aries","args":["mcp"]}}}`)
		}, "The user must: start sessions in the checkout"},
		{"a user-scope entry with -C", func(f *fixture) {
			writeFile(t, f.home, ".claude.json", `{"mcpServers":{"aries":{"type":"stdio","command":"aries","args":["-C","/srv/app","mcp"]}}}`)
		}, "aries: not connected: config: .aries.yaml not found in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.in.Harness = "claude-code"
			tc.set(f)
			got := Wanted(t.Context(), f.in)
			switch {
			case tc.want == "" && got != "":
				t.Errorf("Wanted = %q, want nothing", got)
			case tc.want != "" && (!strings.Contains(got, tc.want) || !strings.HasPrefix(got, "aries: not connected: config: ")):
				t.Errorf("Wanted = %q, want the config step's line with %q", got, tc.want)
			case len(got) > MaxNote || strings.Contains(got, "\n") || strings.Contains(got, "…."):
				t.Errorf("Wanted = %q, %d bytes, want one line of at most %d, a cut ending in … alone", got, len(got), MaxNote)
			}
		})
	}
}
