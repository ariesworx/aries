package depcheck

import (
	"regexp"
	"strings"
	"testing"
)

var (
	envVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	envSHA256  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// workflowEnv returns the top-level env: of a workflow as NAME: VALUE,
// the values unquoted.
func workflowEnv(text string) map[string]string {
	env := map[string]string{}
	in := false
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "env:":
			in = true
			continue
		case !strings.HasPrefix(line, " ") && strings.TrimSpace(line) != "":
			in = false
		}
		if !in || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		env[name] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return env
}

// TestChecksumPins holds each tool a workflow downloads by checksum to
// rule 4: a deps.allow line at scope tools, and in its workflow's env a
// version and the SHA-256 of the release's file, neither left empty.
func TestChecksumPins(t *testing.T) {
	t.Parallel()
	allow := readAllow(t)
	for path, pin := range checksumPinned {
		e, ok := allow[path]
		switch {
		case !ok:
			t.Errorf("%s downloads %s, which deps.allow does not list; add its line, scope tools (AGENTS.md, rule 4)", pin.workflow, path)
		case e.scope != scopeTools:
			t.Errorf("deps.allow:%d scopes %s %s, want tools", e.line, path, e.scope)
		}
		env := workflowEnv(readFile(t, pin.workflow))
		if v := env[pin.version]; !envVersion.MatchString(v) {
			t.Errorf("%s: %s is %q, want the version of %s, such as v1.2.3", pin.workflow, pin.version, v, path)
		}
		if v := env[pin.sha256]; !envSHA256.MatchString(v) {
			t.Errorf("%s: %s is %q, want the SHA-256 of %s's release file, 64 hex digits", pin.workflow, pin.sha256, v, path)
		}
	}
}

func TestWorkflowEnv(t *testing.T) {
	t.Parallel()
	got := workflowEnv("name: x\nenv:\n  # a comment\n  A: v1.0.0\n  B: \"quoted\"\njobs:\n  j:\n    env:\n      C: no\n")
	if len(got) != 2 || got["A"] != "v1.0.0" || got["B"] != "quoted" {
		t.Errorf("workflowEnv = %v, want A and B alone", got)
	}
}
