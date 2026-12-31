package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// usageFlag is a flag in the usage text.
var usageFlag = regexp.MustCompile(`--[a-z][a-z-]*|\B-o\b`)

// TestCommandsTable holds the table of docs/server.md, ariesd commands,
// to the usage text: a row for each command, and each of its flags named
// in the section.
func TestCommandsTable(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "server.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n## ariesd commands\n")
	if !ok {
		t.Fatal("docs/server.md has no section ariesd commands")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	var rows []string
	for line := range strings.Lines(section) {
		cell, ok := strings.CutPrefix(line, "| `")
		if !ok {
			continue
		}
		cell, _, _ = strings.Cut(cell, "`")
		rows = append(rows, cell)
	}
	text, _, _ := strings.Cut(usage, "\n\n")
	n := 0
	for line := range strings.Lines(text) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "ariesd ")
		if !ok {
			continue
		}
		n++
		// The command is its words before the first flag or argument.
		var words []string
		for w := range strings.FieldsSeq(rest) {
			if strings.HasPrefix(w, "[") || strings.HasPrefix(w, "-") || strings.Contains(w, "|") || strings.ToLower(w) != w {
				break
			}
			words = append(words, w)
		}
		cmd := strings.Join(words, " ")
		found := false
		for _, r := range rows {
			if r == cmd || strings.HasPrefix(r, cmd+" ") {
				found = true
			}
		}
		if !found {
			t.Errorf("docs/server.md, ariesd commands has no row for `ariesd %s`", cmd)
		}
		for _, f := range usageFlag.FindAllString(rest, -1) {
			if !strings.Contains(section, "`"+f) && !strings.Contains(section, " "+f+" ") && !strings.Contains(section, "["+f) {
				t.Errorf("docs/server.md, ariesd commands does not name %s, a flag of `ariesd %s`", f, cmd)
			}
		}
	}
	if n < 10 {
		t.Fatalf("read %d commands from the usage text; want them all", n)
	}
}
