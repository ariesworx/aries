package mcpserver

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/proto"
)

// RepoConn is a *client.Conn that knows its repository.
type RepoConn struct {
	*client.Conn
	name string
	// config is the warning of the repository's config, or "".
	config string
}

// Project is the repository directory's name: more use to an agent than
// the project UUID.
func (c *RepoConn) Project() string { return c.name }

// ConfigWarning is one line naming the keys of .aries.yaml this aries
// ignored, with its fix, or "" ([client.Config.Warning]).
func (c *RepoConn) ConfigWarning() string { return c.config }

// Notices are the connection's version notices and then the config's
// warning, for prime.
func (c *RepoConn) Notices(clientVersion string) []string {
	n := c.Conn.Notices(clientVersion)
	if c.config != "" {
		n = append(n, c.config)
	}
	return n
}

// DialRepo connects to the server named by the .aries.yaml at or above
// dir. The config is read on every dial, so a fix to it takes effect on
// the next tool call without restarting the agent.
func DialRepo(ctx context.Context, dir string, opts client.Options) (*RepoConn, error) {
	cfg, err := client.LoadConfig(dir)
	if err != nil {
		if _, ok := errors.AsType[*proto.Error](err); ok {
			return nil, err
		}
		return nil, proto.Errf(proto.CodeInvalid, "correct "+client.ConfigFile+"; see docs/cli.md, Connect a repository", err.Error())
	}
	return DialConfig(ctx, cfg, opts)
}

// DialConfig connects to the server cfg names: a repository's config,
// or one built from the command line (client.ServerConfig), which has
// no Root and is named for its server's URL.
func DialConfig(ctx context.Context, cfg *client.Config, opts client.Options) (*RepoConn, error) {
	c, err := client.Dial(ctx, cfg, opts)
	if err != nil {
		return nil, err
	}
	name := cfg.Server.URL
	if cfg.Root != "" {
		name = filepath.Base(cfg.Root)
	}
	return &RepoConn{Conn: c, name: name, config: cfg.Warning()}, nil
}
