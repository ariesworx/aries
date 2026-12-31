package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The copy mode of docs/design/kubernetes.md §6 (D3). Kubernetes mounts
// a Secret's files either readable by the pod's fsGroup or as root's,
// and ariesd refuses a secret's file that group or others may read and
// cannot read root's 0600. So an init container runs `ariesd secrets
// copy` from the same image (which has no cp) to copy each file into a
// memory emptyDir, at 0600 and ariesd's own, beneath a directory it
// makes 0700, and ariesd's settings name the copies. No check changes.

// maxSecretFile caps one file's size: a TLS chain, a key or the stand-in
// key is a few KiB.
const maxSecretFile = 256 << 10

// maxSecretFiles caps the files of one run.
const maxSecretFiles = 16

// secretsCmd runs `ariesd secrets copy --to DIR SRC...`.
func secretsCmd(env adminEnv, args []string) error {
	if len(args) == 0 || args[0] != "copy" {
		return usageError("secrets needs copy: ariesd secrets copy --to DIR SRC...")
	}
	var to string
	fs := flag.NewFlagSet("secrets copy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&to, "to", "", "the directory to copy into")
	if err := fs.Parse(args[1:]); err != nil {
		return usageError(err.Error())
	}
	srcs := fs.Args()
	switch {
	case to == "":
		return usageError("secrets copy needs --to DIR, the directory to copy into")
	case !filepath.IsAbs(to):
		return usageError(fmt.Sprintf("secrets copy --to %q: want an absolute path", to))
	case len(srcs) == 0:
		return usageError("secrets copy needs a file to copy, such as /etc/aries/secrets/tls/tls.key")
	case len(srcs) > maxSecretFiles:
		return usageError(fmt.Sprintf("secrets copy takes at most %d files, not %d; run it again for the rest", maxSecretFiles, len(srcs)))
	}
	names := make(map[string]bool, len(srcs))
	for _, src := range srcs {
		name := filepath.Base(src)
		switch {
		case !filepath.IsAbs(src):
			return usageError(fmt.Sprintf("secrets copy %q: want an absolute path", src))
		case strings.HasPrefix(name, ".."):
			return usageError(fmt.Sprintf("secrets copy %q: a name beginning .. is the volume's own, not a Secret's key", src))
		case names[name]:
			return usageError(fmt.Sprintf("secrets copy names %s twice; each file is copied under its own name, so give each Secret's key its own path", name))
		}
		names[name] = true
	}
	// Read everything first, so that a refusal writes nothing.
	bodies := make([][]byte, len(srcs))
	for i, src := range srcs {
		b, err := readSecret(src)
		if err != nil {
			return err
		}
		bodies[i] = b
	}
	if err := privateDir(to); err != nil {
		return err
	}
	root, err := os.OpenRoot(to)
	if err != nil {
		return fmt.Errorf("open %s: %w; fix: check the init container's mount", to, err)
	}
	defer func() { _ = root.Close() }()
	for i, src := range srcs {
		name := filepath.Base(src)
		if err := writeSecret(root, name, bodies[i]); err != nil {
			return fmt.Errorf("write %s: %w; fix: check that %s is a writable emptyDir and run the copy again (it is safe to rerun)", filepath.Join(to, name), err, to)
		}
		_, _ = fmt.Fprintf(env.stdout, "copied %s\n", filepath.Join(to, name))
	}
	return nil
}

// readSecret reads src through its own directory, the Secret volume's
// mount: kubelet's links (NAME to ..data/NAME, ..data to a timestamped
// directory) resolve, and a link out of that directory is refused. It
// must end at a regular file of at most maxSecretFile bytes.
func readSecret(src string) ([]byte, error) {
	dir, name := filepath.Split(src)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w; fix: mount the Secret's volume there, or name the file where it is mounted", dir, err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(name)
	if err != nil {
		if _, serr := os.Stat(src); serr == nil {
			return nil, fmt.Errorf("%s resolves outside %s; fix: name a file of the Secret's own volume, never a link out of it", src, dir)
		}
		return nil, fmt.Errorf("open %s: %w; fix: check the Secret has that key and its volume is mounted at %s", src, err, dir)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w; fix: check the Secret's volume", src, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file (%v); fix: name a key of the Secret, not a directory", src, fi.Mode().Type())
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSecretFile+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w; fix: check that the pod's fsGroup may read the Secret's volume (defaultMode 0440)", src, err)
	}
	if len(b) > maxSecretFile {
		return nil, fmt.Errorf("%s is larger than %d KiB; fix: a key or certificate chain is at most %d KiB, so check the Secret's key", src, maxSecretFile>>10, maxSecretFile>>10)
	}
	return b, nil
}

// privateDir makes dir 0700 if it is missing, and otherwise refuses it
// unless it is a directory, not a link, the process's own, that no one
// else may enter: an emptyDir is root's and 0777, which is why the copy
// goes into a directory beneath it.
func privateDir(dir string) error {
	err := os.Mkdir(dir, 0o700)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("make %s: %w; fix: mount an emptyDir at its parent, %s", dir, err, filepath.Dir(dir))
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("stat %s: %w; fix: check the init container's mount", dir, err)
	}
	switch {
	case !fi.IsDir():
		return fmt.Errorf("%s is not a directory (%v); fix: name a directory beneath the emptyDir, which this command makes", dir, fi.Mode().Type())
	case !ownedBySelf(fi):
		return fmt.Errorf("%s is another user's; fix: name a directory beneath the emptyDir that this command makes, never the mount itself", dir)
	case fi.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("%s is mode %#o, which others may enter; fix: name a new directory beneath the emptyDir, which this command makes 0700", dir, fi.Mode().Perm())
	}
	return nil
}

// writeSecret writes name in root at 0600: a new temporary file, synced,
// then renamed over any copy a last run left, so a reader sees the old
// file or the new and never part of one.
func writeSecret(root *os.Root, name string, b []byte) error {
	tmp := ".tmp-" + name
	_ = root.Remove(tmp)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = root.Chmod(tmp, 0o600)
	}
	if werr == nil {
		werr = root.Rename(tmp, name)
	}
	if werr != nil {
		_ = root.Remove(tmp)
	}
	return werr
}
