package scripts_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// upgradingRows are the rows of a release note's Upgrading table, in
// order (RELEASING.md, Cutting a release, step 1).
var upgradingRows = []string{
	"Protocol", "Order", "Migrations", "Dump", "AppArmor", "Config", "Agents", "Dispatcher",
}

// upgradingSince is the first release whose notes have the table; the
// notes of earlier releases are left as they were published.
const upgradingSince = "v0.11.0"

var releaseNoteFile = regexp.MustCompile(`^(v\d+\.\d+\.\d+)\.md$`)

// checkUpgrading returns what is wrong with a release note's Upgrading
// table: it must be the note's first "##" section, and its table's rows
// must be upgradingRows, in order, each with text.
func checkUpgrading(note string) error {
	var section []string
	found := false
	for _, line := range strings.Split(note, "\n") {
		if strings.HasPrefix(line, "## ") {
			if found {
				break
			}
			if line != "## Upgrading" {
				return fmt.Errorf("first section is %q, not \"## Upgrading\"", line)
			}
			found = true
			continue
		}
		if found && strings.HasPrefix(line, "|") {
			section = append(section, line)
		}
	}
	if !found {
		return fmt.Errorf("no \"## Upgrading\" section")
	}
	if len(section) < 2 || !strings.HasPrefix(section[1], "|---") {
		return fmt.Errorf("the Upgrading section has no table")
	}
	var rows []string
	for _, line := range section[2:] {
		cells := strings.SplitN(strings.Trim(line, "|"), "|", 2)
		name := strings.TrimSpace(cells[0])
		if len(cells) < 2 || strings.TrimSpace(cells[1]) == "" {
			return fmt.Errorf("row %q is empty: write \"None\" if it has nothing to say", name)
		}
		rows = append(rows, name)
	}
	if !slices.Equal(rows, upgradingRows) {
		return fmt.Errorf("rows are %q, want %q", rows, upgradingRows)
	}
	return nil
}

// upgradingFixture is a note's start with the given rows.
func upgradingFixture(rows ...string) string {
	var b strings.Builder
	b.WriteString("# Aries vX\n\nIntro.\n\n## Upgrading\n\n| | |\n|---|---|\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | None |\n", r)
	}
	b.WriteString("\n## Summary\n\n| Not | a row |\n")
	return b.String()
}

func TestCheckUpgrading(t *testing.T) {
	t.Parallel()
	swapped := slices.Clone(upgradingRows)
	swapped[2], swapped[3] = swapped[3], swapped[2]
	tests := []struct {
		name string
		note string
		ok   bool
	}{
		{"every row in order", upgradingFixture(upgradingRows...), true},
		{"a row missing", upgradingFixture(upgradingRows[:len(upgradingRows)-1]...), false},
		{"rows out of order", upgradingFixture(swapped...), false},
		{"an extra row", upgradingFixture(append(slices.Clone(upgradingRows), "Other")...), false},
		{"an empty row", strings.Replace(upgradingFixture(upgradingRows...), "| Dump | None |", "| Dump |  |", 1), false},
		{"no section", "# Aries vX\n\n## Summary\n", false},
		{"not the first section", "# Aries vX\n\n## Summary\n\n" + strings.TrimPrefix(upgradingFixture(upgradingRows...), "# Aries vX\n\nIntro.\n\n"), false},
		{"no table", "# Aries vX\n\n## Upgrading\n\nText.\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := checkUpgrading(tt.note)
			if tt.ok && err != nil {
				t.Errorf("checkUpgrading: %v", err)
			}
			if !tt.ok && err == nil {
				t.Error("checkUpgrading passed; want an error")
			}
		})
	}
}

// TestReleaseNotesUpgrading holds every release note from upgradingSince
// on to the Upgrading table that RELEASING.md's step 1 describes.
func TestReleaseNotesUpgrading(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir("../docs/releases")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		m := releaseNoteFile.FindStringSubmatch(e.Name())
		if m == nil || semver(m[1], upgradingSince) < 0 {
			continue
		}
		b, err := os.ReadFile(filepath.Join("../docs/releases", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := checkUpgrading(string(b)); err != nil {
			t.Errorf("docs/releases/%s: %v (RELEASING.md, step 1)", e.Name(), err)
		}
		checked++
	}
	if checked == 0 {
		t.Errorf("no release notes from %s on in docs/releases", upgradingSince)
	}
}
