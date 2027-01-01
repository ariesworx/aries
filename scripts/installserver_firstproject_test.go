package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/exectest"
)

// shFunc returns the installer's function name, from its `name() {`
// line to the `}` that closes it, or its one line, or fails the test.
func shFunc(t *testing.T, name string) string {
	t.Helper()
	script := read(t, installServer)
	i := strings.Index(script, "\n"+name+"() {")
	if i < 0 {
		t.Fatalf("%s has no function %s", installServer, name)
	}
	rest := script[i+1:]
	if line, _, _ := strings.Cut(rest, "\n"); strings.HasSuffix(line, "}") {
		return line + "\n"
	}
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		t.Fatalf("%s: cannot find the end of %s", installServer, name)
	}
	return rest[:end+3]
}

// harnessStubs stand in for what the installer's functions call that
// needs root or a machine: they print what they would do.
const harnessStubs = `set -eu
say() { printf '%s\n' "$*"; }
die() { printf 'install-server.sh: %s\n' "$1" >&2; if [ -n "${2:-}" ]; then printf 'fix: %s\n' "$2" >&2; fi; exit 1; }
ok() { printf '   ok: %s\n' "$*"; }
note() { printf '   %s\n' "$*"; }
step() { printf '\n%s. %s\n' "$1" "$2"; }
meta() { :; }
ensure_dir() { :; }
check_connection() { :; }
the_dsn() { printf 'postgresql:///aries?host=/var/run/postgresql\n'; }
the_transports() { printf '[https]\n'; }
the_url() { printf 'https://aries.example.com\n'; }
the_host() { printf 'aries.example.com\n'; }
the_domain() { printf 'aries.example.com\n'; }
# install -o O -g G -m M SRC DST, without the owner, which needs root; the
# mode is set, so that a test reads the one the installer asked for.
install() { _m=''; while [ $# -gt 2 ]; do if [ "$1" = -m ]; then _m=$2; fi; shift; done; cp "$1" "$2"; if [ -n "$_m" ]; then chmod "$_m" "$2"; fi; }
dry=0 changes=0 pending=''
admin=alice control_schema=aries_control db_password_file='' https_on=1 tls=acme
`

// runHarness runs body after the stubs and the installer's functions
// named, in dir, with env added, and returns its exit code and output.
func runHarness(t *testing.T, dir string, env []string, funcs []string, body string) (int, string) {
	t.Helper()
	var b strings.Builder
	b.WriteString(harnessStubs)
	for _, f := range funcs {
		b.WriteString(shFunc(t, f))
	}
	b.WriteString(body)
	script := filepath.Join(dir, "harness.sh")
	if err := os.WriteFile(script, []byte(b.String()), 0o700); err != nil { //nolint:gosec // an executable fixture in a test directory
		t.Fatal(err)
	}
	cmd := exec.Command("sh", script) //nolint:gosec // a harness around the repository's functions
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), string(out)
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, string(out)
}

// --prefix is written to a new config file as prefix:, after project:,
// and a config written without it has none, so ariesd's default holds.
func TestInstallServerConfigPrefix(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	const id = "6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
	for _, tc := range []struct{ prefix, want string }{
		{"acme", "project: " + id + "\nprefix: acme\nsystemd_unit:"},
		{"", "project: " + id + "\nsystemd_unit:"},
	} {
		code, out := runHarness(t, t.TempDir(), nil, []string{"the_config"}, "releases=''\nhttps_on=0\nprefix='"+tc.prefix+"'\nthe_config "+id+"\n")
		if code != 0 || !strings.Contains(out, tc.want) {
			t.Errorf("the_config with prefix %q = exit %d:\n%s\nwant it to hold %q", tc.prefix, code, out, tc.want)
		}
	}
}

