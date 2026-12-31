package scripts_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestDocJobsHaveTimeouts holds every GitHub Actions job a guide shows
// in a yaml block to what docs/ci.md asks of a workflow: a timeout on
// every job, so that a copied example does not hang until GitHub's six
// hours. A job is the lines around its runs-on at that indentation or
// deeper, and it needs a timeout-minutes at the same indentation.
func TestDocJobsHaveTimeouts(t *testing.T) {
	t.Parallel()
	docs, err := filepath.Glob(filepath.Join("..", "docs", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, path := range docs {
		rel := filepath.ToSlash(strings.TrimPrefix(path, ".."+string(filepath.Separator)))
		for _, block := range fencedBlocks(read(t, rel), "yaml") {
			for _, job := range jobsWithoutTimeout(block) {
				t.Errorf("%s: the job at %q has runs-on and no timeout-minutes", rel, job)
			}
			seen += strings.Count(block, "runs-on:")
		}
	}
	if seen == 0 {
		t.Fatal("no guide shows a job with runs-on; the test reads nothing")
	}
}

// jobsWithoutTimeout returns the first line of each job in block, a
// workflow or a part of one, that has a runs-on and no timeout-minutes
// at its indentation.
func jobsWithoutTimeout(block string) []string {
	lines := strings.Split(block, "\n")
	indent := func(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }
	var out []string
	for i, l := range lines {
		if !strings.HasPrefix(strings.TrimSpace(l), "runs-on:") {
			continue
		}
		in := indent(l)
		within := func(l string) bool { return strings.TrimSpace(l) == "" || indent(l) >= in }
		start, end := i, i
		for start > 0 && within(lines[start-1]) {
			start--
		}
		for end+1 < len(lines) && within(lines[end+1]) {
			end++
		}
		found := false
		for _, j := range lines[start : end+1] {
			if indent(j) == in && strings.HasPrefix(strings.TrimSpace(j), "timeout-minutes:") {
				found = true
			}
		}
		if !found {
			head := l
			if start > 0 {
				head = lines[start-1]
			}
			out = append(out, strings.TrimSpace(head))
		}
	}
	return out
}
