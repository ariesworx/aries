package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// RemoteFile is a file as a branch of a remote repository has it now.
type RemoteFile struct {
	// Branch is the branch's name, without refs/heads/.
	Branch string
	// Commit is the commit the server named for the branch.
	Commit string
	// Data is the file's bytes, and Present whether the commit has it.
	Data    []byte
	Present bool
}

// ReadRemoteFile reads the file at path, slash-separated from the
// repository's top, from the commit that the repository at url names
// for branch now, or for its default branch when branch is "", into the
// repository at dir. It trusts no name in dir: one `git ls-remote` asks
// the server which commit (and, for "", which branch), a commit dir
// lacks is fetched from url into dir's objects with no ref written, not
// even FETCH_HEAD, and the file is read by the commit's hash with
// replace refs off. An agent can move or shadow every local name of
// origin/main, and origin/HEAD, with the git commands a policy allows
// (docs/design/guard.md, As built: the snapshot read from origin); it
// cannot change what a hash names. ctx bounds every git it runs, which
// never prompts and reads no input.
func ReadRemoteFile(ctx context.Context, dir, url, branch, path string) (RemoteFile, error) {
	return readRemoteFile(ctx, os.Environ(), dir, url, branch, path)
}

// readRemoteFile is ReadRemoteFile from the process environment env.
func readRemoteFile(ctx context.Context, env []string, dir, url, branch, path string) (RemoteFile, error) {
	c, err := readRemoteCommit(ctx, env, dir, url, branch)
	if err != nil {
		return RemoteFile{}, err
	}
	f := RemoteFile{Branch: c.Branch, Commit: c.Commit}
	f.Data, f.Present, err = fileAt(ctx, env, dir, c.Commit, path)
	if err != nil {
		return RemoteFile{}, err
	}
	return f, nil
}

// RemoteCommit is the commit a branch of a remote repository names now.
type RemoteCommit struct {
	// Branch is the branch's name, without refs/heads/.
	Branch string
	// Commit is the commit the server named for the branch, a full hash,
	// which dir's objects then hold.
	Commit string
}

// ReadRemoteCommit is ReadRemoteFile's first half: the commit that the
// repository at url names for branch now, or for its default branch
// when branch is "", asked of the server with one `git ls-remote` and
// fetched into dir's objects, when dir lacks it, with no ref written.
// Read its files with FileAt, by the hash: what a dispatcher's run is
// based on, and what it reads its inputs from, is then one commit that
// no local name, which an agent can move or shadow, chose
// (docs/design/dispatcher.md, As built: inputs read from origin).
func ReadRemoteCommit(ctx context.Context, dir, url, branch string) (RemoteCommit, error) {
	return readRemoteCommit(ctx, os.Environ(), dir, url, branch)
}

// FileAt reads the file at path, slash-separated from the repository's
// top, from commit, a full hash dir's objects hold, with replace refs
// off; present is whether the commit has it. A name that is not a hash
// is refused: a name is what an agent can move.
func FileAt(ctx context.Context, dir, commit, path string) (data []byte, present bool, err error) {
	return fileAt(ctx, os.Environ(), dir, commit, path)
}

// fileAt is FileAt from the process environment env.
func fileAt(ctx context.Context, env []string, dir, commit, path string) ([]byte, bool, error) {
	if !isHash(commit) {
		return nil, false, fmt.Errorf("not a commit's hash: %q", commit)
	}
	env = quietGitEnv(env)
	entry, _, err := runRemoteGit(ctx, dir, env, "ls-tree", "-z", commit, "--", path)
	if err != nil {
		return nil, false, err
	}
	if entry == "" {
		return nil, false, nil
	}
	data, _, err := runRemoteGit(ctx, dir, env, "cat-file", "blob", commit+":"+path)
	if err != nil {
		return nil, false, err
	}
	return []byte(data), true, nil
}

