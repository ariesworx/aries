package scripts_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/doctor"
)

// setupGuide is the guide to setting up an environment, whose tables
// name aries doctor's steps.
const setupGuide = "docs/setup.md"

// section returns the text of the section of the markdown file path
// headed by heading, up to the next heading of its level or above.
func section(t *testing.T, path, heading string) string {
	t.Helper()
	_, rest, ok := strings.Cut(read(t, path), "\n"+heading+"\n")
	if !ok {
		t.Fatalf("%s has no heading %q", path, heading)
	}
	level := strings.Index(heading, " ")
	if end := regexp.MustCompile(`(?m)^#{1,` + fmt.Sprint(level) + `} `).FindStringIndex(rest); end != nil {
		rest = rest[:end[0]]
	}
	return rest
}

// tables returns the tables in md, each as the cells of its body rows:
// the rows after the header's separator line, split at " | ".
func tables(md string) [][][]string {
	var out [][][]string
	in := false
	for line := range strings.Lines(md) {
		line = strings.TrimSpace(line)
		switch {
		case !strings.HasPrefix(line, "|"):
			in = false
		case strings.HasPrefix(line, "|---"):
			in = true
			out = append(out, nil)
		case in:
			var cells []string
			for c := range strings.SplitSeq(strings.Trim(line, "|"), " | ") {
				cells = append(cells, strings.TrimSpace(c))
			}
			out[len(out)-1] = append(out[len(out)-1], cells)
		}
	}
	return out
}

// backticked returns each `name` in s, without its backticks.
func backticked(s string) []string {
	var out []string
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestSetupGuideNamesEveryStep holds docs/setup.md's table of aries
// doctor's steps to the steps doctor runs (internal/doctor, whose names
// its testdata/names.golden keeps): a row for each, its name in
// backticks, in the order doctor runs them, and no row for a step doctor
// does not have.
func TestSetupGuideNamesEveryStep(t *testing.T) {
	t.Parallel()
	var want []string
	for _, s := range doctor.Steps() {
		want = append(want, s.Name)
	}
	ts := tables(section(t, setupGuide, "### Every step of `aries doctor`"))
	if len(ts) != 1 {
		t.Fatalf("%s: Every step of `aries doctor` has %d tables, want 1", setupGuide, len(ts))
	}
	var got []string
	for _, row := range ts[0] {
		names := backticked(row[0])
		if len(names) != 1 {
			t.Errorf("%s: a row of the steps' table names %d steps in its first cell, want 1: %q", setupGuide, len(names), row[0])
			continue
		}
		got = append(got, names[0])
		if !doctor.Known(names[0]) {
			t.Errorf("%s: the steps' table has a row for `%s`, which is no step of aries doctor", setupGuide, names[0])
		}
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Errorf("%s: the steps' table has no row for aries doctor's step `%s`", setupGuide, name)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s: the steps' table lists %v, want %v, in doctor's order", setupGuide, got, want)
	}
}

// TestSetupGuideFailuresNameSteps holds docs/setup.md's table of
// failures to doctor's steps: each row names at least one step, in
// backticks, in its second cell, and every step it names is doctor's;
// its third cell names who acts and its fourth what then, each one or
// more of doctor's own words (Who, Then), comma-separated.
func TestSetupGuideFailuresNameSteps(t *testing.T) {
	t.Parallel()
	ts := tables(section(t, setupGuide, "## When something fails"))
	if len(ts) == 0 {
		t.Fatalf("%s: When something fails has no table", setupGuide)
	}
	for _, row := range ts[0] {
		if len(row) < 5 {
			t.Errorf("%s: a row of the failures' table has %d cells, want 5 (seen, step, who, then, fix): %q", setupGuide, len(row), row)
			continue
		}
		for col, allowed := range map[int][]string{
			2: {string(doctor.WhoPerson), string(doctor.WhoAgent), string(doctor.WhoAdmin)},
			3: {string(doctor.Retry), string(doctor.Restart), string(doctor.Stop)},
		} {
			for w := range strings.SplitSeq(row[col], ",") {
				if w = strings.TrimSpace(w); !slices.Contains(allowed, w) {
					t.Errorf("%s: the failure %q has %q in column %d, want one of %v", setupGuide, row[0], w, col+1, allowed)
				}
			}
		}
		steps := backticked(row[1])
		if len(steps) == 0 {
			t.Errorf("%s: the failure %q names no doctor step", setupGuide, row[0])
		}
		for _, s := range steps {
			if !doctor.Known(s) {
				t.Errorf("%s: the failure %q names `%s`, which is no step of aries doctor", setupGuide, row[0], s)
			}
		}
	}
}