// On a rerun, the config file is the operator's: a --prefix other than
// the adopted project's stops the run and changes nothing, and the same
// one, or none, goes on.
func TestInstallServerRerunPrefix(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	tests := []struct {
		name, have, prefix string
		refused            string
	}{
		{name: "none given", have: "", prefix: ""},
		{name: "the default given", have: "", prefix: "ar"},
		{name: "another than the default", have: "", prefix: "acme", refused: "gives the first project the prefix ar, not acme"},
		{name: "the config's", have: "acme", prefix: "acme"},
		{name: "another than the config's", have: "acme", prefix: "web", refused: "gives the first project the prefix acme, not web"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			config := filepath.Join(dir, "ariesd.yaml")
			text := "dsn: postgresql:///aries?host=/var/run/postgresql\nproject: 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f\n"
			if tc.have != "" {
				text += "prefix: " + tc.have + "\n"
			}
			text += "systemd_unit: ariesd.service\nadmins: [alice]\ncontrol_schema: aries_control\ntransports: [https]\n"
			if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			code, out := runHarness(t, dir, nil, []string{"setting", "write_config"},
				"disable_ssh=0\nconfig='"+config+"'\nprefix='"+tc.prefix+"'\nwrite_config\n")
			after, err := os.ReadFile(config) //nolint:gosec // the test's own file
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != text {
				t.Errorf("write_config changed the config file:\n%s", after)
			}
			if tc.refused == "" {
				if code != 0 {
					t.Errorf("write_config with --prefix %q on a config of prefix %q = exit %d:\n%s", tc.prefix, tc.have, code, out)
				}
				return
			}
			if code == 0 || !strings.Contains(out, tc.refused) || !strings.Contains(out, "\nfix: an adopted project keeps its prefix") {
				t.Errorf("write_config with --prefix %q on a config of prefix %q = exit %d:\n%s\nwant a refusal naming %q, with its fix", tc.prefix, tc.have, code, out, tc.refused)
			}
		})
	}
}

