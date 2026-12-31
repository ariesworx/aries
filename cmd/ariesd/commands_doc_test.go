package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// commandOf returns a usage line's command: its words before the first
// flag or argument ("control init", "status").
func commandOf(s string) string {
	var words []string
	for w := range strings.FieldsSeq(s) {
		if strings.HasPrefix(w, "[") || strings.HasPrefix(w, "-") || strings.Contains(w, "|") || strings.ToLower(w) != w {
			break
		}
		words = append(words, w)
	}
	return strings.Join(words, " ")
}

// storeFlags are those the note below the table gives every command
// that opens the store, rather than each row.
var storeFlags = []string{"--config", "--dsn"}

// TestCommandsTable holds the table of docs/server.md, ariesd commands,
// to the usage text both ways: a row for each command, no row for a
// command there is not, and each flag of a command in that command's
// rows (or, for --config and --dsn, in the note below the table).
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
	// rows maps each command to the text of its rows: the command cell
	// and what it does.
	rows := map[string]string{}
	for line := range strings.Lines(section) {
		rest, ok := strings.CutPrefix(line, "| `")
		if !ok {
			continue
		}
		cell, _, _ := strings.Cut(rest, "`")
		rows[commandOf(cell)] += line
	}
	note := section[strings.LastIndex(section, "|\n")+2:]
	flag := regexp.MustCompile(`--[a-z][a-z-]*|\B-o\b`)
	text, _, _ := strings.Cut(usage, "\n\n")
	var cmds []string
	for line := range strings.Lines(text) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "ariesd ")
		if !ok {
			continue
		}
		cmd := commandOf(rest)
		cmds = append(cmds, cmd)
		row, ok := rows[cmd]
		if !ok {
			t.Errorf("docs/server.md, ariesd commands has no row for `ariesd %s`", cmd)
			continue
		}
		for _, f := range flag.FindAllString(rest, -1) {
			if slices.Contains(storeFlags, f) && cmd != "serve" && cmd != "stdio" && cmd != "status" {
				if !strings.Contains(note, "`"+f) {
					t.Errorf("docs/server.md, ariesd commands: the note below the table does not name %s, a flag of `ariesd %s`", f, cmd)
				}
				continue
			}
			if !regexp.MustCompile(`[\x60\[ ]` + regexp.QuoteMeta(f) + `\b`).MatchString(row) {
				t.Errorf("docs/server.md, ariesd commands: the row of `ariesd %s` does not name %s", cmd, f)
			}
		}
	}
	if len(cmds) < 10 {
		t.Fatalf("read %d commands from the usage text; want them all", len(cmds))
	}
	for cmd := range rows {
		if !slices.Contains(cmds, cmd) {
			t.Errorf("docs/server.md, ariesd commands has a row for `ariesd %s`, which the usage text does not list", cmd)
		}
	}
}
