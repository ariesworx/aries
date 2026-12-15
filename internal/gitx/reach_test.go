package gitx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/exectest"
)

// statusServer answers every request with code, asking for credentials
// on a 401.
func statusServer(t *testing.T, code int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if code == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="example"`)
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/example/example.git"
}

// ReachesRemote tells an origin that answers from one that cannot be
// reached, failing closed: an answer is the refs, a refusal of
// credentials, a 404 or a repository that is not there; not reached is
// only a connection that failed or ran out of time.
func TestReachesRemote(t *testing.T) {
	t.Parallel()
	origin, _ := newOrigin(t, "version: 1\n")
	for _, tc := range []struct {
		name, url string
		want      bool
	}{
		{"a working origin", origin, true},
		{"a path that is no repository", filepath.Join(t.TempDir(), "none.git"), true},
		{"401", statusServer(t, http.StatusUnauthorized), true},
		{"403", statusServer(t, http.StatusForbidden), true},
		{"404", statusServer(t, http.StatusNotFound), true},
		{"a port that resets", "http://" + clienttest.DeadPort(t) + "/example.git", false},
		{"no url", "", false},
		{"an option", "--upload-pack=touch x", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, stderr := probeRemote(t.Context(), tc.url, os.Environ()); got != tc.want {
				t.Errorf("ReachesRemote(%q) = %v, want %v; git said:\n%s", tc.url, got, tc.want, stderr)
			}
		})
	}

	t.Run("hung", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		start := time.Now()
		if ReachesRemote(ctx, "git://"+clienttest.SilentPort(t)+"/origin.git") {
			t.Errorf("ReachesRemote of an origin that never answers = true")
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("ReachesRemote of a hung origin took %v; want it bounded by the context", d)
		}
	})
}

// failureLine names what failed: ssh's refusal over git's line that
// names no cause, then git's fatal or error line, then the first.
func TestFailureLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ stderr, want string }{
		{"git@example.com: Permission denied (publickey).\nfatal: Could not read from remote repository.\n", "git@example.com: Permission denied (publickey)."},
		{"warning: x\nfatal: bad config value for 'core.compression' in .git/config\n", "fatal: bad config value for 'core.compression' in .git/config"},
		{"error: y\n", "error: y"},
		{"just this\n", "just this"},
		{"fatal: unable to access 'http://127.0.0.1:45209/example.git/': getpeername() failed with errno 107: Transport endpoint is not connected\n",
			"fatal: unable to access 'http://127.0.0.1:45209/example.git/': getpeername() failed with errno 107: Transport endpoint is not connected"},
	} {
		if got := failureLine(tc.stderr); got != tc.want {
			t.Errorf("failureLine(%q) = %q, want %q", tc.stderr, got, tc.want)
		}
	}
}

// unreached reads what git, curl and ssh say when they could not connect,
// and nothing a remote that answered says.
func TestUnreached(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		stderr string
		want   bool
	}{
		{"fatal: unable to access 'http://127.0.0.1:1/x.git/': Failed to connect to 127.0.0.1 port 1: Connection refused\n", true},
		{"fatal: unable to access 'http://127.0.0.1:1/x.git/': Recv failure: Connection reset by peer\n", true},
		// A reset between curl's connect and its getpeername, under load
		// (ar-j5ewdc3g): each phrase alone reads as not reached.
		{"fatal: unable to access 'http://127.0.0.1:45209/example.git/': getpeername() failed with errno 107: Transport endpoint is not connected\n", true},
		{"fatal: unable to access 'http://127.0.0.1:45209/example.git/': getpeername() failed\n", true},
		{"fatal: unable to access 'http://127.0.0.1:45209/example.git/': Transport endpoint is not connected\n", true},
		{"fatal: repository 'http://127.0.0.1:1/x.git/' not found\n", false},
		{"fatal: Authentication failed for 'http://127.0.0.1:1/x.git/'\n", false},
		{"fatal: unable to access 'http://127.0.0.1:1/x.git/': The requested URL returned error: 403\n", false},
	} {
		if got := unreached(tc.stderr); got != tc.want {
			t.Errorf("unreached(%q) = %v, want %v", tc.stderr, got, tc.want)
		}
	}
}

// The environment of the process cannot move the probe: an askpass
// program that waits on a window (as an editor's terminal sets one)
// does not hold it past its bound, a language other than English does
// not hide git's words from it, and no configuration reaches it, by any
// file or variable git reads one from (the third review of PR 516).
func TestReachesRemoteEnvironment(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the askpass stand-in is a shell script")
	}
	dir := t.TempDir()
	sleeper := filepath.Join(dir, "askpass")
	if err := exectest.WriteFile(sleeper, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Run("an askpass that waits", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		env := append(os.Environ(), "GIT_ASKPASS="+sleeper, "SSH_ASKPASS="+sleeper, "SSH_ASKPASS_REQUIRE=force")
		if !reachesRemote(ctx, statusServer(t, http.StatusUnauthorized), env) {
			t.Errorf("reachesRemote of a 401 with a waiting askpass = false; want the refusal read as an answer")
		}
	})

	t.Run("another language", func(t *testing.T) {
		t.Parallel()
		env := append(os.Environ(), "LANG=de_DE.UTF-8", "LANGUAGE=de", "LC_ALL=de_DE.UTF-8", "LC_MESSAGES=de_DE.UTF-8")
		if reached, stderr := probeRemote(t.Context(), "http://"+clienttest.DeadPort(t)+"/example.git", env); reached {
			t.Errorf("reachesRemote of a port that resets, in German = true; want not reached; git said:\n%s", stderr)
		}
	})

	// Each route a configuration takes rewrites the dead url to a
	// working origin: read, it would make the probe reach.
	origin, _ := newOrigin(t, "version: 1\n")
	dead := "http://" + clienttest.DeadPort(t) + "/"
	url := dead + filepath.Base(origin)
	rewrite := "[url \"" + filepath.Dir(origin) + "/\"]\n\tinsteadOf = " + dead + "\n"
	write := func(t *testing.T, path, body string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, tc := range []struct {
		name string
		env  func(t *testing.T) []string
	}{
		{"GIT_CONFIG_GLOBAL", func(t *testing.T) []string {
			return []string{"GIT_CONFIG_GLOBAL=" + write(t, filepath.Join(t.TempDir(), "config"), rewrite)}
		}},
		{"HOME", func(t *testing.T) []string {
			home := t.TempDir()
			write(t, filepath.Join(home, ".gitconfig"), rewrite)
			return []string{"HOME=" + home, "GIT_CONFIG_GLOBAL="}
		}},
		{"XDG_CONFIG_HOME", func(t *testing.T) []string {
			xdg := t.TempDir()
			write(t, filepath.Join(xdg, "git", "config"), rewrite)
			return []string{"XDG_CONFIG_HOME=" + xdg, "GIT_CONFIG_GLOBAL="}
		}},
		{"GIT_CONFIG_SYSTEM", func(t *testing.T) []string {
			return []string{"GIT_CONFIG_SYSTEM=" + write(t, filepath.Join(t.TempDir(), "config"), rewrite), "GIT_CONFIG_NOSYSTEM="}
		}},
		{"GIT_CONFIG_COUNT", func(*testing.T) []string {
			return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=url." + filepath.Dir(origin) + "/.insteadOf", "GIT_CONFIG_VALUE_0=" + dead}
		}},
		{"GIT_CONFIG_PARAMETERS", func(*testing.T) []string {
			return []string{"GIT_CONFIG_PARAMETERS='url." + filepath.Dir(origin) + "/.insteadof'='" + dead + "'"}
		}},
		{"GIT_TEMPLATE_DIR", func(t *testing.T) []string {
			tmpl := t.TempDir()
			write(t, filepath.Join(tmpl, "config"), rewrite)
			return []string{"GIT_TEMPLATE_DIR=" + tmpl}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if reached, stderr := probeRemote(t.Context(), url, append(os.Environ(), tc.env(t)...)); reached {
				t.Errorf("reachesRemote of a dead url with a rewrite in %s = true; want the configuration not read; git said:\n%s", tc.name, stderr)
			}
		})
	}
}
