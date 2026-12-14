package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/mcpserver"
	"github.com/ariesworx/aries/internal/proto"
)

// maxCAFile bounds the --ca file read: a CA's chain in PEM is a few KiB.
const maxCAFile = 64 << 10

// adminServerUsage is the form of `aries admin` that names its server
// on the command line.
const adminServerUsage = "admin --server URL --project UUID [--ca FILE] GROUP ..."

// adminServer takes --server URL, --project UUID and --ca FILE out of
// an admin command's arguments before the group's word, and, when
// --server is there, sets the runner to connect to that server for that
// project instead of the one .aries.yaml names: for a new server's
// first admin, before any repository has a .aries.yaml. The project is
// the handshake's, so it must be the UUID, and it is what a command
// acts on unless the group's own --project, after the group's word,
// names another. Flags after the group's word are the group's alone.
// Without --server the arguments are returned as they were, --project
// with them, and --ca is refused.
//
// The key offered is the one aries offers without key: in a config
// (ARIES_KEY_FILE, else ~/.ssh's default identities, then ssh-agent's),
// or a sign-in kept for that URL by `aries login`. The CA is read from
// a file, never taken from the command line itself; it is public, but a
// PEM block on a command line is unwieldy and lands in shell history.
func (r *runner) adminServer(args []string) ([]string, error) {
	var url, project, caFile string
	var server, ca, proj bool
	rest := make([]string, 0, len(args))
	refuse := func(format string, a ...any) error { return usagef(adminServerUsage, format, a...) }
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || slices.Contains(adminGroups, a) {
			rest = append(rest, args[i:]...)
			break
		}
		name, value, inline := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || (name != "server" && name != "ca" && name != "project") {
			rest = append(rest, a)
			continue
		}
		if !inline {
			if i+1 == len(args) {
				return nil, refuse("--%s needs a value", name)
			}
			i++
			value = args[i]
		}
		switch name {
		case "server":
			if server {
				return nil, refuse("--server is given twice")
			}
			server, url = true, value
		case "ca":
			if ca {
				return nil, refuse("--ca is given twice")
			}
			ca, caFile = true, value
		case "project":
			if proj {
				return nil, refuse("--project is given twice")
			}
			proj, project = true, value
		}
	}
	switch {
	case !server && ca:
		return nil, refuse("--ca is for --server: a repository's .aries.yaml names its CA under server.ca")
	case !server:
		return args, nil
	case !proj:
		return nil, refuse("--server needs --project, the UUID of a project on that server: the installer prints it, and writes it to /etc/aries/first-project.aries.yaml")
	}
	var pem string
	if ca {
		b, err := r.caFile(caFile)
		if err != nil {
			return nil, err
		}
		pem = b
	}
	cfg, err := client.ServerConfig(url, project, pem)
	if err != nil {
		return nil, err
	}
	r.server = cfg
	return rest, nil
}

// caFile reads the CA's certificate --ca names. A relative path is
// relative to the directory the command runs in (-C).
func (r *runner) caFile(file string) (string, error) {
	path := file
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.dir, path)
	}
	const give = "give the file of the server's CA certificate, in PEM; ask the server's operator for it"
	b, err := readUpTo(path, maxCAFile+1)
	switch {
	case err != nil:
		cause := err
		if pe, ok := errors.AsType[*fs.PathError](err); ok {
			cause = pe.Err
		}
		return "", proto.Errf(proto.CodeInvalid, give, fmt.Sprintf("cannot read --ca %s: %v", file, cause))
	case len(b) > maxCAFile:
		return "", proto.Errf(proto.CodeInvalid, give, fmt.Sprintf("--ca %s is larger than %d KiB, so it is no CA certificate", file, maxCAFile>>10))
	case strings.Contains(string(b), "PRIVATE KEY"):
		return "", proto.Errf(proto.CodeInvalid, "give the CA's certificate, never its key", fmt.Sprintf("--ca %s holds a private key", file))
	}
	return string(b), nil
}

// dial connects to the server: the one --server named, else the one
// the repository's .aries.yaml names.
func (r *runner) dial(ctx context.Context) (*mcpserver.RepoConn, error) {
	if err := r.refuseSession(); err != nil {
		return nil, err
	}
	if r.server != nil {
		return mcpserver.DialConfig(ctx, r.server, r.clientOptions())
	}
	return mcpserver.DialRepo(ctx, r.dir, r.clientOptions())
}

// config is the config commands connect by: --server's, else the
// repository's.
func (r *runner) config() (*client.Config, error) {
	if r.server != nil {
		return r.server, nil
	}
	return client.LoadConfig(r.dir)
}