// readRemoteCommit is ReadRemoteCommit from the process environment env.
func readRemoteCommit(ctx context.Context, env []string, dir, url, branch string) (RemoteCommit, error) {
	if url == "" || strings.HasPrefix(url, "-") {
		return RemoteCommit{}, errors.New("no url of origin to read from")
	}
	if strings.HasPrefix(branch, "-") {
		return RemoteCommit{}, fmt.Errorf("not a branch: %q", branch)
	}
	env = quietGitEnv(env)
	git := func(args ...string) (string, string, error) { return runRemoteGit(ctx, dir, env, args...) }
	if err := remoteNamedFor(git, url); err != nil {
		if ctx.Err() != nil {
			// The bound ended it: not the configuration's doing.
			return RemoteCommit{}, &TransportError{TimedOut: true, Err: err}
		}
		return RemoteCommit{}, err
	}
	want := "HEAD"
	args := []string{"ls-remote", "--symref", url, "HEAD"}
	if branch != "" {
		want = "refs/heads/" + branch
		args = []string{"ls-remote", url, want}
	}
	out, stderr, err := git(args...)
	if err != nil {
		return RemoteCommit{}, &TransportError{Fetch: false, TimedOut: ctx.Err() != nil, Stderr: stderr, Err: err}
	}
	f := RemoteCommit{Branch: branch}
	for _, line := range strings.Split(out, "\n") {
		left, name, ok := strings.Cut(line, "\t")
		if !ok || name != want {
			continue
		}
		if ref, sym := strings.CutPrefix(left, "ref: "); sym {
			if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok && b != "" && !strings.HasPrefix(b, "-") {
				f.Branch = b
			}
			continue
		}
		f.Commit = left
	}
	switch {
	case f.Commit == "":
		return RemoteCommit{}, fmt.Errorf("origin has no %s", want)
	case !isHash(f.Commit):
		return RemoteCommit{}, fmt.Errorf("origin named %q for %s, which is no commit's hash", f.Commit, want)
	case f.Branch == "":
		return RemoteCommit{}, errors.New("origin names no default branch")
	}
	hasCommit := func() bool {
		_, _, err := git("cat-file", "-e", f.Commit+"^{commit}")
		return err == nil
	}
	if !hasCommit() {
		// A URL, not a remote's name, and a refspec with no destination:
		// git writes the objects and no ref.
		if _, stderr, err := git("fetch", "--quiet", "--no-tags", "--no-write-fetch-head",
			"--no-recurse-submodules", "--no-auto-gc", url, "refs/heads/"+f.Branch); err != nil {
			return RemoteCommit{}, &TransportError{Fetch: true, TimedOut: ctx.Err() != nil, Stderr: stderr, Err: err}
		}
		if !hasCommit() {
			return RemoteCommit{}, fmt.Errorf("origin's %s moved while it was read", f.Branch)
		}
	}
	return f, nil
}

