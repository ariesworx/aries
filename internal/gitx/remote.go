package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	if url == "" || strings.HasPrefix(url, "-") {
		return RemoteFile{}, errors.New("no url of origin to read from")
	}
	if strings.HasPrefix(branch, "-") {
		return RemoteFile{}, fmt.Errorf("not a branch: %q", branch)
	}
	want := "HEAD"
	args := []string{"ls-remote", "--symref", url, "HEAD"}
	if branch != "" {
		want = "refs/heads/" + branch
		args = []string{"ls-remote", url, want}
	}
	out, err := remoteGit(ctx, dir, args...)
	if err != nil {
		return RemoteFile{}, err
	}
	f := RemoteFile{Branch: branch}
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
		return RemoteFile{}, fmt.Errorf("origin has no %s", want)
	case !isHash(f.Commit):
		return RemoteFile{}, fmt.Errorf("origin named %q for %s, which is no commit's hash", f.Commit, want)
	case f.Branch == "":
		return RemoteFile{}, errors.New("origin names no default branch")
	}
	if !hasCommit(ctx, dir, f.Commit) {
		// A URL, not a remote's name, and a refspec with no destination:
		// git writes the objects and no ref.
		if _, err := remoteGit(ctx, dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head",
			"--no-recurse-submodules", "--no-auto-gc", url, "refs/heads/"+f.Branch); err != nil {
			return RemoteFile{}, err
		}
		if !hasCommit(ctx, dir, f.Commit) {
			return RemoteFile{}, fmt.Errorf("origin's %s moved while it was read", f.Branch)
		}
	}
	entry, err := remoteGit(ctx, dir, "ls-tree", "-z", f.Commit, "--", path)
	if err != nil {
		return RemoteFile{}, err
	}
	if entry == "" {
		return f, nil
	}
	data, err := remoteGit(ctx, dir, "cat-file", "blob", f.Commit+":"+path)
	if err != nil {
		return RemoteFile{}, err
	}
	f.Data, f.Present = []byte(data), true
	return f, nil
}

// isHash reports whether s is a full SHA-1 or SHA-256 object name.
func isHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}

// hasCommit reports whether dir's objects hold the commit hash, replace
// refs off.
func hasCommit(ctx context.Context, dir, hash string) bool {
	_, err := remoteGit(ctx, dir, "cat-file", "-e", hash+"^{commit}")
	return err == nil
}

// remoteWait is how long a git ReadRemoteFile ran may hold its output
// open once ctx has ended it: a transport it started (ssh, a remote
// helper) may outlive it.
const remoteWait = time.Second

// remoteGit runs git in dir as ReadRemoteFile does: replace refs off, no
// prompt for credentials, no ext:: transport whatever the configuration
// says, standard input empty, on Unix in a process group of its own that
// ctx's end kills whole (ownGroup), and its output read for no longer
// than ctx and remoteWait allow.
func remoteGit(ctx context.Context, dir string, args ...string) (string, error) {
	out, _, err := runRemoteGit(ctx, dir, append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1"), args...)
	return out, err
}

// runRemoteGit is remoteGit with the environment given, returning git's
// whole standard error beside the error, whose message is the line of it
// that says what failed.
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
// the first "fatal:" or "error:" line, else the first line.
func failureLine(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for _, l := range lines {
		if strings.HasPrefix(l, "fatal:") || strings.HasPrefix(l, "error:") {
			return strings.TrimSpace(l)
		}
	}
	return strings.TrimSpace(lines[0])
}

// ReachesRemote reports whether the repository at url answers a `git
// ls-remote` run with no git configuration at all: none of the system's
// or the user's (GIT_CONFIG_NOSYSTEM, GIT_CONFIG_GLOBAL set to the null
// device), no GIT_CONFIG_* or repository variable from the environment,
// and in an empty repository made for it in a temporary directory and
// removed after, so no checkout's either. An answer is the refs, or a
// refusal of credentials (an HTTP 401 or 403, "Authentication failed",
// "could not read Username" with prompts off, ssh's "Permission
// denied"): the server was reached. Not reached is anything else, a
// name that does not resolve, a connection refused or timed out, TLS
// that fails. A session's start runs it when the read through the
// checkout's configuration failed, to tell a configuration that broke
// the read from an origin that is away (docs/design/guard.md, As built:
// the snapshot read from origin).
func ReachesRemote(ctx context.Context, url string) bool {
	if url == "" || strings.HasPrefix(url, "-") {
		return false
	}
	dir, err := os.MkdirTemp("", "aries-probe-")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env := cleanGitEnv(os.Environ())
	if _, _, err := runRemoteGit(ctx, dir, env, "init", "-q"); err != nil {
		return false
	}
	_, stderr, err := runRemoteGit(ctx, dir, env, "ls-remote", "--symref", url, "HEAD")
	return err == nil || ctx.Err() == nil && credentialsRefused(stderr)
}

// credentialsRefused reports whether git's standard error says the
// server answered by refusing the credentials sent, or asked for some.
func credentialsRefused(stderr string) bool {
	for _, s := range []string{"Authentication failed", "could not read Username", "could not read Password",
		"The requested URL returned error: 401", "The requested URL returned error: 403", "Permission denied ("} {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return false
}

// cleanGitEnv is env without what makes git read a configuration or a
// repository other than its own (GIT_CONFIG_*, GIT_DIR and the like),
// with the system's and the user's configuration off, no prompt and
// replace refs off.
func cleanGitEnv(env []string) []string {
	out := make([]string, 0, len(env)+4)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, "GIT_CONFIG"), k == "GIT_DIR", k == "GIT_WORK_TREE", k == "GIT_COMMON_DIR",
			k == "GIT_INDEX_FILE", k == "GIT_OBJECT_DIRECTORY", k == "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			k == "GIT_NAMESPACE", k == "GIT_CEILING_DIRECTORIES", k == "GIT_DISCOVERY_ACROSS_FILESYSTEM":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1")
}
