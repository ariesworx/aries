package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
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

// tmpPrefix begins a copy's temporary name. A source's name may not
// begin with "..", so no copy is ever named like a temporary file.
const tmpPrefix = "..tmp-"

// minWatch and maxWatch bound --watch: often enough that a renewal is
// seen within its certificate's overlap, and never a busy loop.
const (
	minWatch = time.Second
	maxWatch = time.Hour
)

// secretsCmd runs `ariesd secrets copy --to DIR [--watch D] SRC...`. With
// --watch it copies, then reads every source again each D until ctx is
// done, and replaces a copy whose source changed: a native sidecar runs
// it so that a renewed certificate reaches ariesd, which reads the pair
// again when its files change. A read that fails then is logged and the
// last copies are kept.
func secretsCmd(ctx context.Context, env adminEnv, args []string) error {
	if len(args) == 0 || args[0] != "copy" {
		return usageError("secrets needs copy: ariesd secrets copy --to DIR [--watch D] SRC...")
	}
	var to string
	var watch time.Duration
	fs := flag.NewFlagSet("secrets copy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&to, "to", "", "the directory to copy into")
	fs.DurationVar(&watch, "watch", 0, "copy again each D while the sources change; 0 copies once")
	if err := fs.Parse(args[1:]); err != nil {
		return usageError(err.Error())
	}
	srcs := fs.Args()
	switch {
	case watch != 0 && (watch < minWatch || watch > maxWatch):
		return usageError(fmt.Sprintf("--watch %s: want 0, to copy once, or from %s to %s", watch, minWatch, maxWatch))
	case to == "":
		return usageError("secrets copy needs --to DIR, the directory to copy into")
	case !filepath.IsAbs(to):
		return usageError(fmt.Sprintf("secrets copy --to %q: want an absolute path", to))
	case len(srcs) == 0:
		return usageError("secrets copy needs a file to copy, such as /etc/aries/secrets/tls/tls.key")
	case len(srcs) > maxSecretFiles:
		return usageError(fmt.Sprintf("secrets copy takes at most %d files, not %d; run it again for the rest", maxSecretFiles, len(srcs)))
	}
	names := make([]string, len(srcs))
	seen := make(map[string]bool, len(srcs))
	for i, src := range srcs {
		_, name := filepath.Split(src)
		switch {
		case !filepath.IsAbs(src):
			return usageError(fmt.Sprintf("secrets copy %q: want an absolute path", src))
		case name == "":
			return usageError(fmt.Sprintf("secrets copy %q: want a file, not a directory", src))
		case strings.HasPrefix(name, ".."):
			return usageError(fmt.Sprintf("secrets copy %q: a name beginning .. is the volume's own, not a Secret's key", src))
		case seen[name]:
			return usageError(fmt.Sprintf("secrets copy names %s twice; each file is copied under its own name, so give each Secret's key its own path", name))
		}
		seen[name] = true
		names[i] = name
	}
	// Read everything first, so that a refusal writes nothing.
	bodies, err := readSecrets(srcs)
	if err != nil {
		return err
	}
	root, err := privateDir(to)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	c := &secretCopies{env: env, root: root, to: to, srcs: srcs, names: names, last: make([][]byte, len(srcs))}
	if err := c.write(bodies); err != nil {
		return err
	}
	if watch == 0 {
		return nil
	}
	c.watch(ctx, watch)
	return nil
}

// readSecrets reads every source, or none.
func readSecrets(srcs []string) ([][]byte, error) {
	bodies := make([][]byte, len(srcs))
	for i, src := range srcs {
		b, err := readSecret(src)
		if err != nil {
			return nil, err
		}
		bodies[i] = b
	}
	return bodies, nil
}

// secretCopies is the copies of one run: where they are, and what was
// last written of each.
type secretCopies struct {
	env   adminEnv
	root  *os.Root
	to    string
	srcs  []string
	names []string
	last  [][]byte
}

// write writes each body that differs from the last one written.
func (c *secretCopies) write(bodies [][]byte) error {
	for i, name := range c.names {
		if c.last[i] != nil && bytes.Equal(c.last[i], bodies[i]) {
			continue
		}
		if err := writeSecret(c.root, name, bodies[i]); err != nil {
			return fmt.Errorf("write %s: %w; fix: check that %s is a writable emptyDir and run the copy again (it is safe to rerun)", filepath.Join(c.to, name), err, c.to)
		}
		c.last[i] = bodies[i]
		_, _ = fmt.Fprintf(c.env.stdout, "copied %s\n", filepath.Join(c.to, name))
	}
	return nil
}

// watch reads the sources again each interval until ctx is done, and
// writes those that changed. A pass that fails is logged on stderr and
// leaves every copy as it was: kubelet swaps a Secret's files at once,
// so the next pass reads the whole update.
func (c *secretCopies) watch(ctx context.Context, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		bodies, err := readSecrets(c.srcs)
		if err == nil {
			err = c.write(bodies)
		}
		if err != nil {
			_, _ = fmt.Fprintf(c.env.stderr, "secrets copy: kept the last copies: %v\n", err)
		}
	}
}