// write_aries_yaml writes the first project's .aries.yaml, leaves it on a
// rerun that would write the same, rewrites it when what it says
// changes, and writes nothing when sshd's host key has no fingerprint.
func TestInstallServerFirstProjectFile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	// A stand-in ssh-keygen prints the fingerprint the file FPR holds, or
	// fails when it holds nothing.
	// The P-384 key's fingerprint is the file FPR384's.
	fprFile := filepath.Join(dir, "fpr")
	fpr384File := filepath.Join(dir, "fpr384")
	keygen := "#!/bin/sh\nf=$(cat '" + fprFile + "')\ncase $2 in *ecdsa384*) f=$(cat '" + fpr384File + "') ;; esac\n" +
		"[ -n \"$f\" ] || { echo 'no key' >&2; exit 1; }\nprintf '256 %s root@example.com (ED25519)\\n' \"$f\"\n"
	if err := exectest.WriteFile(filepath.Join(bin, "ssh-keygen"), []byte(keygen), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "first-project.aries.yaml")
	env := []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
	funcs := []string{"install_new", "the_aries_yaml", "write_aries_yaml"}
	legacy := "0"
	runP384 := func(ssh, fpr, serve, fpr384 string) (int, string) {
		t.Helper()
		if err := os.WriteFile(fprFile, []byte(fpr), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fpr384File, []byte(fpr384), 0o600); err != nil {
			t.Fatal(err)
		}
		return runHarness(t, dir, env, funcs,
			"tmp='"+dir+"'\nfirst_project='"+file+"'\nssh_on="+ssh+"\nserve_p384="+serve+"\nlegacy="+legacy+"\ndry=0\nport=''\nwrite_aries_yaml 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f\necho \"changes $changes\"\n")
	}
	run := func(ssh, fpr string) (int, string) {
		t.Helper()
		return runP384(ssh, fpr, "0", "")
	}
	const https = "project: 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f\nserver:\n  url: https://aries.example.com\n"
	const fpr = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

	code, out := run("0", "")
	if got, _ := os.ReadFile(file); code != 0 || string(got) != https || !strings.Contains(out, "changes 1") { //nolint:gosec // the test's own file
		t.Fatalf("the first write = exit %d:\n%s\nthe file holds\n%s\nwant\n%s", code, out, got, https)
	}
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	// The file holds no secret, and is read by whoever sets up a
	// repository: mode 644, as the installer asks of install.
	if before.Mode().Perm() != 0o644 || !strings.Contains(out, "mode 644") {
		t.Errorf("the first write left mode %v, and said:\n%s\nwant 0644", before.Mode().Perm(), out)
	}
	code, out = run("0", "")
	after, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || !strings.Contains(out, "ok: "+file) || !strings.Contains(out, "changes 0") || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("a rerun = exit %d:\n%s\nwant the file left as it was, and no change counted", code, out)
	}
	// SSH turned on, and sshd's key unreadable: nothing is written.
	code, out = run("1", "")
	if got, _ := os.ReadFile(file); code == 0 || !strings.Contains(out, "cannot read the fingerprint of sshd's host key") || string(got) != https { //nolint:gosec // the test's own file
		t.Errorf("with no host key fingerprint = exit %d:\n%s\nthe file holds\n%s\nwant a refusal, and the file as it was", code, out, got)
	}
	// A fingerprint that is not SHA256's is no more to pin than none: an
	// MD5 one is refused the same way, and the file stays as it was.
	code, out = run("1", "MD5:aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99")
	if got, _ := os.ReadFile(file); code == 0 || !strings.Contains(out, "cannot read the fingerprint of sshd's host key") || string(got) != https { //nolint:gosec // the test's own file
		t.Errorf("with an MD5 host key fingerprint = exit %d:\n%s\nthe file holds\n%s\nwant a refusal, and the file as it was", code, out, got)
	}
	// SSH turned on: the file says so.
	want := https + "  host: aries.example.com\n  host_key: " + fpr + "\n"
	code, out = run("1", fpr)
	if got, _ := os.ReadFile(file); code != 0 || string(got) != want || !strings.Contains(out, "changes 1") { //nolint:gosec // the test's own file
		t.Errorf("with SSH on = exit %d:\n%s\nthe file holds\n%s\nwant\n%s", code, out, got, want)
	}
	// Ed25519 alone under --legacy-signing: the file takes it, since this
	// release's aries refuses it otherwise (docs/design/pqc.md §5.4).
	legacy = "1"
	code, out = run("1", fpr)
	if got, _ := os.ReadFile(file); code != 0 || string(got) != want+"crypto:\n  legacy_signing: allow\n" { //nolint:gosec // the test's own file
		t.Errorf("with Ed25519 alone under --legacy-signing = exit %d:\n%s\nthe file holds\n%s\nwant crypto: legacy_signing: allow after\n%s", code, out, got, want)
	}
	// With the P-384 host key served, both are pinned, P-384 first: this
	// release's aries sees it, and an older one Ed25519.
	const fpr384 = "SHA256:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	want = https + "  host: aries.example.com\n  host_keys:\n    - " + fpr384 + "\n    - " + fpr + "\n"
	code, out = runP384("1", fpr, "1", fpr384)
	if got, _ := os.ReadFile(file); code != 0 || string(got) != want { //nolint:gosec // the test's own file
		t.Errorf("with the P-384 host key served = exit %d:\n%s\nthe file holds\n%s\nwant\n%s", code, out, got, want)
	}
	// Its key unreadable: nothing is written.
	code, out = runP384("1", fpr, "1", "")
	if got, _ := os.ReadFile(file); code == 0 || !strings.Contains(out, "ssh_host_ecdsa384_key.pub") || string(got) != want { //nolint:gosec // the test's own file
		t.Errorf("with no P-384 fingerprint = exit %d:\n%s\nthe file holds\n%s\nwant a refusal naming the P-384 key, and the file as it was", code, out, got)
	}
}
