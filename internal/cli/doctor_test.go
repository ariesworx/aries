package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// runDoctor runs aries with args in a checkout of its own that has no
// .aries.yaml, as an agent in Claude Code, with env's variables.
func runDoctor(t *testing.T, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	home := t.TempDir()
	code := Run(t.Context(), args, Env{Stdout: &out, Stderr: &errb, Version: "v0.3.0",
		Getenv:      func(k string) string { return env[k] },
		UserHomeDir: func() (string, error) { return home, nil },
		LookPath:    func(string) (string, error) { return "/opt/aries/bin/aries", nil },
		Executable:  func() (string, error) { return "/opt/aries/bin/aries", nil }})
	return code, out.String(), errb.String()
}

func TestDoctorCommand(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "app"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "app", ".aries.yaml"), []byte("project: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"CLAUDECODE": "1"}

	code, out, errOut := runDoctor(t, env, "-C", repo, "doctor")
	// A cloned repository's name is chosen by others: quoted, and one
	// shell word in a command.
	app, word := strconv.Quote(filepath.Join(repo, "app")), "'"+filepath.Join(repo, "app")+"'"
	if code != ExitFailure || errOut != "" ||
		!strings.Contains(out, "FAIL  config ") ||
		!strings.Contains(out, "      fix (agent): run aries -C "+word+" doctor, and pass -C "+word+" to every aries command\n") ||
		!strings.Contains(out, "      fix (person): stop and tell the user: start sessions in "+app+"\n") ||
		// mcp reads the directory the process started in, which is not the
		// test's: the result line is checked as far as config.
		!strings.Contains(out, "\nresult                 aries does not work from here: config") {
		t.Errorf("aries doctor: exit %d, stderr %q, stdout\n%s", code, errOut, out)
	}

	code, out, _ = runDoctor(t, env, "-C", repo, "doctor", "--json")
	var doc struct {
		Doctor int  `json:"doctor"`
		Usable bool `json:"usable"`
		Steps  []struct {
			Step, Status string
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != ExitFailure || doc.Doctor != 1 || doc.Usable || len(doc.Steps) != 18 || doc.Steps[2].Status != "fail" {
		t.Errorf("aries doctor --json: exit %d, %v, document %s", code, err, out)
	}

	code, out, _ = runDoctor(t, env, "-C", repo, "doctor", "--step", "loaded")
	if code != ExitOK || !strings.HasPrefix(out, "note  loaded ") || strings.Count(out, "\n") != 1 {
		t.Errorf("aries doctor --step loaded: exit %d, stdout\n%s", code, out)
	}

	code, out, _ = runDoctor(t, env, "-C", "/nonexistent/x", "doctor", "--step", "config")
	if code != ExitFailure || !strings.Contains(out, `-C "/nonexistent/x": no such directory`) {
		t.Errorf("aries -C /nonexistent/x doctor: exit %d, stdout\n%s", code, out)
	}

	for _, args := range [][]string{{"doctor", "--step", "nosuchstep"}, {"doctor", "now"}} {
		if code, _, errOut := runDoctor(t, env, args...); code != ExitUsage || !strings.Contains(errOut, "usage: aries doctor") {
			t.Errorf("aries %s: exit %d, stderr %q, want a usage error", strings.Join(args, " "), code, errOut)
		}
	}
}
