package e2e

import (
	"bytes"
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/cli"
	"github.com/ariesworx/aries/internal/offline"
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
			// The principal is the server's name for it, and quoted.
			if _, found := d.status("access"); !strings.HasPrefix(found, `"alice", project `+project) {
				t.Errorf("access found %q, want alice and the project", found)
			}
			text := alice.run("v0.2.0", "doctor").stdout
			if !strings.Contains(text, "\nresult                 aries works from here") {
				t.Errorf("aries doctor's result line does not say it works:\n%s", text)
			}
		})
	}
}

// TestDoctorLeavesTheOutbox pins that doctor sends nothing queued and
// writes nothing to the data directory: with a write queued while the
// server was away, a doctor that reaches it leaves the data directory
// byte for byte as it was, and the next command delivers the write.
func TestDoctorLeavesTheOutbox(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		opts daemonOpts
	}{{"over SSH", daemonOpts{ssh: true}}, {"over HTTPS", daemonOpts{https: true}}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, tc.opts)
			alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
			id := strings.TrimSpace(alice.ok("create", "Commented on while away"))
			w.stop()
			if out := alice.ok("comment", id, "written while away"); !strings.HasPrefix(out, "queued ") {
				t.Fatalf("aries comment with the server away printed %q, want it queued", out)
			}
			w.start()

			data := alice.env[offline.EnvDataDir]
			before := snapshot(t, data)
			r := alice.run("v0.2.0", "doctor", "--json")
			if d := decode[doctorDoc](t, r.stdout); !d.Usable || r.stderr != "" {
				t.Errorf("aries doctor --json: exit %d, usable %t, stderr %q, want usable and nothing on stderr\n%s", r.code, d.Usable, r.stderr, r.stdout)
			}
			after := snapshot(t, data)
			if !maps.Equal(before, after) {
				t.Errorf("aries doctor changed the data directory:\nbefore %v\nafter  %v", before, after)
			}
			if n := bob.comments(id); n != 0 {
				t.Errorf("after aries doctor, %s has %d comments, want the queued one still queued", id, n)
			}
			if r := alice.run("v0.2.0", "ready"); r.stderr != "aries: outbox: delivered 1\n" {
				t.Errorf("the command after doctor said %q, want the queued comment delivered", r.stderr)
			}
		})
	}
}

// snapshot is every file under dir, by its path, with its mode and
// contents.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		var b []byte
		if fi.Mode().IsRegular() {
			if b, err = os.ReadFile(path); err != nil { //nolint:gosec // the test's data directory
				return err
			}
		}
		out[path] = fi.Mode().String() + " " + string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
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
	want := strconv.Quote(filepath.Join(alice.repo, ".aries.yaml")) + " is one directory down"
	if code != cli.ExitFailure || !strings.Contains(out.String(), "FAIL  config ") || !strings.Contains(out.String(), want) ||
		!strings.Contains(out.String(), "fix (agent): run aries -C '"+alice.repo+"' doctor") {
		t.Errorf("aries -C %s doctor: exit %d, want config to fail naming %s\n%s%s", above, code, want, out.String(), errb.String())
	}
}
