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

// DefaultHost is gitlab.com, the host glab talks to when the setting
// names none.
const DefaultHost = "gitlab.com"

// runner is Run, or else the real command, always with the host named:
// glab is handed GITLAB_HOST for Host, or for gitlab.com when Host is
// "" (each held to the checkout's origin, forge.Resolved), so that no
// host variable of the environment or remote of the checkout sends it
// elsewhere. For a host other than gitlab.com, unless glab has signed
// in to it (hostListed), its token variables are left out of its
// environment, since glab sends them to whatever host it talks to
// (docs/design/gitlab.md §2, as decision 9 of docs/design/forge.md).
func (g *GitLab) runner() forge.Run {
	if g.Run != nil {
		return g.Run
	}
	return forge.CommandIn(g.hostEnv(runtime.GOOS))
}

// tokens are the variables glab reads a token from, for any host it
// trusts, and the CI job's.
var tokens = []string{"GITLAB_TOKEN", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN", "CI_JOB_TOKEN"}

// hostVars are the variables glab reads its host from; GITLAB_HOST is
// set to Host, and the others are left out. GLAB_ENABLE_CI_AUTOLOGIN is
// left out too, always: with it, glab signs in to the CI job's own
// server whatever GITLAB_HOST says.
var hostVars = []string{"GITLAB_HOST", "GL_HOST", "GITLAB_URI", "GLAB_ENABLE_CI_AUTOLOGIN"}

// hostEnv is glab's environment for Host (gitlab.com when "") on goos:
// the process's (or Environ's), with GITLAB_HOST set to the host, as
// glab's documentation gives it, and the other host variables left
// out, and for a host other than gitlab.com the tokens left out unless
// glab's config.yml lists it. Names are matched as goos matches them:
// on Windows without regard to case.
func (g *GitLab) hostEnv(goos string) []string {
	host := g.Host
	if host == "" {
		host = DefaultHost
	}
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
	dir := configDir(getenv, home, goos, regularFile)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(g.Dir, dir) // glab resolves it from where it runs
	}
	drop := slices.Clone(hostVars)
	if host != DefaultHost && !hostListed(dir, host) {
		drop = append(drop, tokens...)
	}
	env := make([]string, 0, len(base)+1)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(drop, func(d string) bool { return same(name, d) }) {
			env = append(env, kv)
		}
	}
	return append(env, "GITLAB_HOST="+host)
}

// configDir is glab's configuration directory on goos, in glab's order:
// GLAB_CONFIG_DIR; else ~/.config/glab-cli when config.yml is there
// (the legacy place, which glab reads first); else XDG_CONFIG_HOME's
// glab-cli; else the system's own: ~/Library/Application Support on
// macOS, LOCALAPPDATA on Windows, ~/.config elsewhere. The system-wide
// XDG_CONFIG_DIRS is not read: where glab finds its file elsewhere, the
// host is not found and the tokens stay out, which fails closed.
func configDir(getenv func(string) string, home, goos string, exists func(string) bool) string {
	legacy := filepath.Join(home, ".config", "glab-cli")
	switch {
	case getenv("GLAB_CONFIG_DIR") != "":
		return getenv("GLAB_CONFIG_DIR")
	case exists(filepath.Join(legacy, "config.yml")):
		return legacy
	case getenv("XDG_CONFIG_HOME") != "":
		return filepath.Join(getenv("XDG_CONFIG_HOME"), "glab-cli")
	case goos == "darwin":
		return filepath.Join(home, "Library", "Application Support", "glab-cli")
	case goos == "windows" && getenv("LOCALAPPDATA") != "":
		return filepath.Join(getenv("LOCALAPPDATA"), "glab-cli")
	}
	return legacy
}

// regularFile reports whether path is a regular file.
func regularFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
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
