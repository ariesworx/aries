package e2e

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/cli"
)

// doctorDoc is `aries doctor --json`'s document, as far as these tests
// read it.
type doctorDoc struct {
	Doctor int  `json:"doctor"`
	Usable bool `json:"usable"`
	Steps  []struct {
		Step   string `json:"step"`
		Status string `json:"status"`
		Found  string `json:"found"`
		Fixes  []struct {
			Fix, Who, Then string
		} `json:"fixes"`
	} `json:"steps"`
}

// status is the status of the step named name.
func (d doctorDoc) status(name string) (status, found string) {
	for _, s := range d.Steps {
		if s.Step == name {
			return s.Status, s.Found
		}
	}
	return "", ""
}

// TestDoctorWorks runs `aries doctor` against the world's daemon over
// SSH and over HTTPS: every step aries needs passes, and the result
// line says aries works from here.
func TestDoctorWorks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		opts daemonOpts
	}{{"over SSH", daemonOpts{ssh: true}}, {"over HTTPS", daemonOpts{https: true}}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, tc.opts)
			alice := w.newUser("alice", "")
			r := alice.run("v0.2.0", "doctor", "--json")
			d := decode[doctorDoc](t, r.stdout)
			if d.Doctor != 1 || !d.Usable {
				t.Errorf("aries doctor --json: exit %d, usable %t, want usable\n%s%s", r.code, d.Usable, r.stdout, r.stderr)
			}
			for _, name := range []string{"config", "config-file", "transport", "reach", "credential", "access", "clock"} {
				if status, found := d.status(name); status != "ok" {
					t.Errorf("%s = %s %q, want ok", name, status, found)
				}
			}
			if _, found := d.status("access"); !strings.HasPrefix(found, "alice, project "+project) {
				t.Errorf("access found %q, want alice and the project", found)
			}
			text := alice.run("v0.2.0", "doctor").stdout
			if !strings.Contains(text, "\nresult                 aries works from here") {
				t.Errorf("aries doctor's result line does not say it works:\n%s", text)
			}
		})
	}
}

// TestDoctorUnknownKey pins that a key the server does not know fails at
// access, with the server's refusal quoted, after credential passed.
func TestDoctorUnknownKey(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	stranger := w.newUser("", "")
	r := stranger.run("v0.2.0", "doctor", "--json")
	d := decode[doctorDoc](t, r.stdout)
	if r.code != cli.ExitFailure || d.Usable {
		t.Errorf("aries doctor with an unknown key: exit %d, usable %t, want 1 and false", r.code, d.Usable)
	}
	if status, _ := d.status("credential"); status != "ok" {
		t.Errorf("credential = %s, want ok: the key is there\n%s", status, r.stdout)
	}
	if status, found := d.status("access"); status != "fail" || !strings.Contains(found, `"`) {
		t.Errorf("access = %s %q, want it to fail quoting the server", status, found)
	}
	if status, found := d.status("clock"); status != "skip" || found != "(needs access)" {
		t.Errorf("clock = %s %q, want skip (needs access)", status, found)
	}
	text := stranger.run("v0.2.0", "doctor").stdout
	if !strings.Contains(text, "\nresult                 aries does not work from here: access") {
		t.Errorf("aries doctor's result line does not name access:\n%s", text)
	}
}

// TestDoctorConfigOneDown runs doctor from the directory above a
// checkout: it fails at config and names the checkout's .aries.yaml, one
// directory down, with the -C an agent passes next.
func TestDoctorConfigOneDown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice := w.newUser("alice", "")
	above := filepath.Dir(alice.repo)
	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	code := cli.Run(ctx, []string{"-C", above, "doctor"}, cli.Env{Stdout: &out, Stderr: &errb,
		Getenv: func(k string) string { return alice.env[k] }, Version: "v0.2.0"})
	want := filepath.Join(alice.repo, ".aries.yaml") + " is one directory down"
	if code != cli.ExitFailure || !strings.Contains(out.String(), "FAIL  config ") || !strings.Contains(out.String(), want) ||
		!strings.Contains(out.String(), "fix (agent): run aries -C "+alice.repo+" doctor") {
		t.Errorf("aries -C %s doctor: exit %d, want config to fail naming %s\n%s%s", above, code, want, out.String(), errb.String())
	}
}
