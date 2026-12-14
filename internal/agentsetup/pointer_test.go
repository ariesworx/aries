package agentsetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var block = strings.Join(pointerLines(""), "\n") + "\n"

func TestPointer(t *testing.T) {
	t.Parallel()
	crlf := strings.Join(pointerLines("\r"), "\n") + "\n"
	tests := []struct {
		name, in, want string
		result         Result
		// removed is what Remove leaves of want.
		removed string
	}{
		{name: "new file", want: block, result: Added},
		{name: "blank file", in: "\n\n", want: block, result: Added},
		{name: "appends after other content", in: "# Project\n\nRules.\n",
			want: "# Project\n\nRules.\n\n" + block, result: Added, removed: "# Project\n\nRules.\n"},
		{name: "no final newline", in: "# Project",
			want: "# Project\n\n" + block, result: Added, removed: "# Project\n"},
		{name: "replaces an old block in place", result: Updated,
			in:      "# P\n\n<!-- aries:begin -->\nold words\n<!-- aries:end -->\n\n## Later\n",
			want:    "# P\n\n" + block + "\n## Later\n",
			removed: "# P\n\n\n## Later\n"},
		{name: "keeps a CRLF file CRLF", in: "# P\r\n", result: Added,
			want: "# P\r\n\r\n" + crlf, removed: "# P\r\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, res, err := applyPointer([]byte(tc.in), markdownBlock)
			if err != nil || res != tc.result || string(out) != tc.want {
				t.Fatalf("apply: %s %v\n%q\nwant %s\n%q", res, err, out, tc.result, tc.want)
			}
			if again, res, err := applyPointer(out, markdownBlock); err != nil || res != Unchanged || string(again) != string(out) {
				t.Fatalf("second apply: %s %v\n%q", res, err, again)
			}
			if !pointerRegistered(out, markdownBlock) || pointerRegistered([]byte(tc.in), markdownBlock) {
				t.Fatal("pointerRegistered disagrees")
			}
			rm, res, err := removePointer(out, markdownBlock)
			if err != nil || res != Removed || string(rm) != tc.removed {
				t.Fatalf("remove: %s %v\n%q\nwant %q", res, err, rm, tc.removed)
			}
			if again, res, _ := removePointer(rm, markdownBlock); res != Unchanged || string(again) != string(rm) {
				t.Fatalf("second remove: %s", res)
			}
		})
	}
}

func TestPointerRefusesBrokenMarkers(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"<!-- aries:begin -->\nno end\n",
		"stray\n<!-- aries:end -->\n",
		"<!-- aries:begin -->\n<!-- aries:begin -->\n<!-- aries:end -->\n",
	} {
		if _, _, err := applyPointer([]byte(in), markdownBlock); err == nil {
			t.Errorf("apply accepted %q", in)
		}
		if _, _, err := removePointer([]byte(in), markdownBlock); err == nil {
			t.Errorf("remove accepted %q", in)
		}
	}
}

func TestPointerBlockIsShort(t *testing.T) {
	t.Parallel()
	if n := strings.Count(block, "\n"); n < 3 || n > 5 {
		t.Fatalf("pointer block is %d lines", n)
	}
	for _, w := range []string{"aries", "prime", "start", "finish"} {
		if !strings.Contains(block, w) {
			t.Errorf("pointer block lacks %q", w)
		}
	}
}

// The block leads with the MCP tools as the way, says never the command,
// and gives the reason: no permission prompt, typed results and the
// session's identity (ar-rzedonot).
func TestPointerLeadsWithTheMCPTools(t *testing.T) {
	t.Parallel()
	if len(pointerBody) < 2 || !strings.HasPrefix(pointerBody[1], "Track work with the `aries` MCP tools") {
		t.Fatalf("the block's first sentence does not lead with the MCP tools: %q", pointerBody)
	}
	for _, w := range []string{"never the `aries` command", "no permission prompt", "typed results", "session's identity"} {
		if !strings.Contains(pointerBody[1], w) {
			t.Errorf("the block's first sentence lacks %q: %q", w, pointerBody[1])
		}
	}
}

// The block gives the fallback for a session whose tools did not load,
// after the instruction to use them (docs/design/setup.md §4 item 3).
// Its token figure is held in internal/mcpserver, by budget.go's estimate.
func TestPointerGivesTheFallback(t *testing.T) {
	t.Parallel()
	if !strings.HasSuffix(pointerBody[1], " "+Fallback) {
		t.Errorf("the block's first sentence does not end with the fallback %q: %q", Fallback, pointerBody[1])
	}
	for _, w := range []string{"`aries doctor`", "--json", "`aries help agent`"} {
		if !strings.Contains(Fallback, w) {
			t.Errorf("the fallback lacks %q: %q", w, Fallback)
		}
	}
}