// remoteNamedFor returns a ConfigError where git would take url for a
// remote's name and read that remote instead: git looks a url it is
// given up as a remote first, so a remote named for url gives the read
// its own url, upload-pack and proxy (the fourth and fifth reviews of
// PR 516). It looks where git does: the configuration's remote.NAME.*,
// as `git config` lists it from every file, include and variable git
// reads (a listing that fails is a ConfigError too, since the read would
// fail alike), and, for a url git could take for a remote's nickname
// (one with no /), the legacy files remotes/NAME and branches/NAME in
// the repository's common git directory, which `git config` does not
// list; anything there but nothing at all is refused.
func remoteNamedFor(git func(...string) (string, string, error), url string) error {
	keys, _, err := git("config", "--name-only", "--get-regexp", `^remote\.`)
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit) && exit.ExitCode() == 1: // no remote.* at all
	default:
		return &ConfigError{Unread: err}
	}
	for _, k := range strings.Split(strings.TrimSpace(keys), "\n") {
		if name, ok := strings.CutPrefix(k, "remote."); ok {
			if i := strings.LastIndexByte(name, '.'); i >= 0 && name[:i] == url {
				return &ConfigError{Setting: k}
			}
		}
	}
	if strings.ContainsAny(url, `/\`) {
		return nil
	}
	common, _, err := git("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return &ConfigError{Unread: err}
	}
	common = strings.TrimSpace(common)
	for _, legacy := range []string{"remotes", "branches"} {
		if _, err := os.Lstat(filepath.Join(common, legacy, url)); !errors.Is(err, fs.ErrNotExist) {
			return &ConfigError{Setting: legacy + "/" + url}
		}
	}
	return nil
}

// TransportError is ReadRemoteFile's failure in git's talk with the
// remote: its ls-remote, or (Fetch) its fetch of a commit the checkout
// lacks, after the ls-remote answered. TimedOut says the context ended
// it; Stderr is git's whole standard error. ReadRemoteFile's checks of
// the url and the branch, which run before git, return other errors, as
// do failures after the remote answered.
type TransportError struct {
	Fetch, TimedOut bool
	Stderr          string
	Err             error
}

func (e *TransportError) Error() string { return e.Err.Error() }

func (e *TransportError) Unwrap() error { return e.Err }

// ConfigError is a git configuration ReadRemoteFile would not read
// through: Setting names a remote whose name is the url read, which git
// would take for the url (the fourth review of PR 516), or Unread is why
// git could not list the configuration.
type ConfigError struct {
	Setting string
	Unread  error
}

func (e *ConfigError) Error() string {
	if e.Unread != nil {
		return e.Unread.Error()
	}
	return "git's configuration names a remote for origin's url: " + e.Setting
}

func (e *ConfigError) Unwrap() error { return e.Unread }

// Failure is why ReadRemoteFile could not read: what a session's start
// does next turns on it (docs/design/guard.md, As built: the snapshot
// read from origin).
type Failure int

const (
	// Unreached is a remote that cannot be reached with no configuration
	// either: a name that does not resolve, a connection refused, reset
	// or timed out, TLS that fails.
	Unreached Failure = iota
	// Broken is a read through the checkout's configuration that failed
	// while the remote answers one with none.
	Broken
	// Slow is an ls-remote that answered and a fetch that ran out of time.
	Slow
	// Unusable is a remote that answered with what cannot be read (no
	// default branch, a branch that moved, a commit without the file's
	// tree).
	Unusable
)

// Classify says why ReadRemoteFile, reading from url, failed with err,
// failing closed. A ConfigError is Broken. A transport failure is
// Unreached only where both reads say they could not connect: the read
// with no configuration (ReachesRemote, which ctx bounds: give it a
// time of its own) does not reach the remote, and the configured read
// timed out or its own words are a connection's failure. Without the
// second test, a remote the probe cannot reach but the checkout's own
// ssh can (a host alias, a ProxyJump, ssh on port 443) would let any
// setting that broke the configured read pass for an origin that is
// away (the fourth review of PR 516).
func Classify(ctx context.Context, url string, err error) Failure {
	return classify(ctx, url, err, os.Environ())
}

// classify is Classify from the process environment env.
func classify(ctx context.Context, url string, err error, env []string) Failure {
	var te *TransportError
	var ce *ConfigError
	switch {
	case errors.As(err, &ce):
		return Broken
	case !errors.As(err, &te):
		return Unusable
	case te.Fetch && te.TimedOut:
		return Slow
	case reachesRemote(ctx, url, env):
		return Broken
	case te.TimedOut || unreached(te.Stderr):
		return Unreached
	}
	return Broken
}

// isHash reports whether s is a full SHA-1 or SHA-256 object name.
func isHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}

// remoteWait is how long a git ReadRemoteFile ran may hold its output
// open once ctx has ended it: a transport it started (ssh, a remote
// helper) may outlive it.
const remoteWait = time.Second

// quietGitEnv is env for ReadRemoteFile's git: GIT_TERMINAL_PROMPT=0, so
// git's own prompt asks no one; LC_ALL=C and no LANG, LANGUAGE or
// LC_MESSAGES, so that git's messages, which Classify reads, are its
// English ones; and replace refs off. A person's askpass program
// (GIT_ASKPASS, SSH_ASKPASS, core.askPass) stays: an editor's terminal
// supplies a private origin's credentials through one, which this read
// is bounded around; the probe drops them (cleanGitEnv).
func quietGitEnv(env []string) []string {
	out := make([]string, 0, len(env)+3)
	for _, kv := range env {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "GIT_TERMINAL_PROMPT", "GIT_NO_REPLACE_OBJECTS", "LANG", "LANGUAGE", "LC_ALL", "LC_MESSAGES":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GIT_NO_REPLACE_OBJECTS=1")
}

// runRemoteGit runs git in dir with the environment env: replace refs
// off, no ext:: transport whatever the configuration says, standard
// input empty, on Unix in a process group of its own that ctx's end kills
// whole (ownGroup), and its output read for no longer than ctx and
// remoteWait allow. It returns git's whole standard error beside the
// error, whose message is the line of it that says what failed.
func runRemoteGit(ctx context.Context, dir string, env []string, args ...string) (stdout, stderr string, err error) {
	argv := append([]string{"-C", dir, "--no-replace-objects", "-c", "protocol.ext.allow=never"}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...) //nolint:gosec // fixed binary, explicit argv, no shell
	cmd.Env = env
	cmd.WaitDelay = remoteWait
	ownGroup(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := failureLine(errb.String())
		switch {
		case ctx.Err() != nil:
			msg = "no answer in time"
		case msg == "":
			msg = err.Error()
		}
		return "", errb.String(), &gitError{msg: fmt.Sprintf("git %s: %s", subcommand(args), msg), err: err}
	}
	return out.String(), errb.String(), nil
}

// failureLine is the line of git's standard error that says what failed:
// ssh's refusal of the key ("Permission denied (publickey)."), which git
// follows with a fatal line that names no cause, else the first "fatal:"
// or "error:" line, else the first line.
func failureLine(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for _, l := range lines {
		if strings.Contains(l, "Permission denied (") {
			return strings.TrimSpace(l)
		}
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "fatal:") || strings.HasPrefix(l, "error:") {
			return strings.TrimSpace(l)
		}
	}
	return strings.TrimSpace(lines[0])
}

// ReachesRemote reports whether the repository at url answers a `git
// ls-remote` run with no git configuration at all (cleanGitEnv: none of
// the system's or the user's, no GIT_CONFIG_* or repository variable,
// no askpass, ssh in batch mode with no configuration of its own), in an
// empty repository made with no template in a temporary directory and
// removed after, so no checkout's either. It fails closed: the remote
// was not reached only when the context ended the read, or git says it
// could not connect (unreachedLine: a name that does not resolve, a
// connection refused, reset, closed or timed out, TLS that fails).
// Anything else is an answer, the refs, a refusal of credentials, a 404
// or "repository not found". A session's start runs it when the read
// through the checkout's configuration failed, to tell a configuration
// that broke the read from an origin that is away (docs/design/guard.md,
// As built: the snapshot read from origin).
func ReachesRemote(ctx context.Context, url string) bool {
	return reachesRemote(ctx, url, os.Environ())
}

// reachesRemote is ReachesRemote from the process environment env.
func reachesRemote(ctx context.Context, url string, env []string) bool {
	reached, _ := probeRemote(ctx, url, env)
	return reached
}

// probeRemote is reachesRemote with git's standard error, which a test
// prints when the answer is not the one it wants.
func probeRemote(ctx context.Context, url string, env []string) (reached bool, stderr string) {
	if url == "" || strings.HasPrefix(url, "-") {
		return false, ""
	}
	dir, err := os.MkdirTemp("", "aries-probe-")
	if err != nil {
		return false, ""
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env = cleanGitEnv(env)
	if _, stderr, err := runRemoteGit(ctx, dir, env, "init", "-q", "--template="); err != nil {
		return false, stderr
	}
	_, stderr, err = runRemoteGit(ctx, dir, env, "ls-remote", "--symref", url, "HEAD")
	return err == nil || ctx.Err() == nil && !unreached(stderr), stderr
}

// unreachedLines are what git, curl and ssh say, in English (LC_ALL=C),
// when they could not connect to a remote: they did not reach it.
var unreachedLines = []string{
	"Could not resolve host", "Could not resolve hostname", "Couldn't resolve host",
	"Connection refused", "Connection timed out", "Connection reset", "Connection closed",
	"Failed to connect", "Operation timed out", "Network is unreachable", "No route to host",
	"Empty reply from server", "Recv failure", "Send failure",
	// curl, when the peer reset the connection between its connect and
	// its getpeername: "getpeername() failed with errno 107: Transport
	// endpoint is not connected" (ar-j5ewdc3g).
	"getpeername() failed", "Transport endpoint is not connected",
	"CONNECT tunnel failed", "Could not resolve proxy", "Proxy CONNECT aborted",
	"SSL certificate problem", "SSL_connect", "SSL_ERROR", "SSL routines", "TLS connect error",
	"gnutls_handshake", "schannel:", "SEC_E_",
	"unable to connect", "kex_exchange_identification", "ssh_exchange_identification",
}

// unreached reports whether git's standard error says it could not
// connect to the remote.
func unreached(stderr string) bool {
	for _, s := range unreachedLines {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return false
}

// probeSSH is the ssh a probe runs: no configuration of the user's, in
// batch mode, so that it asks no one for a passphrase or a host key, and
// trusting whatever host answers, since an answer is all a probe asks.
// The null file is written /dev/null on every system: the ssh Git for
// Windows runs is MSYS's, which reads that name, and could read NUL as
// a file of that name.
const probeSSH = "ssh -F /dev/null -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null"

// cleanGitEnv is env for a git that reads no configuration and no
// repository but its own, and waits on no one: without GIT_CONFIG_*,
// GIT_DIR and the like, GIT_TEMPLATE_DIR, git's ssh and proxy programs,
// and GIT_ASKPASS and SSH_ASKPASS, which GIT_TERMINAL_PROMPT=0 does not
// stop (an editor's terminal sets one to a program that waits on a
// window), with SSH_ASKPASS_REQUIRE=never, the system's and the user's
// configuration off, ssh as probeSSH, and as quietGitEnv has it.
func cleanGitEnv(env []string) []string {
	out := make([]string, 0, len(env)+6)
	for _, kv := range quietGitEnv(env) {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, "GIT_CONFIG"), k == "GIT_DIR", k == "GIT_WORK_TREE", k == "GIT_COMMON_DIR",
			k == "GIT_INDEX_FILE", k == "GIT_OBJECT_DIRECTORY", k == "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			k == "GIT_NAMESPACE", k == "GIT_CEILING_DIRECTORIES", k == "GIT_DISCOVERY_ACROSS_FILESYSTEM",
			k == "GIT_TEMPLATE_DIR", k == "GIT_SSH", k == "GIT_SSH_COMMAND", k == "GIT_SSH_VARIANT", k == "GIT_PROXY_COMMAND",
			k == "GIT_ASKPASS", k == "SSH_ASKPASS", k == "SSH_ASKPASS_REQUIRE":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_SSH_COMMAND="+probeSSH,
		"SSH_ASKPASS_REQUIRE=never")
}
