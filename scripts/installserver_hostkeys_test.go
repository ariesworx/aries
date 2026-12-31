package scripts_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The host key drop-in names each of Ubuntu's default host keys there
// is, in sshd's order, and the P-384 key, so that a default key an
// admin removed stays removed (the maintainer's decision, 31 Dec 2026);
// and docs/server.md says the same of the file it shows.
func TestInstallServerHostKeysDropin(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	for _, tc := range []struct {
		name string
		have []string // the default keys there are
		want []string // the keys the drop-in names, in order
	}{
		{"Ubuntu's three", []string{"rsa", "ecdsa", "ed25519"}, []string{"rsa", "ecdsa", "ed25519", "ecdsa384"}},
		{"RSA removed by an admin", []string{"ecdsa", "ed25519"}, []string{"ecdsa", "ed25519", "ecdsa384"}},
		{"Ed25519 alone", []string{"ed25519"}, []string{"ed25519", "ecdsa384"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for _, k := range tc.have {
				if err := os.WriteFile(filepath.Join(dir, "ssh_host_"+k+"_key"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			code, out := runHarness(t, dir, nil, []string{"sshd_hostkeys"}, "sshd_dir='"+dir+"'\nsshd_hostkeys\n")
			var want strings.Builder
			for _, k := range tc.want {
				want.WriteString("HostKey " + filepath.Join(dir, "ssh_host_"+k+"_key") + "\n")
			}
			if code != 0 || out != want.String() {
				t.Errorf("sshd_hostkeys with %q = exit %d:\n%s\nwant\n%s", tc.have, code, out, want.String())
			}
		})
	}
	// The guide's file is what the installer writes where Ubuntu's three
	// default keys are.
	g := read(t, serverGuide)
	text := match(t, g, "the host key drop-in", "(?s)[Ss]ave this as\\s+`/etc/ssh/sshd_config\\.d/00-aries-hostkeys\\.conf`:\\s+```text\n(.*?\n)```")
	want := "HostKey /etc/ssh/ssh_host_rsa_key\nHostKey /etc/ssh/ssh_host_ecdsa_key\nHostKey /etc/ssh/ssh_host_ed25519_key\nHostKey /etc/ssh/ssh_host_ecdsa384_key\n"
	if text != want {
		t.Errorf("%s gives 00-aries-hostkeys.conf as\n%s\nwant what the installer writes with Ubuntu's three default keys:\n%s", serverGuide, text, want)
	}
}

// decide_host_keys serves the P-384 host key on a machine the installer
// sets up first, and leaves the host keys of one set up before as they
// are, a server that served SSH and was turned off since included
// (--disable-ssh removes sshd's drop-in, the keys files and the first
// project's pin, and leaves the config file): its clients may pin
// Ed25519 alone. --host-key and an earlier run's drop-in decide past
// that.
func TestInstallServerDecideHostKeys(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	for _, tc := range []struct {
		name    string
		files   []string // what an earlier run left, under the test's directory
		ssh     string
		hostKey string
		want    string // serve_p384
		says    string
	}{
		{"a new machine", nil, "1", "", "1", "P-384 served beside Ed25519"},
		{"SSH off", nil, "0", "", "0", ""},
		{"SSH on before", []string{"ssh/sshd_config.d/00-aries.conf", "ariesd.yaml"}, "1", "", "0", "host keys left as they are"},
		{"SSH turned off, then on again", []string{"ariesd.yaml"}, "1", "", "0", "host keys left as they are"},
		{"SSH on before, pinned in the first project's file", []string{"first.yaml"}, "1", "", "0", "host keys left as they are"},
		{"SSH on before, with the keys file left", []string{"aries_keys"}, "1", "", "0", "host keys left as they are"},
		{"an earlier run served it", []string{"ariesd.yaml", "ssh/sshd_config.d/00-aries-hostkeys.conf"}, "1", "", "1", "P-384 served"},
		{"asked for, once pinned", []string{"ariesd.yaml"}, "1", "p384", "1", "P-384 served"},
		{"Ed25519 alone, on a new machine", nil, "1", "ed25519", "0", "Ed25519 alone (--host-key ed25519)"},
		{"Ed25519 alone, where a run served it", []string{"ssh/sshd_config.d/00-aries-hostkeys.conf"}, "1", "ed25519", "0", "Ed25519 alone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for _, f := range tc.files {
				p := filepath.Join(dir, f)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				body := ""
				if f == "first.yaml" {
					// An invented fingerprint, built so that no scanner takes it
					// for a credential.
					body = "project: 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f\nserver:\n  host: aries.example.com\n  host_key: SHA256:" + strings.Repeat("A", 43) + "\n"
				}
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			body := "config='" + filepath.Join(dir, "ariesd.yaml") + "'\nfirst_project='" + filepath.Join(dir, "first.yaml") + "'\n" +
				"keys_file='" + filepath.Join(dir, "aries_keys") + "'\nauthorized='" + filepath.Join(dir, "authorized_keys") + "'\n" +
				"sshd_dir='" + filepath.Join(dir, "ssh") + "'\nssh_on=" + tc.ssh + "\nhost_key='" + tc.hostKey + "'\n" +
				"decide_host_keys\necho \"serve_p384=$serve_p384\"\n"
			code, out := runHarness(t, dir, nil, []string{"decide_host_keys"}, body)
			if code != 0 || !strings.Contains(out, "serve_p384="+tc.want+"\n") || (tc.says != "" && !strings.Contains(out, tc.says)) {
				t.Errorf("decide_host_keys = exit %d:\n%s\nwant serve_p384=%s, saying %q", code, out, tc.want, tc.says)
			}
		})
	}
}