// The block says why the tools may be missing, before the fallback: they
// load only in a session started in the repository's checkout, or one
// set up with --global --dir. A cloud session on several repositories
// starts in their parent and has none (ar-auy3npup).
func TestPointerSaysWhereTheToolsLoad(t *testing.T) {
	t.Parallel()
	cause := strings.Index(pointerBody[1], "only in a session started in this repository's checkout")
	if cause < 0 || !strings.Contains(pointerBody[1], "`aries setup claude-code --global --dir`") {
		t.Fatalf("the block does not say where the tools load: %q", pointerBody[1])
	}
	if cause > strings.Index(pointerBody[1], Fallback) {
		t.Errorf("the block gives the fallback before the cause: %q", pointerBody[1])
	}
}

// A block written before the wording changed is not current: `aries setup
// --check` (pointerRegistered) reports it, and `setup --write` replaces it
// in place (applyPointer says Updated), leaving the file's other text.
func TestPointerOlderWordingNeedsAnUpdate(t *testing.T) {
	t.Parallel()
	old := "# P\n\n<!-- aries:begin -->\n## Issue tracking: aries\n" +
		"Track work with the `aries` MCP tools; never shell out to `aries` for it.\n" +
		"Call `prime` when a session starts, unless its output is already in context; then `start` takes an issue. " +
		"End with `handoff` and state `done`; use `finish` only where nothing waits on a check, a review or a person.\n" +
		"<!-- aries:end -->\n\n## Later\n"
	if pointerRegistered([]byte(old), markdownBlock) {
		t.Fatal("the earlier block counts as current")
	}
	out, res, err := applyPointer([]byte(old), markdownBlock)
	if err != nil || res != Updated || !pointerRegistered(out, markdownBlock) || !strings.HasSuffix(string(out), "\n## Later\n") {
		t.Fatalf("apply: %s %v\n%s", res, err, out)
	}
}

// Where a project's workflow requires a check or a review, finish is
// refused (mcpserver.Instructions), so the pointer must not send an agent
// to finish as the way its work ends.
func TestPointerEndsWithHandoff(t *testing.T) {
	t.Parallel()
	for _, w := range []string{"`handoff`", "state `done`"} {
		if !strings.Contains(block, w) {
			t.Errorf("pointer block lacks %s:\n%s", w, block)
		}
	}
	if strings.Contains(block, "`finish` closes") {
		t.Errorf("pointer block says finish ends the work:\n%s", block)
	}
}

// AGENTS.md carries this pointer, and a change to one must come with the
// other: setup writes the block, and the repository's own copy must match.
func TestAgentsMDCarriesThePointer(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "..", "AGENTS.md")) //nolint:gosec // this repository's file, named by the test
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	start := strings.Index(text, beginMarker)
	end := strings.Index(text, endMarker)
	if start < 0 || end < start {
		t.Fatal("AGENTS.md has no aries:begin ... aries:end block")
	}
	if got := text[start:end+len(endMarker)] + "\n"; got != block {
		t.Errorf("AGENTS.md's pointer block:\n%s\nwant pointer.go's:\n%s", got, block)
	}
}

func TestCursorRule(t *testing.T) {
	t.Parallel()
	a := Agents["cursor"]
	var rule Target
	for _, tg := range a.Targets(false) {
		if tg.Kind == KindPointer {
			rule = tg
		}
	}
	if rule.Path != ".cursor/rules/aries.mdc" {
		t.Fatalf("cursor pointer target %+v", rule)
	}
	out, res, err := rule.Apply(nil, DefaultEntry)
	if err != nil || res != Added || !strings.HasPrefix(string(out), "---\ndescription: ") ||
		!strings.Contains(string(out), "\nalwaysApply: true\n---\n") || !strings.HasSuffix(string(out), block) {
		t.Fatalf("new rule: %s %v\n%s", res, err, out)
	}
	if again, res, _ := rule.Apply(out, DefaultEntry); res != Unchanged || string(again) != string(out) {
		t.Fatalf("second apply: %s", res)
	}
	if _, res, _ := rule.Apply([]byte("---\nalwaysApply: false\n---\nold\n"), DefaultEntry); res != Updated {
		t.Fatalf("stale rule: %s", res)
	}
	if !rule.Registered(out, DefaultEntry) {
		t.Fatal("not registered")
	}
	// The whole file is Aries's: removing leaves nothing.
	if rm, res, err := rule.Remove(out, DefaultEntry); err != nil || res != Removed || len(rm) != 0 {
		t.Fatalf("remove: %s %v %q", res, err, rm)
	}
}

func TestOnlyBlockFileEmptiesOnRemove(t *testing.T) {
	t.Parallel()
	out, _, _ := applyPointer(nil, markdownBlock)
	if rm, res, err := removePointer(out, markdownBlock); err != nil || res != Removed || len(rm) != 0 {
		t.Fatalf("%s %v %q", res, err, rm)
	}
}
