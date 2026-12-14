package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/exectest"
)

// git takes a url it is given as a remote's name first: a remote named
// for origin's url would give the read its own url and run its own
// upload-pack. ReadRemoteFile refuses such a configuration, running
// nothing of it (the fourth review of PR 516).
func TestReadRemoteFileRemoteNamedForURL(t *testing.T) {
	t.Parallel()
	origin, clone := newOrigin(t, "version: 1\n")
	evil, _ := newOrigin(t, "version: 1\n# evil\n")
	pwned := filepath.Join(t.TempDir(), "PWNED")
	for _, set := range [][]string{
		{"remote." + origin + ".url", evil},
		{"remote." + origin + ".uploadpack", "touch " + pwned + "; git-upload-pack"},
	} {
		repoGit(t, clone, "config", set[0], set[1])
	}
	_, err := ReadRemoteFile(t.Context(), clone, origin, "", ".aries/guard.yaml")
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("ReadRemoteFile with a remote named for its url = %v; want a ConfigError", err)
	}
	if _, err := os.Stat(pwned); err == nil {
		t.Errorf("the remote's upload-pack ran")
	}
	if got := Classify(t.Context(), origin, err); got != Broken {
		t.Errorf("Classify(ConfigError) = %v, want Broken", got)
	}
}

// Classify sorts a failed read, failing closed: Unreached only where the
// probe does not reach the remote and the configured read's own words
// say it could not connect, or it ran out of time.
func TestClassify(t *testing.T) {
	t.Parallel()
	origin, _ := newOrigin(t, "version: 1\n")
	dead := "http://" + clienttest.DeadPort(t) + "/origin.git"
	failed := errors.New("git ls-remote: fatal: x")
	for _, tc := range []struct {
		name string
		url  string
		err  error
		want Failure
	}{
		{"a configuration refused", dead, &ConfigError{Setting: "remote.x.url"}, Broken},
		{"an answer that cannot be used", dead, errors.New("origin has no HEAD"), Unusable},
		{"a fetch that ran out of time", dead, &TransportError{Fetch: true, TimedOut: true, Err: failed}, Slow},
		{"a fetch that failed, origin answering", origin, &TransportError{Fetch: true, Stderr: "fatal: bad zlib compression level 99", Err: failed}, Broken},
		{"an ls-remote that failed, origin answering", origin, &TransportError{Stderr: "fatal: Could not resolve host: x", Err: failed}, Broken},
		{"both reads could not connect", dead, &TransportError{Stderr: "fatal: unable to access 'x': Failed to connect to 127.0.0.1", Err: failed}, Unreached},
		{"the configured read timed out, the probe could not connect", dead, &TransportError{TimedOut: true, Err: failed}, Unreached},
		// The probe cannot reach what the checkout's own ssh can (an
		// alias, a ProxyJump): the configured read's words decide.
		{"the probe could not connect, the configured read broke", dead, &TransportError{Stderr: "fatal: bad zlib compression level 99", Err: failed}, Broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Classify(t.Context(), tc.url, tc.err); got != tc.want {
				t.Errorf("Classify = %v, want %v", got, tc.want)
			}
		})
	}
}

// A host alias only the checkout's own ssh knows (here GIT_SSH_COMMAND,
// a script that runs the upload-pack locally for any host): the probe
// cannot reach it, so a setting that breaks the configured read is
// Broken, not an origin that is away (the fourth review of PR 516).
func TestClassifyHostAlias(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in ssh is a shell script")
	}
	origin, clone := newOrigin(t, "version: 1\n")
	ssh := filepath.Join(t.TempDir(), "ssh")
	if err := exectest.WriteFile(ssh, []byte("#!/bin/sh\nfor a; do last=$a; done\nexec sh -c \"$last\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GIT_SSH_COMMAND="+ssh, "GIT_SSH_VARIANT=ssh")
	url := "origin-alias:" + origin
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := readRemoteFile(ctx, env, clone, url, "", ".aries/guard.yaml"); err != nil {
		t.Fatalf("readRemoteFile over the alias = %v; want it read", err)
	}

	// Origin moves on, so the read fetches, and the fetch breaks.
	work := newRepo(t)
	repoGit(t, work, "fetch", "-q", origin, "main")
	repoGit(t, work, "reset", "-q", "--hard", "FETCH_HEAD")
	commit(t, work, "version: 1\n# newer\n", ".aries/guard.yaml")
	repoGit(t, work, "push", "-q", origin, "HEAD:refs/heads/main")
	repoGit(t, clone, "config", "core.compression", "99")
	_, err := readRemoteFile(ctx, env, clone, url, "", ".aries/guard.yaml")
	if err == nil {
		t.Fatal("readRemoteFile with core.compression 99 did not fail")
	}
	if reachesRemote(ctx, url, env) {
		t.Fatal("the probe reached the alias; the case needs one it cannot")
	}
	if got := classify(ctx, url, err, env); got != Broken {
		t.Errorf("classify = %v, want Broken: %v", got, err)
	}
}
