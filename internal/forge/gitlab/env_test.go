package gitlab

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// glab is always handed its host, gitlab.com when none is set; the
// other host variables and CI auto-login, which would name another, are
// left out; and for a self-managed host the tokens go only to one
// glab's config.yml lists.
func TestHostEnv(t *testing.T) {
	t.Parallel()
	listed := t.TempDir()
	writeFile(t, filepath.Join(listed, "config.yml"), "git_protocol: ssh\nhosts:\n  gitlab.example.com:\n    token: SECRET-NOT-READ\n    api_protocol: https\n")
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "config.yml"), "hosts:\n  gitlab.com:\n    token: x\n")
	notMap := t.TempDir()
	writeFile(t, filepath.Join(notMap, "config.yml"), "hosts: gitlab.example.com\n")
	notFile := t.TempDir()
	if err := os.Mkdir(filepath.Join(notFile, "config.yml"), 0o700); err != nil {
		t.Fatal(err)
	}
	base := []string{"PATH=/usr/bin", "GITLAB_TOKEN=t1", "GITLAB_ACCESS_TOKEN=t2", "OAUTH_TOKEN=t3", "CI_JOB_TOKEN=t4",
		"GLAB_ENABLE_CI_AUTOLOGIN=true", "GITLAB_HOST=evil.example.com", "GL_HOST=evil.example.com", "GITLAB_URI=evil.example.com"}
	for _, tc := range []struct {
		name   string
		host   string
		dir    string
		goos   string
		tokens bool
	}{
		{name: "listed", host: "gitlab.example.com", dir: listed, goos: "linux", tokens: true},
		{name: "another host listed", host: "gitlab.example.com", dir: other, goos: "linux"},
		{name: "hosts not a mapping", host: "gitlab.example.com", dir: notMap, goos: "linux"},
		{name: "config.yml a directory", host: "gitlab.example.com", dir: notFile, goos: "linux"},
		{name: "no config", host: "gitlab.example.com", dir: t.TempDir(), goos: "linux"},
		{name: "listed, on windows", host: "gitlab.example.com", dir: listed, goos: "windows", tokens: true},
		{name: "not listed, on windows", host: "gitlab.example.com", dir: t.TempDir(), goos: "windows"},
		{name: "gitlab.com, the default", dir: t.TempDir(), goos: "linux", tokens: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := append(slices.Clone(base), "GLAB_CONFIG_DIR="+tc.dir)
			if tc.goos == "windows" {
				env = append(env, "gitlab_token=t5", "gl_host=evil.example.com")
			}
			g := &GitLab{Host: tc.host, Environ: func() []string { return env }}
			got := g.hostEnv(tc.goos)
			wantHost := tc.host
			if tc.host == "" {
				wantHost = "gitlab.com"
			}
			if got[len(got)-1] != "GITLAB_HOST="+wantHost {
				t.Errorf("env ends %q; want GITLAB_HOST=%s", got[len(got)-1], wantHost)
			}
			has := func(kv string) bool { return slices.Contains(got[:len(got)-1], kv) }
			for _, never := range []string{"GITLAB_HOST=evil.example.com", "GL_HOST=evil.example.com", "GITLAB_URI=evil.example.com",
				"GLAB_ENABLE_CI_AUTOLOGIN=true", "gl_host=evil.example.com"} {
				if has(never) {
					t.Errorf("env keeps %s", never)
				}
			}
			toks := []string{"GITLAB_TOKEN=t1", "GITLAB_ACCESS_TOKEN=t2", "OAUTH_TOKEN=t3", "CI_JOB_TOKEN=t4"}
			if tc.goos == "windows" {
				toks = append(toks, "gitlab_token=t5") // Windows reads it as GITLAB_TOKEN
			}
			for _, tok := range toks {
				if has(tok) != tc.tokens {
					t.Errorf("env keeps %s: %v; want %v", tok, has(tok), tc.tokens)
				}
			}
		})
	}
}

// configDir follows glab's order: GLAB_CONFIG_DIR, the legacy
// ~/.config/glab-cli where its file is, XDG_CONFIG_HOME, then the
// system's own place.
func TestConfigDir(t *testing.T) {
	t.Parallel()
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	home := "/home/alice"
	legacy := filepath.Join(home, ".config", "glab-cli")
	for _, tc := range []struct {
		vars   map[string]string
		goos   string
		legacy bool
		want   string
	}{
		{map[string]string{"GLAB_CONFIG_DIR": "/c", "XDG_CONFIG_HOME": "/x"}, "linux", true, "/c"},
		{map[string]string{"XDG_CONFIG_HOME": "/x"}, "linux", true, legacy},
		{map[string]string{"XDG_CONFIG_HOME": "/x"}, "linux", false, filepath.Join("/x", "glab-cli")},
		{map[string]string{}, "linux", false, legacy},
		{map[string]string{}, "darwin", false, filepath.Join(home, "Library", "Application Support", "glab-cli")},
		{map[string]string{}, "darwin", true, legacy},
		{map[string]string{"LOCALAPPDATA": "/l"}, "windows", false, filepath.Join("/l", "glab-cli")},
		{map[string]string{}, "windows", false, legacy},
	} {
		exists := func(p string) bool { return tc.legacy && p == filepath.Join(legacy, "config.yml") }
		if got := configDir(env(tc.vars), home, tc.goos, exists); got != tc.want {
			t.Errorf("configDir(%v, %s, legacy %v) = %q; want %q", tc.vars, tc.goos, tc.legacy, got, tc.want)
		}
	}
}

// A test's Run replaces glab; without one glab runs with its host named,
// whatever Host is.
func TestRunner(t *testing.T) {
	t.Parallel()
	stub := func(context.Context, string, string, ...string) ([]byte, error) { return []byte("stub"), nil }
	if out, _ := (&GitLab{Host: "gitlab.example.com", Run: stub}).runner()(t.Context(), "", "glab"); string(out) != "stub" {
		t.Errorf("runner ignored Run")
	}
	if (&GitLab{}).runner() == nil {
		t.Error("runner is nil with no host")
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
