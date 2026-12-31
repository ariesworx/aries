package depcheck

import (
	"fmt"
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
		text := readFile(t, pin.workflow)
		env := workflowEnv(text)
		if v := env[pin.version]; !envVersion.MatchString(v) {
			t.Errorf("%s: %s is %q, want the version of %s, such as v1.2.3", pin.workflow, pin.version, v, path)
		}
		if v := env[pin.sha256]; !envSHA256.MatchString(v) {
			t.Errorf("%s: %s is %q, want the SHA-256 of %s's release file, 64 hex digits", pin.workflow, pin.sha256, v, path)
		}
		for _, err := range checkDownload(text, pin.version, pin.sha256) {
			t.Errorf("%s, %s: %v", pin.workflow, path, err)
		}
	}
}

// checkDownload returns what is missing from a workflow's download of a
// tool pinned by version and SHA-256: a curl of an https URL that names
// $VERSION into a file, and a check of that file by `sha256sum -c`
// against $SHA256, so that the pins are what the job runs.
func checkDownload(text, version, sha string) []error {
	var errs []error
	m := regexp.MustCompile(`curl [^\n]*-[A-Za-z]*o (\S+) "?https://[^"\s]*\$` + regexp.QuoteMeta(version) + `\b`).FindStringSubmatch(text)
	if m == nil {
		return []error{fmt.Errorf("no curl -o FILE of an https URL that names $%s", version)}
	}
	check := `echo "$` + sha + `  ` + m[1] + `" | sha256sum -c -`
	if !strings.Contains(text, check) {
		return append(errs, fmt.Errorf("the download %s is not checked by `%s`", m[1], check))
	}
	// The check is the next line after the download to name the file, so
	// that nothing uses it before it is checked.
	_, after, _ := strings.Cut(text, m[0])
	_, after, _ = strings.Cut(after, "\n")
	file := regexp.MustCompile(`(^|[\s"/])` + regexp.QuoteMeta(m[1]) + `($|[\s"])`)
	for line := range strings.Lines(after) {
		if !file.MatchString(strings.TrimRight(line, "\r\n")) {
			continue
		}
		if !strings.Contains(line, check) {
			errs = append(errs, fmt.Errorf("%s is used (%q) before `%s` checks it", m[1], strings.TrimSpace(line), check))
		}
		break
	}
	return errs
}

func TestCheckDownload(t *testing.T) {
	t.Parallel()
	const good = "curl -fsSLo kind \"https://example.com/$V/kind\"\necho \"$S  kind\" | sha256sum -c -\n"
	tests := []struct {
		name, text string
		bad        bool
	}{
		{"checked", good, false},
		{"no check", "curl -fsSLo kind \"https://example.com/$V/kind\"\n", true},
		{"another file checked", "curl -fsSLo kind \"https://example.com/$V/kind\"\necho \"$S  other\" | sha256sum -c -\n", true},
		{"a literal URL", "curl -fsSLo kind \"https://example.com/v1.0.0/kind\"\necho \"$S  kind\" | sha256sum -c -\n", true},
		{"plain http", "curl -fsSLo kind \"http://example.com/$V/kind\"\necho \"$S  kind\" | sha256sum -c -\n", true},
		{"used before the check", "curl -fsSLo kind \"https://example.com/$V/kind\"\ninstall -m 0755 kind \"$bin/kind\"\necho \"$S  kind\" | sha256sum -c -\n", true},
		{"used after the check", good + "install -m 0755 kind \"$bin/kind\"\n", false},
	}
	for _, tt := range tests {
		if errs := checkDownload(tt.text, "V", "S"); (len(errs) > 0) != tt.bad {
			t.Errorf("%s: checkDownload = %v, want bad %v", tt.name, errs, tt.bad)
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
