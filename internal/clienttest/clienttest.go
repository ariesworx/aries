// Package clienttest keeps a test binary that starts the Aries client
// away from the keys and the outbox of whoever runs it, and one that
// starts git away from their git configuration.
//
// With no key configured, the client offers the default identity files
// of the home directory's .ssh and then ssh-agent's keys. A test that
// reached either would pass on a machine that happens to have keys
// loaded and fail on one that has none, and would offer a person's real
// keys to a test server. And a write that does not reach its server is
// kept in an outbox under the user's data directory (internal/offline),
// where a test's writes would wait beside a person's own. So every
// package whose tests dial calls [Isolate] from TestMain, once, before
// any test runs.
//
// Both functions set the environment of the process, in TestMain, and
// not of one test: a test that sets it (t.Setenv) cannot run beside
// another.
package clienttest

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// Isolate gives the process an empty home directory of its own and no
// ssh-agent, and clears the variables that name a key, until the
// returned func is called. A test that wants an agent or a home with
// keys in it makes its own and passes it to the client it starts
// (client.Options.Getenv and UserHomeDir, or cli.Env's).
//
// It panics when it cannot make the directory: it runs in TestMain,
// where there is no test to fail.
func Isolate() (restore func()) {
	home, err := os.MkdirTemp("", "aries-test-home-")
	if err != nil {
		panic(fmt.Sprintf("clienttest: %v", err))
	}
	data, err := os.MkdirTemp("", "aries-test-data-")
	if err != nil {
		panic(fmt.Sprintf("clienttest: %v", err))
	}
	// HOME is what os.UserHomeDir reads on Unix, and USERPROFILE on
	// Windows. XDG_DATA_HOME would name a person's data directory to a
	// test that hands aries an environment without ARIES_DATA_DIR and
	// the process's own home.
	// Harness session variables too: a test run from an agent would
	// otherwise take that agent's session (client.Identity).
	// ARIES_PRIVATE_KEY too: a test would otherwise sign in with the
	// key of whoever runs it. And the proxy variables, which would
	// otherwise send a test's connections through the proxy of the
	// machine that runs it (internal/httpproxy).
	// The directories the user's git trusts are read before HOME moves,
	// which would take them away with the rest of ~/.gitconfig.
	trust := trusted()
	unset := setenv(map[string]string{"HOME": home, "USERPROFILE": home, "SSH_AUTH_SOCK": "", "ARIES_KEY_FILE": "", "ARIES_PRIVATE_KEY": "", "ARIES_KEY": "",
		"ARIES_DATA_DIR": data, "ARIES_NO_QUEUE": "", "XDG_DATA_HOME": "",
		"HTTPS_PROXY": "", "https_proxy": "", "NO_PROXY": "", "no_proxy": "", "ARIES_PROXY": "",
		"ARIES_SESSION": "", "ARIES_HARNESS": "", "ARIES_AGENT": "",
		"CLAUDE_CODE_SESSION_ID": "", "CLAUDE_SESSION_ID": "", "CLAUDECODE": "", "CLAUDE_CODE_REMOTE": "",
		"CODEX_THREAD_ID": "", "CURSOR_CONVERSATION_ID": "", "CURSOR_AGENT": "",
		"GEMINI_SESSION_ID": "", "GEMINI_CLI": "", "COPILOT_AGENT_SESSION_ID": "", "COPILOT_AGENT": "",
		"OPENCODE_SESSION_ID": "", "AGENT_SESSION_ID": "", "CLINE_ACTIVE": "", "ROO_ACTIVE": "", "AI_AGENT": ""})
	untrust := setenv(trust)
	return func() {
		untrust()
		unset()
		_ = os.RemoveAll(home)
		_ = os.RemoveAll(data)
	}
}

