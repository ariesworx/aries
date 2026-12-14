package gitlab

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ariesworx/aries/internal/forge"
)

// runner is Run, or else the real command. With Host set (held to the
// checkout's origin, forge.Resolved), glab is handed GITLAB_HOST=Host;
// and unless glab has signed in to that host (hostListed), its token
// variables are left out of its environment, since glab sends them to
// whatever host it talks to (docs/design/gitlab.md §2, as decision 9 of
// docs/design/forge.md).
func (g *GitLab) runner() forge.Run {
	switch {
	case g.Run != nil:
		return g.Run
	case g.Host == "":
		return forge.Command
	}
	return forge.CommandIn(g.hostEnv(runtime.GOOS))
}

// tokens are the variables glab reads a token from, for any host.
var tokens = []string{"GITLAB_TOKEN", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN"}

// hostVars are the variables glab reads its host from; GITLAB_HOST is
// set to Host, and the others are left out.
var hostVars = []string{"GITLAB_HOST", "GL_HOST", "GITLAB_URI"}

// hostEnv is glab's environment for Host on goos: the process's (or
// Environ's), with GITLAB_HOST set to Host and the other host variables
// left out, and the tokens left out unless glab's config.yml lists
// Host. Names are matched as goos matches them: on Windows without
// regard to case.
func (g *GitLab) hostEnv(goos string) []string {
	base := os.Environ()
	if g.Environ != nil {
		base = g.Environ()
	}
	same := func(a, b string) bool {
		if goos == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	getenv := func(k string) string {
		for _, kv := range slices.Backward(base) {
			if name, v, ok := strings.Cut(kv, "="); ok && same(name, k) {
				return v
			}
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	dir := configDir(getenv, home)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(g.Dir, dir) // glab resolves it from where it runs
	}
	drop := slices.Clone(hostVars)
	if !hostListed(dir, g.Host) {
		drop = append(drop, tokens...)
	}
	env := make([]string, 0, len(base)+1)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(drop, func(d string) bool { return same(name, d) }) {
			env = append(env, kv)
		}
	}
	return append(env, "GITLAB_HOST="+g.Host)
}

// configDir is glab's configuration directory: GLAB_CONFIG_DIR, else
// XDG_CONFIG_HOME's glab-cli, else ~/.config/glab-cli. Where glab keeps
// it elsewhere, the host is not found and the tokens stay out, which
// fails closed.
func configDir(getenv func(string) string, home string) string {
	switch {
	case getenv("GLAB_CONFIG_DIR") != "":
		return getenv("GLAB_CONFIG_DIR")
	case getenv("XDG_CONFIG_HOME") != "":
		return filepath.Join(getenv("XDG_CONFIG_HOME"), "glab-cli")
	}
	return filepath.Join(home, ".config", "glab-cli")
}

// maxConfigFile bounds what hostListed reads of config.yml.
const maxConfigFile = 1 << 20

// hostListed reports whether glab's config.yml in dir names host as one
// of the keys of its top-level hosts:, the hosts glab has signed in to.
// It reads the keys alone, never a value (a token is stored there), and
// logs nothing; a file it cannot read or parse, or one that is not a
// regular file, lists no host. A key must equal host: one with a port
// or a trailing dot does not.
func hostListed(dir, host string) bool {
	path := filepath.Join(dir, "config.yml")
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path) //nolint:gosec // glab's own configuration, by glab's rules
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxConfigFile))
	if err != nil {
		return false
	}
	var doc yaml.Node
	if yaml.Unmarshal(b, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return false
	}
	top := doc.Content[0].Content
	for i := 0; i+1 < len(top); i += 2 {
		if top[i].Value != "hosts" || top[i+1].Kind != yaml.MappingNode {
			continue
		}
		hosts := top[i+1].Content
		for k := 0; k < len(hosts); k += 2 {
			if strings.EqualFold(hosts[k].Value, host) {
				return true
			}
		}
	}
	return false
}
