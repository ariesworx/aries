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
	argv := append([]string{"-C", dir, "--no-replace-objects", "-c", "protocol.ext.allow=never"}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...) //nolint:gosec // fixed binary, explicit argv, no shell
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1")
	cmd.WaitDelay = remoteWait
	ownGroup(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if ctx.Err() != nil || msg == "" {
			msg = err.Error()
			if ctx.Err() != nil {
				msg = "no answer in time"
			}
		}
		if i := strings.IndexByte(msg, '\n'); i >= 0 {
			msg = msg[:i]
		}
		return "", &gitError{msg: fmt.Sprintf("git %s: %s", subcommand(args), msg), err: err}
	}
	return out.String(), nil
}