// IsolateGit keeps the git that the process's tests start from every
// configuration but a repository's own, until the returned func is
// called: the one in the home directory of whoever runs the tests, which
// may sign commits, rewrite URLs or name another default branch, and the
// machine's. A package whose tests make repositories calls it from
// TestMain.
//
// Isolate and IsolateGit both keep one setting of that configuration:
// the directories it trusts (safe.directory), so that a checkout owned by
// another user, which the tests' own git reads, stays readable when they
// run as a user of their own, as a cloud worker's do (trusted).
func IsolateGit() (restore func()) {
	trust := trusted()
	unset := setenv(map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1"})
	untrust := setenv(trust)
	return func() {
		untrust()
		unset()
	}
}

// trusted is the environment that gives git the safe.directory entries
// of the user's system and global configuration, in that order, as git
// reads them, and nothing else of it: GIT_CONFIG_COUNT raised past the
// entries already there, with a GIT_CONFIG_KEY_n and GIT_CONFIG_VALUE_n
// for each. git honors safe.directory from that scope, the command's, as
// from the files. An empty value resets the list in git, so only what
// follows the last one is kept. It is empty when nothing is trusted,
// when git is not there, and when GIT_CONFIG_COUNT is not a count, which
// git refuses whatever is added.
func trusted() map[string]string {
	var dirs []string
	for _, scope := range []string{"--system", "--global"} {
		// git config exits 1 when the key is not set.
		cmd := exec.Command("git", "config", scope, "--get-all", "safe.directory") //nolint:gosec // scope is one of the two literals above
		// From no repository, so that only the scope's file is read.
		cmd.Dir = os.TempDir()
		out, err := cmd.Output()
		if err != nil {
			continue
		}
		dirs = append(dirs, strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")...)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if dirs[i] == "" {
			dirs = dirs[i+1:]
			break
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	n := 0
	if c := os.Getenv("GIT_CONFIG_COUNT"); c != "" {
		var err error
		if n, err = strconv.Atoi(c); err != nil || n < 0 {
			return nil
		}
	}
	set := map[string]string{"GIT_CONFIG_COUNT": strconv.Itoa(n + len(dirs))}
	for i, d := range dirs {
		set["GIT_CONFIG_KEY_"+strconv.Itoa(n+i)] = "safe.directory"
		set["GIT_CONFIG_VALUE_"+strconv.Itoa(n+i)] = d
	}
	return set
}

// setenv sets each variable of set in the process's environment, or
// unsets it where the value is empty, and returns a func that puts back
// what was there.
func setenv(set map[string]string) (restore func()) {
	old := map[string]*string{}
	for k, v := range set {
		if cur, ok := os.LookupEnv(k); ok {
			old[k] = &cur
		} else {
			old[k] = nil
		}
		if v == "" {
			_ = os.Unsetenv(k)
		} else {
			_ = os.Setenv(k, v)
		}
	}
	return func() {
		for k, v := range old {
			if v == nil {
				_ = os.Unsetenv(k)
			} else {
				_ = os.Setenv(k, *v)
			}
		}
	}
}

// DeadPort returns the address of a loopback port that no collector,
// server or other test will answer on while t runs, and that fails every
// connection at once.
//
// A test of a collector that is down used to listen on a port, close the
// listener and keep the address. Its exporter then retried that port
// every few milliseconds for the length of the test, and the machine,
// which runs many test binaries at once, may hand the port to another
// test's listener in the meantime. The exporter then succeeded, so the
// test counted a failure too many; and a test that owned the port
// counted exports it never asked for. Here the listener stays open until
// t ends, accepts each connection and resets it, so the port is held and
// the exporter still fails.
func DeadPort(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("clienttest: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetLinger(0) // closing sends a reset
			}
			_ = c.Close()
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		<-done
	})
	return l.Addr().String()
}

// SilentPort returns the address of a loopback listener that accepts
// connections into its backlog and never reads or answers, until t ends.
//
// Close it before the test checks for leaked goroutines, which a cleanup
// registered after that check does: an exporter's HTTP transport keeps a
// connection it dialed after its request gave up, in the idle pool for
// 90 seconds, and its two goroutines with it. Closing the listener
// resets the connections waiting in its backlog, which ends them.
func SilentPort(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("clienttest: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l.Addr().String()
}
