package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/store"
)

// TestExportProject exports one project's whole schema, from a server
// of many projects, while the project is active and while it is
// archived (decision 103): a dump in pg_dump's custom format, mode 0600,
// that holds that schema's tables and no other schema's.
func TestExportProject(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	if got := s.run(t, "", controlCmd, "init", "--name", "acme", "--authorized-keys", writeKeys(t)); got.err != nil {
		t.Fatalf("control init: %v", got.err)
	}
	p := addSecond(t, s)
	dsn, err := store.SchemaDSN(s.dsn, p.Schema)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), dsn, store.Options{Prefix: p.Prefix})
	if err != nil {
		t.Fatal(err)
	}
	dana := store.Actor{Principal: "dana", Session: "s", Machine: "m"}
	if _, err := st.Create(t.Context(), dana, store.NewIssue{Title: "kept in the export"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	export := func(t *testing.T, project string) string {
		t.Helper()
		file := filepath.Join(t.TempDir(), "project.dump")
		got := s.run(t, "", exportCmd, "--project", project, "-o", file)
		if got.err != nil {
			t.Fatalf("export of %s: %v", project, got.err)
		}
		if !strings.Contains(got.stderr, "exported project other (schema aries_other) to "+file) {
			t.Errorf("export said %q, want the project, its schema and the file", got.stderr)
		}
		fi, err := os.Stat(file)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("the export is %v (%v), want a file of mode 0600", fi, err)
		}
		head, err := os.ReadFile(file) //nolint:gosec // the test's own file
		if err != nil || !bytes.HasPrefix(head, []byte(pgdmpMagic)) {
			t.Fatalf("the export does not begin %q (%v)", pgdmpMagic, err)
		}
		bin, err := exec.LookPath("pg_restore")
		if err != nil {
			t.Fatalf("pg_restore, beside the postgres the test ran: %v", err)
		}
		out, err := exec.CommandContext(t.Context(), bin, "--list", file).Output() //nolint:gosec // pg_restore from PATH, the test's file
		if err != nil {
			t.Fatalf("pg_restore --list: %v", err)
		}
		return string(out)
	}
	check := func(t *testing.T, list string) {
		t.Helper()
		for _, want := range []string{"TABLE " + p.Schema + " issues ", "TABLE DATA " + p.Schema + " issues "} {
			if !strings.Contains(list, want) {
				t.Errorf("the export's table of contents lacks %q:\n%s", want, list)
			}
		}
		for _, other := range []string{s.db, s.controlSchema} {
			if strings.Contains(list, " "+other+" ") {
				t.Errorf("the export of %s holds schema %s too:\n%s", p.Schema, other, list)
			}
		}
	}

	t.Run("active", func(t *testing.T) { check(t, export(t, second)) })
	c := s.control(t)
	if _, err := c.ArchiveProject(t.Context(), dana, second); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	t.Run("archived", func(t *testing.T) { check(t, export(t, second)) })

	t.Run("refused", func(t *testing.T) {
		existing := filepath.Join(t.TempDir(), "there.dump")
		if err := os.WriteFile(existing, []byte("kept"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := s.run(t, "", exportCmd, "--project", second, "-o", existing); got.err == nil || !strings.Contains(got.err.Error(), "fix:") {
			t.Errorf("export over a file already there = %v, want a refusal with a fix", got.err)
		}
		if b, _ := os.ReadFile(existing); string(b) != "kept" { //nolint:gosec // the test's own file
			t.Errorf("the file already there holds %q after the refusal, want it untouched", b)
		}
		missing := filepath.Join(t.TempDir(), "none.dump")
		if got := s.run(t, "", exportCmd, "--project", "cccccccc-cccc-4ccc-8ccc-cccccccccccc", "-o", missing); got.err == nil ||
			!strings.Contains(got.err.Error(), "is not one of this server's") {
			t.Errorf("export of an unknown project = %v, want it refused", got.err)
		}
		if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refused export left %s behind (%v)", missing, err)
		}
	})
}

// TestExportUsage pins what export refuses before it reaches a database.
func TestExportUsage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no file", nil, "export needs -o FILE"},
		{"an argument", []string{"-o", "x.dump", "more"}, "export takes no arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := adminEnv{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, getenv: func(string) string { return "" }}
			err := exportCmd(t.Context(), env, tc.args)
			if _, ok := errors.AsType[usageError](err); !ok || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("export %v = %v, want a usage error saying %q", tc.args, err, tc.want)
			}
		})
	}
}
