package scripts_test

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	// releaseClaim is a release named beside "latest", "current" or
	// "still" within the same sentence: "the latest release is still
	// v0.6.0" (ar-6j542hyo).
	releaseClaim = regexp.MustCompile(`(?i)\b(?:latest|current|still)\b[^.\n]{0,40}\b(v\d+\.\d+\.\d+)\b`)
	// releaseTODO is a note that waits for a release: "until v0.7.0",
	// "with v0.7.0".
	releaseTODO = regexp.MustCompile(`(?i)\b(?:until|with) (v\d+\.\d+\.\d+)\b`)
)

// shippedFile reports whether a tracked file ships: a script, Go code
// other than a test, a workflow, or anything under deploy/ or plugins/.
func shippedFile(f string) bool {
	switch {
	case strings.HasPrefix(f, "deploy/"), strings.HasPrefix(f, "plugins/"):
		return true
	case strings.HasPrefix(f, ".github/workflows/"):
		return true
	case strings.HasSuffix(f, ".go"):
		return !strings.HasSuffix(f, "_test.go")
	}
	return path.Ext(f) == ".sh"
}

// staleReleases returns each line of text that names a release other
// than newest as the latest or current one, or that waits on a release
// at or below newest.
func staleReleases(text, newest string) []string {
	var hits []string
	for i, line := range strings.Split(text, "\n") {
		for _, m := range releaseClaim.FindAllStringSubmatch(line, -1) {
			if m[1] != newest {
				hits = append(hits, fmt.Sprintf("line %d names %s as current, but the newest release is %s: %q", i+1, m[1], newest, m[0]))
			}
		}
		for _, m := range releaseTODO.FindAllStringSubmatch(line, -1) {
			if semver(m[1], newest) <= 0 {
				hits = append(hits, fmt.Sprintf("line %d waits on %s, which has shipped: %q", i+1, m[1], m[0]))
			}
		}
	}
	return hits
}

// newestRelease is CHANGELOG.md's newest released entry, skipping one
// marked unreleased.
func newestRelease(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if m := changelogHeading.FindStringSubmatch(line); m != nil && m[2] != "unreleased" {
			return m[1]
		}
	}
	t.Fatal("CHANGELOG.md has no released entry")
	return ""
}

func TestStaleReleasesFinds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		text string
		hit  bool
	}{
		// What install-server.sh carried for five releases (ar-kssuhgqm).
		{"# --key until v0.7.0: the latest release is still v0.6.0", true},
		{"# the current release is v0.10.0", true},
		{"# Latest: v0.9.1", true},
		{"# TODO: drop with v0.11.0", true},
		{"# TODO: drop with v0.9.0", true},
		{"# keep until v0.10.0", true},

		{"# the latest release is v0.11.0", false},
		{"# keep until v0.12.0", false},
		{"# TODO: drop with v1.0.0", false},
		{"# fixed in v0.6.0", false},
		{"# the latest release. Since v0.6.0 it does", false},
		{"# still works", false},
	} {
		if got := staleReleases(tc.text, "v0.11.0"); (len(got) > 0) != tc.hit {
			t.Errorf("%q: %v; want a hit: %v", tc.text, got, tc.hit)
		}
	}
}

func TestShippedFile(t *testing.T) {
	t.Parallel()
	for f, want := range map[string]bool{
		"install-server.sh":                true,
		"scripts/gate.sh":                  true,
		"internal/guard/guard.go":          true,
		"internal/guard/guard_test.go":     false,
		".github/workflows/ci.yml":         true,
		"deploy/docker/compose.yaml":       true,
		"plugins/aries-ops/SKILL.md":       true,
		"docs/server.md":                   false,
		"CHANGELOG.md":                     false,
		".github/pull_request_template.md": false,
	} {
		if got := shippedFile(f); got != want {
			t.Errorf("shippedFile(%q) = %v; want %v", f, got, want)
		}
	}
}

// TestSecuritySupportedVersion holds SECURITY.md's Supported versions to
// CHANGELOG.md's newest release: only its minor version gets fixes, so
// the release notes' pull request bumps the table too (RELEASING.md).
func TestSecuritySupportedVersion(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../SECURITY.md")
	if err != nil {
		t.Fatal(err)
	}
	newest := newestRelease(t)
	major, rest, _ := strings.Cut(strings.TrimPrefix(newest, "v"), ".")
	minor, _, _ := strings.Cut(rest, ".")
	for _, row := range []string{
		fmt.Sprintf("| %s.%s.x | Yes |", major, minor),
		fmt.Sprintf("| Earlier than %s.%s | No", major, minor),
	} {
		if !strings.Contains(string(b), row) {
			t.Errorf("SECURITY.md, Supported versions has no row %q for the newest release, %s: update the table with the release notes", row, newest)
		}
	}
}

// TestNoStaleRelease fails on a shipped file that names a release as the
// latest or current other than CHANGELOG.md's newest, or waits on one
// that has shipped (ar-6j542hyo): install-server.sh kept "the latest
// release is still v0.6.0" for five releases. RELEASING.md's checklist
// relies on it.
func TestNoStaleRelease(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	newest := newestRelease(t)
	cmd := exec.CommandContext(t.Context(), "git", "ls-files", "-z")
	cmd.Dir = ".."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	files := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(files) < 100 {
		t.Fatalf("git ls-files listed %d files; want the whole repository", len(files))
	}
	for _, f := range files {
		if !shippedFile(f) {
			continue
		}
		b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(f))) //nolint:gosec // a file git tracks in this repository
		if err != nil {
			t.Errorf("read %s: %v", f, err)
			continue
		}
		for _, h := range staleReleases(string(b), newest) {
			t.Errorf("%s: %s", f, h)
		}
	}
}
