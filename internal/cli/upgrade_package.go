package cli

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// Packages reads what an operating system's installer recorded about a
// file, so that `aries upgrade` leaves alone a binary that a package
// installed (docs/design/packaging.md §3.4, §4.3).
type Packages interface {
	// PkgOwners returns the ids of the macOS packages whose receipts list
	// path, as `pkgutil --file-info` names them; none when pkgutil is
	// missing or fails.
	PkgOwners(ctx context.Context, path string) []string
	// Root reports whether this process runs as root.
	Root() bool
}

// osPackages is Packages on this machine.
type osPackages struct{}

// pkgutilTimeout bounds `pkgutil --file-info`, which reads local files.
const pkgutilTimeout = 10 * time.Second

func (osPackages) PkgOwners(ctx context.Context, path string) []string {
	ctx, cancel := context.WithTimeout(ctx, pkgutilTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "pkgutil", "--file-info", path).Output() //nolint:gosec // a fixed program; path is this binary's
	if err != nil {
		return nil
	}
	return pkgIDs(string(out))
}

func (osPackages) Root() bool { return os.Geteuid() == 0 }

// pkgIDs returns the pkgid lines of `pkgutil --file-info`'s output: one
// for each receipt that lists the file.
func pkgIDs(out string) []string {
	var ids []string
	for line := range strings.Lines(out) {
		if id, ok := strings.CutPrefix(strings.TrimSpace(line), "pkgid:"); ok {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// msiInstalled reports whether exe is where the Windows Installer
// package puts aries: the per-user %LOCALAPPDATA%\Programs\Aries, or the
// per-machine %ProgramFiles%\Aries. Windows paths compare without regard
// to case or to which slash separates them.
func msiInstalled(getenv func(string) string, exe string) bool {
	norm := func(p string) string {
		return strings.TrimRight(strings.ToLower(strings.ReplaceAll(p, `\`, "/")), "/")
	}
	e := norm(exe)
	i := strings.LastIndex(e, "/")
	if i < 0 {
		return false
	}
	dir := e[:i]
	for _, d := range []struct{ env, sub string }{
		{"LOCALAPPDATA", "programs/aries"},
		{"ProgramFiles", "aries"},
		{"ProgramFiles(x86)", "aries"},
	} {
		if base := norm(getenv(d.env)); base != "" && dir == base+"/"+d.sub {
			return true
		}
	}
	return false
}

// refusePackaged refuses to replace exe when a package installed it:
// the macOS package, unless this process runs as root, or the Windows
// Installer package. Swapping the file would fail for a binary root owns,
// leave the package's records naming the old version, or have Windows
// Installer repair the old file back.
func (r *runner) refusePackaged(ctx context.Context, u Upgrader, exe string) error {
	switch u.GOOS {
	case "darwin":
		if u.Packages.Root() {
			return nil
		}
		if ids := u.Packages.PkgOwners(ctx, exe); len(ids) > 0 {
			return proto.Errf(proto.CodeInvalid,
				"download the new .pkg from "+releasesURL+" and open it, or run sudo aries upgrade",
				exe+" was installed by the macOS package "+ids[0]+", which aries upgrade does not replace")
		}
	case "windows":
		if msiInstalled(r.env.Getenv, exe) {
			return proto.Errf(proto.CodeInvalid,
				"download the new .msi from "+releasesURL+" and run it",
				exe+" was installed by the Windows Installer package (.msi), which aries upgrade does not replace")
		}
	}
	return nil
}
