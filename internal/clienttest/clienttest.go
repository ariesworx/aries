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
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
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
	untrust := carry(trust)
	isolations++
	return func() {
		isolations--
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
// run as a user of their own, as a cloud worker's do (trusted, carry).
func IsolateGit() (restore func()) {
	trust := trusted()
	unset := setenv(map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1"})
	untrust := carry(trust)
	isolations++
	return func() {
		isolations--
		untrust()
		unset()
	}
}

// isolations counts the isolations in place now, whether or not their
// read of safe.directory found anything. While one is, another reads
// none: the first read the user's configuration before it moved HOME or
// left out the system's, and a second read would see only what is left,
// the system's without the user's reset of it when the first read failed.
// Only TestMain calls the two, one after the other, so it needs no lock.
var isolations int

// trusted is the directories the user's git trusts (safe.directory), as
// git reads them: the system configuration's, then the global's,
// includes followed, then any the command scope already names in
// GIT_CONFIG_COUNT's entries, and from the last empty value on, which
// resets the list in git. A value that begins `~/`, or is `~`, is
// expanded against the home it was read under, which Isolate then moves.
// It is nil when the files name none, when git is not there or does not
// answer within a few seconds, when GIT_CONFIG_COUNT is not a count,
// which git refuses whatever is added, and while another isolation is in
// place (isolations); empty, not nil, when a reset leaves none.
func trusted() []string {
	if isolations > 0 {
		return nil
	}
	n, ok := configCount()
	if !ok {
		return nil
	}
	home, _ := os.UserHomeDir()
	scopes := []string{"--global"}
	if !gitBool(os.Getenv("GIT_CONFIG_NOSYSTEM")) {
		// git config --system reads the system file whatever
		// GIT_CONFIG_NOSYSTEM says, though git itself then does not.
		scopes = []string{"--system", "--global"}
	}
	var dirs []string
	for _, scope := range scopes {
		dirs = append(dirs, readSafe(scope)...)
	}
	if len(dirs) == 0 {
		return nil // nothing in the files: the command scope is as it was
	}
	for i := range n {
		if strings.EqualFold(os.Getenv("GIT_CONFIG_KEY_"+strconv.Itoa(i)), "safe.directory") {
			dirs = append(dirs, os.Getenv("GIT_CONFIG_VALUE_"+strconv.Itoa(i)))
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if dirs[i] == "" {
			dirs = dirs[i+1:]
			break
		}
	}
	for i, d := range dirs {
		switch {
		case home == "":
		case d == "~", strings.HasPrefix(d, "~/"):
			dirs[i] = home + d[1:] // as git expands it: the home put in front, nothing cleaned
		}
	}
	return dirs
}

// configCount is GIT_CONFIG_COUNT, 0 when unset, and false when it is not
// a count or, as git refuses it then, a GIT_CONFIG_KEY_n below it is
// missing; the check stops at the first missing key, so a huge count
// costs nothing.
func configCount() (int, bool) {
	c := os.Getenv("GIT_CONFIG_COUNT")
	if c == "" {
		return 0, true
	}
	n, err := strconv.Atoi(c)
	if err != nil || n < 0 {
		return 0, false
	}
	for i := range n {
		if _, ok := os.LookupEnv("GIT_CONFIG_KEY_" + strconv.Itoa(i)); !ok {
			return 0, false
		}
	}
	return n, true
}

// readSafe is scope's safe.directory values in git's order, an empty one
// for a reset: none when the key is not set (git config exits 1), and
// none when git is not there or takes longer than a few seconds.
func readSafe(scope string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "config", scope, "--includes", "-z", "--get-all", "safe.directory") //nolint:gosec // scope is --system or --global
	// From no repository, so that only the scope's file is read.
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = time.Second // past the timeout, stop waiting for its output too
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil
	}
	// -z ends each value with a NUL, so a value with a newline in it
	// stays one value.
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}

// gitBool reports whether v is true as git reads a boolean variable:
// true, yes or on in any case, or a nonzero integer.
func gitBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "yes", "on":
		return true
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	return err == nil && n != 0
}

// carry gives git dirs, which trusted returned, in the command scope,
// and nothing else of the user's configuration: GIT_CONFIG_COUNT raised
// past the entries already there, with a GIT_CONFIG_KEY_n and
// GIT_CONFIG_VALUE_n for an empty value first, which resets what git
// read from the files (Isolate leaves the system's to git, and it would
// otherwise trust again what a global reset dropped), then one for each
// directory. git honors safe.directory from that scope as from the
// files: git 2.43 does, which a run of ./scripts as a user who does not
// own the checkout shows; this was not checked against an older git.
// Restore takes the entries away again. With nil it does nothing; with
// an empty list, which a
// reset in the files leaves, it sets the reset alone.
func carry(dirs []string) (restore func()) {
	n, ok := configCount()
	if dirs == nil || !ok {
		return func() {}
	}
	type was struct {
		v   string
		set bool
	}
	old := map[string]was{}
	put := func(k, v string) {
		cur, set := os.LookupEnv(k)
		old[k] = was{cur, set}
		_ = os.Setenv(k, v) // an empty value too: the reset is one
	}
	for i, d := range append([]string{""}, dirs...) {
		put("GIT_CONFIG_KEY_"+strconv.Itoa(n+i), "safe.directory")
		put("GIT_CONFIG_VALUE_"+strconv.Itoa(n+i), d)
	}
	put("GIT_CONFIG_COUNT", strconv.Itoa(n+1+len(dirs)))
	return func() {
		for k, w := range old {
			if w.set {
				_ = os.Setenv(k, w.v)
			} else {
				_ = os.Unsetenv(k)
			}
		}
	}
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
