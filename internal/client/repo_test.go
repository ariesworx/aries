package client

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// A repository's config that does not parse is refused before any dial,
// as invalid, with the fix to correct it.
func TestDialRepoRefusesABadConfig(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ConfigFile), []byte("project: not-a-uuid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := DialRepo(t.Context(), repo, Options{Getenv: func(string) string { return "" },
		UserHomeDir: func() (string, error) { return repo, nil }})
	if err == nil {
		_ = c.Close()
		t.Fatal("DialRepo with a bad config succeeded")
	}
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok || pe.Code != proto.CodeInvalid || pe.Fix != "correct "+ConfigFile+"; see docs/cli.md, Connect a repository" {
		t.Fatalf("DialRepo with a bad config = %#v, want invalid with the fix to correct %s", err, ConfigFile)
	}
}

// A repository's connection is named for its directory, and adds the
// config's warning after the connection's own notices.
func TestRepoConnNotices(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, config string
		want         []string
	}{
		{"no warning", "", nil},
		{"a warning", "ignored keys in .aries.yaml: theme", []string{"ignored keys in .aries.yaml: theme"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &RepoConn{Conn: &Conn{}, name: "aries", config: tc.config}
			if got := c.Notices("v0.2.0"); !slices.Equal(got, tc.want) {
				t.Errorf("Notices = %q, want %q", got, tc.want)
			}
			if c.Project() != "aries" || c.ConfigWarning() != tc.config {
				t.Errorf("Project, ConfigWarning = %q, %q; want aries, %q", c.Project(), c.ConfigWarning(), tc.config)
			}
		})
	}
}
