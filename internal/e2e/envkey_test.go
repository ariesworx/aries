package e2e

import (
	"encoding/base64"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/cli"
	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/offline"
)

// TestPrivateKeyVariable signs in with ARIES_PRIVATE_KEY over SSH and
// over HTTPS (docs/design/setup.md §5): the variable's key, in either
// form, is the one offered, over the checkout's key:; whoami, prime and
// doctor name it by fingerprint and the variable alone; and nothing any
// command or MCP tool call prints, whether it signs in or is refused,
// holds any of it, nor anything aries keeps in its data directory (the
// outbox, the cache, seen.json, the guard's snapshots), nor the daemon's
// log.
func TestPrivateKeyVariable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ssh  bool
	}{{"over SSH", true}, {"over HTTPS", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logBuf := &lockedBuffer{}
			w := newWorld(t, daemonOpts{ssh: tc.ssh, https: !tc.ssh, logger: daemonLog(t, logBuf)})
			alice, agent, stranger := w.newUser("alice", ""), w.newUser("alice-agent", ""), w.newUser("", "")
			text := keyText(t, agent)
			data := alice.env
			for form, value := range map[string]string{"text": text, "base64": base64.StdEncoding.EncodeToString([]byte(text))} {
				alice.env = with(data, map[string]string{"ARIES_SESSION": "s-agent", client.EnvPrivateKey: value})
				want := "key        from " + client.EnvPrivateKey + " (" + agent.fingerprint() + ")\n"
				if got := alice.ok("whoami"); !strings.HasPrefix(got, "principal  alice-agent\n") || !strings.HasSuffix(got, want) {
					t.Errorf("aries whoami with the agent's key's %s in %s =\n%swant alice-agent, ending %q", form, client.EnvPrivateKey, got, want)
				}
				type whoamiDoc struct {
					Principal string         `json:"principal"`
					Key       client.KeyInfo `json:"key"`
				}
				doc := decode[whoamiDoc](t, alice.ok("whoami", "--json"))
				if doc.Principal != "alice-agent" || doc.Key != (client.KeyInfo{Fingerprint: agent.fingerprint(), Source: "env", By: client.EnvPrivateKey, Type: ssh.KeyAlgoECDSA384}) {
					t.Errorf("aries whoami --json with the key's %s = %+v", form, doc)
				}
				if got := alice.ok("prime"); !strings.Contains(got, "signed in with key "+agent.fingerprint()+" from "+client.EnvPrivateKey+"\n") {
					t.Errorf("aries prime with the key's %s does not name the key by the variable:\n%s", form, got)
				}
				d := decode[doctorDoc](t, alice.run("v0.2.0", "doctor", "--json").stdout)
				if status, found := d.status("credential"); status != "ok" || found != "from "+client.EnvPrivateKey+" ("+agent.fingerprint()+")" {
					t.Errorf("doctor's credential with the key's %s = %s %q, want ok, from the variable by fingerprint alone", form, status, found)
				}
				if !d.Usable {
					t.Errorf("doctor with the key's %s is not usable:\n%+v", form, d)
				}
			}

			// Refused: with ARIES_KEY_FILE too, with a value that is no key,
			// and with a key the server does not know.
			both := with(data, map[string]string{client.EnvPrivateKey: text, client.EnvKeyFile: filepath.Join(alice.repo, "id_ed25519")})
			alice.env = both
			if r := alice.run("v0.2.0", "whoami"); r.code != cli.ExitFailure || !strings.Contains(r.stderr, client.EnvPrivateKey) ||
				!strings.Contains(r.stderr, client.EnvKeyFile) || !strings.Contains(r.stderr, "unsets one") {
				t.Errorf("aries whoami with both variables set: exit %d, want it refused naming both\n%s%s", r.code, r.stdout, r.stderr)
			}
			const notAKey = "c2VjcmV0LXNlY3JldC1zZWNyZXQtc2VjcmV0LXNlY3JldA"
			strangerText := keyText(t, stranger)
			for _, env := range []map[string]string{
				both,
				with(data, map[string]string{client.EnvPrivateKey: notAKey}),
				with(data, map[string]string{client.EnvPrivateKey: text}),
				with(data, map[string]string{client.EnvPrivateKey: base64.StdEncoding.EncodeToString([]byte(text))}),
				with(data, map[string]string{client.EnvPrivateKey: strangerText}),
			} {
				alice.env = env
				value := env[client.EnvPrivateKey]
				for _, args := range [][]string{{"whoami"}, {"whoami", "--json"}, {"ready"}, {"prime"}, {"prime", "--hook"},
					{"show", "ar-nosuchid", "--json"}, {"doctor"}, {"doctor", "--json"}} {
					r := alice.run("v0.2.0", args...)
					for _, part := range secretParts(value) {
						if strings.Contains(r.stdout+r.stderr, part) {
							t.Errorf("aries %s printed part of %s (%q):\n%s%s", strings.Join(args, " "), client.EnvPrivateKey, part, r.stdout, r.stderr)
						}
					}
				}
				ag := alice.mcp("v0.2.0")
				for _, tool := range []string{"prime", "ready"} {
					out, _ := ag.call(tool, nil)
					for _, part := range secretParts(value) {
						if strings.Contains(out, part) {
							t.Errorf("the MCP tool %s returned part of %s (%q):\n%s", tool, client.EnvPrivateKey, part, out)
						}
					}
				}
			}

			// Nothing aries kept, nor the daemon's log, holds any value the
			// variable had.
			values := []string{text, base64.StdEncoding.EncodeToString([]byte(text)), notAKey, strangerText}
			kept := map[string]string{"the daemon's log": logBuf.String()}
			err := filepath.WalkDir(data[offline.EnvDataDir], func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				b, err := os.ReadFile(p) //nolint:gosec // the test user's own data directory
				kept[p] = string(b)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(kept) < 2 {
				t.Errorf("the data directory %s is empty: the walk checks nothing", data[offline.EnvDataDir])
			}
			for where, body := range kept {
				for _, value := range values {
					for _, part := range secretParts(value) {
						if strings.Contains(body, part) {
							t.Errorf("%s holds part of a value of %s (%q)", where, client.EnvPrivateKey, part)
						}
					}
				}
			}
		})
	}
}

// keyText is the text of u's private key file.
func keyText(t *testing.T, u *user) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(u.repo, "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// with is env with more added.
func with(env, more map[string]string) map[string]string {
	out := maps.Clone(env)
	maps.Copy(out, more)
	return out
}

// secretParts is what of a secret value no output may hold: each of its
// lines long enough to be its own, other than PEM armor, and the start of
// its base64 and of the value itself.
func secretParts(value string) []string {
	parts := []string{"PRIVATE KEY"}
	for l := range strings.Lines(value) {
		if l = strings.TrimSpace(l); len(l) >= 12 && !strings.HasPrefix(l, "-----") {
			parts = append(parts, l[:12])
		}
	}
	if len(value) >= 12 && !strings.HasPrefix(value, "-----") {
		parts = append(parts, value[:12])
	}
	return append(parts, base64.StdEncoding.EncodeToString([]byte(value))[:12])
}
