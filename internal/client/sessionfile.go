package client

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// CloudSessionFile is the name, under ~/.cache/aries, of the conversation
// id a cloud agent's shell records for the MCP server. The MCP process
// on a Grok cloud VM does not receive CURSOR_CONVERSATION_ID. Each such
// agent has a machine of its own, so one file is that agent's id.
const CloudSessionFile = "cloud-session"

// LoadOptions is what LoadIdentity reads besides the environment.
type LoadOptions struct {
	// AllowRecorded reads the cloud conversation file. `aries mcp` sets
	// it. A person's command does not, so a file left on a machine
	// cannot make their terminal that session.
	AllowRecorded bool
	// Meta is a tool call's thread id.
	Meta string
}

// LoadIdentity is Identity for this process: its run token, the session
// a hook stored for that run, and, when asked, the cloud conversation file.
func LoadIdentity(getenv func(string) string, home string, opt LoadOptions) Result {
	run := RunToken()
	in := Input{Getenv: getenv, Run: run, Meta: opt.Meta, AllowRecorded: opt.AllowRecorded}
	if home != "" {
		in.RunBound = readSessionFile(runSessionPath(home, run))
		if opt.AllowRecorded {
			in.Recorded = readSessionFile(CloudSessionPath(home))
		}
	}
	return Identity(in)
}

// CloudSessionPath is home's cloud conversation file.
func CloudSessionPath(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".cache", "aries", CloudSessionFile)
}

func runSessionPath(home, run string) string {
	if home == "" || !validRun(run) {
		return ""
	}
	return filepath.Join(home, ".cache", "aries", "runs", run)
}

// ReadCloudSession returns the cloud conversation id in home, or "" when
// there is none or it is not one this user alone can read.
func ReadCloudSession(home string) string {
	return readSessionFile(CloudSessionPath(home))
}

// WriteCloudSession records id as home's cloud conversation, in a file
// of mode 0600 under a directory of mode 0700. id must be a session id
// and not cli or ci. A symlink is not followed.
func WriteCloudSession(home, id string) error {
	if !usableSession(id) {
		return errors.New("not a session id")
	}
	return writeSessionFile(CloudSessionPath(home), id)
}

// WriteRunSession records id as the session of run, for the shell
// commands of that run to read. The same rules as WriteCloudSession.
func WriteRunSession(home, run, id string) error {
	path := runSessionPath(home, run)
	if path == "" || !usableSession(id) {
		return errors.New("not a session id")
	}
	return writeSessionFile(path, id)
}

func readSessionFile(path string) string {
	if path == "" || !privateFile(path) {
		return ""
	}
	b, err := os.ReadFile(path) //nolint:gosec // path is under the user's cache, checked just above
	if err != nil || len(b) > 256 {
		return ""
	}
	s := strings.TrimSuffix(string(b), "\n")
	if strings.Contains(s, "\n") || !usableSession(s) {
		return ""
	}
	return s
}

func writeSessionFile(path, id string) error {
	if path == "" {
		return errors.New("no path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// runs/ sits under .cache/aries. Both are ours alone. A directory
	// this user owns but left open is tightened; one this user does
	// not own is refused and left as it is.
	if filepath.Base(dir) == "runs" {
		if err := ownCacheDir(filepath.Dir(dir), true); err != nil {
			return err
		}
	}
	if err := ownCacheDir(dir, true); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(id + "\n"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// ownCacheDir reports whether dir is a directory this user alone can
// read. When tighten is set and this user owns a looser directory, the
// mode becomes 0700. A directory this user does not own is refused and
// left as it is.
func ownCacheDir(dir string, tighten bool) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() || !OwnedByUser(fi) {
		return errors.New("not a private directory")
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		if !tighten {
			return errors.New("not a private directory")
		}
		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // 0700 is owner-only
			return err
		}
	}
	return nil
}

func privateFile(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() || !OwnedByUser(fi) {
		return false
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return false
	}
	if fi.Size() > 256 {
		return false
	}
	return ownCacheDir(filepath.Dir(path), false) == nil
}
