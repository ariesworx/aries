package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// `aries admin --server` refuses what it cannot connect by before
// dialing, with its usage.
func TestAdminServerUsage(t *testing.T) {
	t.Parallel()
	empty := t.TempDir()
	const id = "00000000-0000-4000-8000-000000000001"
	key := filepath.Join(empty, "ca.pem")
	if err := os.WriteFile(key, []byte("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		args   []string
		stderr string
	}{
		{"no project", []string{"admin", "--server", "https://aries.example.com", "project", "list"}, "--server needs --project"},
		{"a project by name", []string{"admin", "--server", "https://aries.example.com", "--project", "acme", "project", "list"}, "--project must be the project's lowercase UUID"},
		{"a URL not https", []string{"admin", "--server", "http://aries.example.com", "--project", id, "project", "list"}, `--server "http://aries.example.com"`},
		{"no URL", []string{"admin", "--project", id, "--server"}, "--server needs a value"},
		{"twice", []string{"admin", "--server", "https://a.example.com", "--server=https://b.example.com", "--project", id, "project", "list"}, "--server is given twice"},
		{"two projects", []string{"admin", "--server", "https://a.example.com", "--project", id, "--project", id, "member", "list"}, "--project is given twice"},
		// After the group's word, a flag is the group's, which has no --server.
		{"a server after the group", []string{"admin", "project", "list", "--server", "https://aries.example.com"}, "-server"},
		// The scan knows only its own three flags, so the value of another
		// that is a group's word ends it, and the --project after it is
		// not seen: refused, never misread. docs/cli.md says so.
		{"another flag whose value is a group's word", []string{"admin", "--server", "https://aries.example.com", "--display-name", "key", "--project", id, "principal", "add", "bob"}, "--server needs --project"},
		{"a CA without a server", []string{"admin", "--ca", "ca.pem", "project", "list"}, "--ca is for --server"},
		{"a CA not there", []string{"admin", "--server", "https://aries.example.com", "--project", id, "--ca", "missing.pem", "project", "list"}, "cannot read --ca missing.pem"},
		{"a CA that is a key", []string{"admin", "--server", "https://aries.example.com", "--project", id, "--ca", "ca.pem", "project", "list"}, "--ca ca.pem holds a private key"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out, errb := runCLI(t, append([]string{"-C", empty}, tc.args...)...)
			if code == 0 || out != "" || !strings.Contains(errb, tc.stderr) || !strings.Contains(errb, "fix: ") {
				t.Errorf("aries %s: exit %d, stdout %q, stderr %q; want a refusal naming %q",
					strings.Join(tc.args, " "), code, out, errb, tc.stderr)
			}
			if strings.Contains(errb, "AAAA") {
				t.Errorf("aries %s printed what the --ca file holds: %q", strings.Join(tc.args, " "), errb)
			}
		})
	}
	if help := helpText(t, "admin"); !strings.Contains(help, adminServerUsage) {
		t.Errorf("aries help admin lacks %q:\n%s", adminServerUsage, help)
	}
}

// Without --server the arguments reach the group as they were given,
// --project among them; with it, --server, --project and --ca do not.
func TestAdminServerArgs(t *testing.T) {
	t.Parallel()
	const id = "00000000-0000-4000-8000-000000000001"
	tests := []struct {
		name string
		in   []string
		want []string
		url  string
	}{
		{"none", []string{"member", "add", "bob", "--project", "acme"}, []string{"member", "add", "bob", "--project", "acme"}, ""},
		{"before the group", []string{"--server", "https://aries.example.com", "--project", id, "member", "add", "bob"}, []string{"member", "add", "bob"}, "https://aries.example.com"},
		{"inline", []string{"--server=https://aries.example.com", "-project=" + id, "member", "add", "bob"}, []string{"member", "add", "bob"}, "https://aries.example.com"},
		// The group's own --project, after its word, is the group's: the
		// project a principal joins, which need not be the connection's.
		{"the group's project", []string{"--server", "https://aries.example.com", "--project", id, "principal", "add", "bob", "--project", "first"},
			[]string{"principal", "add", "bob", "--project", "first"}, "https://aries.example.com"},
		// After the group's word, --server is the group's too, which
		// refuses it.
		{"after the group", []string{"member", "add", "bob", "--server", "https://aries.example.com", "--project", id},
			[]string{"member", "add", "bob", "--server", "https://aries.example.com", "--project", id}, ""},
		{"flags of the group before its word", []string{"--server", "https://aries.example.com", "--role", "admin", "--project", id, "member", "add", "bob"},
			[]string{"--role", "admin", "member", "add", "bob"}, "https://aries.example.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &runner{dir: t.TempDir()}
			got, err := r.adminServer(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("adminServer(%q) = %q, want %q", tc.in, got, tc.want)
			}
			switch {
			case tc.url == "" && r.server != nil:
				t.Errorf("adminServer(%q) set a server, want none", tc.in)
			case tc.url != "" && (r.server == nil || r.server.Server.URL != tc.url || r.server.Project != id):
				t.Errorf("adminServer(%q) set %+v, want %s for %s", tc.in, r.server, tc.url, id)
			}
		})
	}
}
