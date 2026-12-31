package scripts_test

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

var (
	// roadmapStatus is docs/roadmap.md's status line: "v0.12.0 is the
	// current release, and Aries is not ready ...", at the start of a
	// line under its Status heading.
	roadmapStatus = regexp.MustCompile(`(?m)^(v\d+\.\d+\.\d+) is the current release\b`)
	// roadmapCurrentRow is the row of the roadmap's Releases table that
	// says "current": "| [v0.12.0](releases/v0.12.0.md) | Released 16
	// Dec 2026; current |".
	roadmapCurrentRow = regexp.MustCompile(`(?m)^\| \[(v\d+\.\d+\.\d+)\]\([^)]*\) \| Released [^|]*; current \|`)
)

// roadmapReleases returns the releases the roadmap's text names as
// current: those of its status line, then those of its table's rows.
func roadmapReleases(text string) (status, rows []string) {
	for _, m := range roadmapStatus.FindAllStringSubmatch(text, -1) {
		status = append(status, m[1])
	}
	for _, m := range roadmapCurrentRow.FindAllStringSubmatch(text, -1) {
		rows = append(rows, m[1])
	}
	return status, rows
}

func TestRoadmapReleases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		text         string
		status, rows []string
	}{
		{"status line", "v0.12.0 is the current release, and Aries is not ready", []string{"v0.12.0"}, nil},
		{"current row", "| [v0.12.0](releases/v0.12.0.md) | Released 16 Dec 2026; current | Protocol 14 |", nil, []string{"v0.12.0"}},
		{"released row", "| [v0.11.0](releases/v0.11.0.md) | Released 10 Dec 2026 | Protocol 13 |", nil, nil},
		{"unreleased row", "| [v0.13.0](releases/v0.13.0.md) | In progress, unreleased | current work |", nil, nil},
		{"mid-sentence", "Aries says v0.12.0 is the current release.", nil, nil},
		{"short version", "v0.12 is the current release", nil, nil},
		{"empty", "", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			status, rows := roadmapReleases(tc.text)
			if !slices.Equal(status, tc.status) || !slices.Equal(rows, tc.rows) {
				t.Errorf("roadmapReleases(%q) = %q, %q; want %q, %q", tc.text, status, rows, tc.status, tc.rows)
			}
		})
	}
}

// TestRoadmapNamesNewestRelease holds docs/roadmap.md's status line and
// the Releases table's current row to CHANGELOG.md's newest released
// entry, as TestReadmeNamesNewestRelease holds the README's: the roadmap
// said v0.11.0 for two weeks after v0.12.0 shipped (ar-axeehkxb).
func TestRoadmapNamesNewestRelease(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../docs/roadmap.md")
	if err != nil {
		t.Fatal(err)
	}
	newest := newestRelease(t)
	status, rows := roadmapReleases(string(b))
	if len(status) != 1 || status[0] != newest {
		t.Errorf("docs/roadmap.md's status line names %q; want one, %q, CHANGELOG.md's newest release: update its Status, Upgrading and Releases sections", status, newest+" is the current release")
	}
	if len(rows) != 1 || rows[0] != newest {
		t.Errorf("docs/roadmap.md's Releases table marks %q current; want one row, %s's, \"Released DATE; current\"", rows, newest)
	}
}
