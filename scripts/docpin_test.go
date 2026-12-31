package scripts_test

import (
	"regexp"
	"strings"
	"testing"
)

// pinGuides are the guides that say which release the cloud image pins.
var pinGuides = []string{
	"docs/agents.md",
	"docs/claude-code-setup.md",
	"docs/codex-cli-setup.md",
	"docs/cursor-grok-setup.md",
	"docs/gemini-cli-setup.md",
	"docs/setup.md",
}

// TestDocsNameThePinnedRelease holds what the guides say the cloud
// image pins now to version= in cloud-agent-install.sh, so that moving
// the pin fails here until the guides say what the new one does. A pin
// in the past tense ("pinned v0.10.0 until") is history, and is left.
func TestDocsNameThePinnedRelease(t *testing.T) {
	t.Parallel()
	m := regexp.MustCompile(`(?m)^version=(v\d+\.\d+\.\d+)$`).FindStringSubmatch(read(t, "scripts/cloud-agent-install.sh"))
	if m == nil {
		t.Fatal("scripts/cloud-agent-install.sh has no version= line")
	}
	pinned := m[1]
	// "pins v0.11.0", "pins, v0.11.0", "now pins v0.11.0", "pin is
	// still v0.11.0", "the release the script pins, v0.11.0", "the
	// pinned client, v0.11.0", "install runs v0.11.0".
	present := regexp.MustCompile(`\b(?:pins,?|pin is(?: still)?|pinned client,?|install(?:s)? runs)\s+(v\d+\.\d+\.\d+)`)
	seen := 0
	for _, path := range pinGuides {
		text := strings.Join(strings.Fields(read(t, path)), " ")
		for _, sm := range present.FindAllStringSubmatch(text, -1) {
			seen++
			if sm[1] != pinned {
				t.Errorf("%s says %q; cloud-agent-install.sh pins %s", path, sm[0], pinned)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no guide names the pinned release; the test reads nothing")
	}
}
