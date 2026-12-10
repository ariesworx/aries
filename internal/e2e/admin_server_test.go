package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// TestAdminServer runs `aries admin --server URL --project UUID --ca
// FILE` as a new server's first admin does, before any repository has a
// .aries.yaml: the key is ARIES_KEY_FILE's, the server and its CA are
// the command line's, and the project made prints a .aries.yaml that
// connects. Run from a repository whose .aries.yaml names another
// project, --server's project is the one acted on.
func TestAdminServer(t *testing.T) {
	t.Parallel()
	pinnedOnce(t)
	w := newWorld(t, daemonOpts{many: true, https: true, admins: []string{"dana"}})
	w.member("alice", project, store.RoleMember)
	d := w.newUser("dana", "")
	alice := w.newUser("alice", "")

	// dana's machine, with no .aries.yaml: the key by ARIES_KEY_FILE, the
	// CA in a file of its own.
	if err := os.Remove(filepath.Join(d.repo, ".aries.yaml")); err != nil {
		t.Fatal(err)
	}
	d.env["ARIES_KEY_FILE"] = filepath.Join(d.repo, "id_ed25519")
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte(w.web.ca), 0o600); err != nil {
		t.Fatal(err)
	}
	server := []string{"admin", "--server", w.web.url, "--project", project, "--ca", ca}

	if e := d.refused(proto.CodeInvalid, "admin", "project", "list"); !strings.Contains(e.Message, ".aries.yaml not found") {
		t.Fatalf("admin with no .aries.yaml and no --server: %+v", e)
	}
	if out := d.ok(append(server, "project", "list")...); !strings.Contains(out, project) {
		t.Fatalf("project list over --server:\n%s", out)
	}
	out := d.ok(append(server, "project", "add", "web", "--prefix", "web")...)
	m := uuidLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("project add printed no project id:\n%s", out)
	}
	_, config, _ := strings.Cut(out, "\n\n")
	want := "project: " + m[1] + "\nserver:\n" + w.httpsConfig()
	if config != want {
		t.Fatalf("project add over --server printed\n%s\nwant\n%s", config, want)
	}
	// The group's own --project, after its word, is the group's: the
	// installer's "Add someone" line, given --server.
	if got := d.ok(append(server, "principal", "add", "carol", "--project", "web")...); got != "principal carol added, a member of project web\n" {
		t.Errorf("principal add --project web over --server for the first project: %q", got)
	}
	if got := d.ok(append(server, "principal", "add", "erin")...); got != "principal erin added, a member of project first\n" {
		t.Errorf("principal add over --server, with no --project of its own: %q", got)
	}
	// The printed config connects.
	inWeb := d.in(config)
	if got := inWeb.ok("admin", "member", "add", "alice"); got != "alice added to project web as member\n" {
		t.Errorf("member add from the new project's repository: %q", got)
	}

	// alice's repository names the first project; with --server naming
	// web, what she asks is of web, which she joined as a member: the
	// server lets her in, and refuses her web's member list.
	aliceWeb := []string{"admin", "--server", w.web.url, "--project", m[1], "--ca", ca}
	alice.env["ARIES_KEY_FILE"] = filepath.Join(alice.repo, "id_ed25519")
	if e := alice.refused(proto.CodeForbidden, append(aliceWeb, "member", "list")...); !strings.Contains(e.Message, m[1]) {
		t.Errorf("member list over --server from a repository of another project: %+v, want it of project %s", e, m[1])
	}
}