// readSecret reads src through its own directory, the Secret volume's
// mount: kubelet's links (NAME to ..data/NAME, ..data to a timestamped
// directory) resolve, and a link out of that directory is refused. It
// must end at a regular file of at most maxSecretFile bytes, which is
// checked before the open, so that a FIFO cannot hold it.
func readSecret(src string) ([]byte, error) {
	dir, name := filepath.Split(src)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w; fix: mount the Secret's volume there, or name the file where it is mounted", dir, err)
	}
	defer func() { _ = root.Close() }()
	fi, err := root.Stat(name)
	if err != nil {
		return nil, secretOpenError(src, dir, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file (%v); fix: name a key of the Secret, not a directory or a device", src, fi.Mode().Type())
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, secretOpenError(src, dir, err)
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s changed while it was opened; fix: run the copy again", src)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSecretFile+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w; fix: check the Secret's volume", src, err)
	}
	if len(b) > maxSecretFile {
		return nil, fmt.Errorf("%s is larger than %d KiB; fix: a key or certificate chain is at most %d KiB, so check the Secret's key", src, maxSecretFile>>10, maxSecretFile>>10)
	}
	return b, nil
}

// secretOpenError says why src could not be read through its directory's
// root: unreadable, missing, or resolving outside dir.
func secretOpenError(src, dir string, err error) error {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("%s cannot be read by this user (uid %d); fix: set the pod's fsGroup to ariesd's group, 65532, and the Secret volume's defaultMode to 0440", src, os.Getuid())
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s does not exist; fix: check that the Secret has that key and that its volume is mounted at %s", src, dir)
	}
	if _, serr := os.Stat(src); serr == nil {
		return fmt.Errorf("%s resolves outside %s; fix: name a file of the Secret's own volume, never a link out of it", src, dir)
	}
	return fmt.Errorf("open %s: %w; fix: check the Secret's volume at %s", src, err, dir)
}

// privateDir makes dir 0700 if it is missing and returns it as a root.
// It refuses a link, and a directory that is not the process's own or
// that anyone else may enter, as the opened directory says: an emptyDir
// is root's and 0777, which is why the copy goes into a directory
// beneath it.
func privateDir(dir string) (*os.Root, error) {
	err := os.Mkdir(dir, 0o700)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("make %s: %w; fix: mount an emptyDir at its parent, %s", dir, err, filepath.Dir(dir))
	}
	if fi, err := os.Lstat(dir); err != nil {
		return nil, fmt.Errorf("stat %s: %w; fix: check the init container's mount", dir, err)
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory (%v); fix: name a directory beneath the emptyDir, which this command makes", dir, fi.Mode().Type())
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w; fix: check the init container's mount", dir, err)
	}
	fi, err := root.Stat(".")
	switch {
	case err != nil:
		err = fmt.Errorf("stat %s: %w; fix: check the init container's mount", dir, err)
	case !ownedBySelf(fi):
		err = fmt.Errorf("%s is another user's; fix: name a directory beneath the emptyDir that this command makes, never the mount itself", dir)
	case fi.Mode().Perm()&0o077 != 0:
		err = fmt.Errorf("%s is mode %#o, which others may enter; fix: name a new directory beneath the emptyDir, which this command makes 0700", dir, fi.Mode().Perm())
	}
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	return root, nil
}

// writeSecret writes name in root at 0600: a new temporary file, synced,
// then renamed over any copy a last run left, so a reader sees the old
// file or the new and never part of one.
func writeSecret(root *os.Root, name string, b []byte) error {
	tmp := tmpPrefix + name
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
