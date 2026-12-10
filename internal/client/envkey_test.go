package client

// ARIES_PRIVATE_KEY, a key's text in the environment
// (docs/design/setup.md §5): its two forms, its place in the order, and
// refusals that never repeat it.

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/proto"
)

// pemText is the private key's OpenSSH PEM text, encrypted when
// passphrase is set.
func (k keyPair) pemText(t *testing.T, passphrase string) string {
	t.Helper()
	var block *pem.Block
	var err error
	if passphrase != "" {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(k.priv, "", []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(k.priv, "")
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}

// wrapped is s cut into lines of n, as base64(1) prints by default.
func wrapped(s string, n int) string {
	var b strings.Builder
	for len(s) > n {
		b.WriteString(s[:n] + "\n")
		s = s[n:]
	}
	return b.String() + s + "\n"
}

// TestPrivateKeyVariable pins the forms ARIES_PRIVATE_KEY takes and its
// place in the order: the one key offered, over key: and ssh-agent's keys.
func TestPrivateKeyVariable(t *testing.T) {
	t.Parallel()
	mine, other, third := newKeyPair(t), newKeyPair(t), newKeyPair(t)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaPub, err := ssh.NewPublicKey(&rsaKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	rsaBlock, err := ssh.MarshalPrivateKey(rsaKey, "")
	if err != nil {
		t.Fatal(err)
	}
	rsaText := string(pem.EncodeToMemory(rsaBlock))
	d := newFakeSSHD(t, map[string]keyPair{"me": mine, "other": other, "rsa": {pub: rsaPub}})
	third.write(t, d.root, "unknown", "", false)
	text := mine.pemText(t, "")
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	agent := agentWith(t, other)

	tests := []struct {
		name  string
		value string
		key   string // key: in .aries.yaml
		who   string
		pub   string // the fingerprint of the one key offered
	}{
		{name: "its PEM text", value: text, who: "me", pub: mine.fingerprint()},
		{name: "its PEM text, over key: and ssh-agent's keys", value: text, key: "unknown", who: "me", pub: mine.fingerprint()},
		{name: "its PEM text with CRLF line ends", value: strings.ReplaceAll(text, "\n", "\r\n"), who: "me", pub: mine.fingerprint()},
		{name: "its PEM text with space around it", value: "\n  " + text + "  \n", who: "me", pub: mine.fingerprint()},
		{name: `its PEM text with each newline pasted as \n`, value: strings.ReplaceAll(text, "\n", `\n`), who: "me", pub: mine.fingerprint()},
		{name: `its PEM text with each line end pasted as \r\n`, value: strings.ReplaceAll(text, "\n", `\r\n`), who: "me", pub: mine.fingerprint()},
		{name: "the base64 of its PEM text", value: b64, who: "me", pub: mine.fingerprint()},
		{name: "the base64, wrapped at 76 columns", value: wrapped(b64, 76), who: "me", pub: mine.fingerprint()},
		{name: "the base64, unpadded", value: strings.TrimRight(b64, "="), who: "me", pub: mine.fingerprint()},
		{name: "an RSA key", value: rsaText, who: "rsa", pub: ssh.FingerprintSHA256(rsaPub)},
		{name: "an RSA key's base64", value: base64.StdEncoding.EncodeToString([]byte(rsaText)), who: "rsa", pub: ssh.FingerprintSHA256(rsaPub)},
	}
	for _, tc := range tests {
		// One stand-in records what each dial offered: one at a time.
		t.Run(tc.name, func(t *testing.T) {
			who, offered, err := d.dial(t, tc.key, map[string]string{EnvPrivateKey: tc.value, "SSH_AUTH_SOCK": agent})
			if who != tc.who || !slices.Equal(offered, []string{tc.pub}) {
				t.Errorf("signed in as %q having offered %v\nwant %q having offered %s alone\n(Dial: %v)", who, offered, tc.who, tc.pub, err)
			}
		})
	}
}

// TestPrivateKeyVariableRefusals pins each refusal of the variable: the
// person's to fix, naming the variable, and never repeating its value.
func TestPrivateKeyVariableRefusals(t *testing.T) {
	t.Parallel()
	mine := newKeyPair(t)
	d := newFakeSSHD(t, map[string]keyPair{"me": mine})
	keyFile := mine.write(t, t.TempDir(), "id", "", false)
	text := mine.pemText(t, "")
	locked := mine.pemText(t, "secret")
	agent := agentWith(t, mine)

	tests := []struct {
		name  string
		env   map[string]string
		msg   []string // each is in the message
		fix   []string // each is in the fix
		value string   // what must not be repeated
	}{
		{name: "neither form", env: map[string]string{EnvPrivateKey: "hunter2-not-a-key"},
			msg: []string{EnvPrivateKey, "neither"}, fix: []string{"the person", "base64"}, value: "hunter2-not-a-key"},
		{name: "the base64 of something else", env: map[string]string{EnvPrivateKey: base64.StdEncoding.EncodeToString([]byte("hunter2 is no key at all"))},
			msg: []string{EnvPrivateKey, "neither"}, fix: []string{"the person"}, value: base64.StdEncoding.EncodeToString([]byte("hunter2 is no key at all"))},
		{name: "a PEM block that is no key", env: map[string]string{EnvPrivateKey: "-----BEGIN OPENSSH PRIVATE KEY-----\naHVudGVyMg==\n-----END OPENSSH PRIVATE KEY-----\n"},
			msg: []string{EnvPrivateKey, "not a private key"}, fix: []string{"the person"}, value: "aHVudGVyMg"},
		{name: "a public key", env: map[string]string{EnvPrivateKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(mine.pub)))},
			msg: []string{EnvPrivateKey}, fix: []string{"the person"}, value: strings.Fields(string(ssh.MarshalAuthorizedKey(mine.pub)))[1]},
		{name: "a passphrase-protected key", env: map[string]string{EnvPrivateKey: locked},
			msg: []string{EnvPrivateKey, "passphrase-protected"}, fix: []string{"the person", "no passphrase"}, value: locked},
		{name: "a passphrase-protected key's base64", env: map[string]string{EnvPrivateKey: base64.StdEncoding.EncodeToString([]byte(locked))},
			msg: []string{EnvPrivateKey, "passphrase-protected"}, fix: []string{"the person"}, value: locked},
		{name: "both variables set", env: map[string]string{EnvPrivateKey: text, EnvKeyFile: keyFile},
			msg: []string{EnvPrivateKey, EnvKeyFile, "both"}, fix: []string{"the person unsets one"}, value: text},
	}
	for _, tc := range tests {
		// One stand-in records what each dial offered: one at a time.
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"SSH_AUTH_SOCK": agent}
			for k, v := range tc.env {
				env[k] = v
			}
			who, offered, err := d.dial(t, "", env)
			pe, ok := errors.AsType[*proto.Error](err)
			if !ok {
				t.Fatalf("Dial = %v, want a *proto.Error", err)
			}
			if who != "" || len(offered) != 0 || pe.Code != proto.CodeInvalid {
				t.Errorf("signed in as %q, %d keys offered, refused with %s; want it refused as invalid before anything is offered\n%v\nfix: %s",
					who, len(offered), pe.Code, pe.Message, pe.Fix)
			}
			for _, want := range tc.msg {
				if !strings.Contains(pe.Message, want) {
					t.Errorf("message %q lacks %q", pe.Message, want)
				}
			}
			for _, want := range tc.fix {
				if !strings.Contains(pe.Fix, want) {
					t.Errorf("fix %q lacks %q", pe.Fix, want)
				}
			}
			said := pe.Message + "\n" + pe.Fix + "\n" + err.Error()
			for _, part := range secretParts(tc.value) {
				if strings.Contains(said, part) {
					t.Errorf("the refusal repeats the variable's value (%q): %s", part, said)
				}
			}
		})
	}
}

// secretParts is what of a secret value no output may hold: the value,
// each of its lines long enough to be its own, and its base64's start.
func secretParts(value string) []string {
	parts := []string{strings.TrimSpace(value)}
	for l := range strings.Lines(value) {
		if l = strings.TrimSpace(l); len(l) >= 8 && !strings.HasPrefix(l, "-----") {
			parts = append(parts, l)
		}
	}
	if b := base64.StdEncoding.EncodeToString([]byte(value)); len(b) >= 16 {
		parts = append(parts, b[:16])
	}
	return parts
}

// TestPrivateKeyVariableNamesItsKey pins the server's refusal of the
// variable's key: it alone was offered, and the refusal says where it
// came from.
func TestPrivateKeyVariableNamesItsKey(t *testing.T) {
	t.Parallel()
	mine, stranger := newKeyPair(t), newKeyPair(t)
	d := newFakeSSHD(t, map[string]keyPair{"me": mine})
	who, offered, err := d.dial(t, "", map[string]string{EnvPrivateKey: stranger.pemText(t, ""), "SSH_AUTH_SOCK": agentWith(t, mine)})
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok || who != "" || !slices.Equal(offered, []string{stranger.fingerprint()}) || pe.Code != proto.CodeAuth {
		t.Fatalf("signed in as %q having offered %v, Dial = %v; want the variable's key alone offered, and refused", who, offered, err)
	}
	for _, want := range []string{"accepted no key", stranger.fingerprint(), "the one key " + EnvPrivateKey + " holds"} {
		if !strings.Contains(pe.Message, want) {
			t.Errorf("message %q lacks %q", pe.Message, want)
		}
	}
	for _, want := range []string{"aries admin key add", "while " + EnvPrivateKey + " is set, aries offers no other"} {
		if !strings.Contains(pe.Fix, want) {
			t.Errorf("fix %q lacks %q", pe.Fix, want)
		}
	}
	if strings.Contains(pe.Message+pe.Fix, "ssh-agent)") {
		t.Errorf("the refusal says the variable's key came from ssh-agent: %v\nfix: %s", pe.Message, pe.Fix)
	}
}

// TestBlankPrivateKey pins a set-but-empty ARIES_PRIVATE_KEY. With a
// harness or in a cloud session it is refused, and nothing is offered
// in its place. With neither, it is ignored, as if unset. A value that
// holds a key is offered either way. The refusal is the person's and
// never repeats the value.
func TestBlankPrivateKey(t *testing.T) {
	t.Parallel()
	mine, other := newKeyPair(t), newKeyPair(t)
	d := newFakeSSHD(t, map[string]keyPair{"me": mine, "other": other})
	keyFile := mine.write(t, t.TempDir(), "id", "", false)
	text := mine.pemText(t, "")
	agent := agentWith(t, other)
	blank := " \t\n "

	tests := []struct {
		name    string
		env     map[string]string
		who     string
		offered []string
		msg     []string
		fix     []string
		secret  string
	}{
		{name: "empty, with ARIES_HARNESS",
			env: map[string]string{EnvPrivateKey: "", "ARIES_HARNESS": "claude-code", "SSH_AUTH_SOCK": agent},
			msg: []string{EnvPrivateKey, "empty"}, fix: []string{"the person"}, secret: ""},
		{name: "whitespace only, with ARIES_HARNESS",
			env: map[string]string{EnvPrivateKey: blank, "ARIES_HARNESS": "claude-code", "SSH_AUTH_SOCK": agent},
			msg: []string{EnvPrivateKey, "whitespace"}, fix: []string{"the person"}, secret: blank},
		{name: "empty, with a detected harness",
			env: map[string]string{EnvPrivateKey: "", "CLAUDECODE": "1", "SSH_AUTH_SOCK": agent},
			msg: []string{EnvPrivateKey, "empty"}, fix: []string{"the person"}},
		{name: "empty, with a harness marker",
			env: map[string]string{EnvPrivateKey: " \t ", "CURSOR_AGENT": "1", "SSH_AUTH_SOCK": agent},
			msg: []string{EnvPrivateKey, "whitespace"}, fix: []string{"the person"}, secret: "\t"},
		{name: "empty, with a harness session id",
			env: map[string]string{EnvPrivateKey: "", "CLAUDE_CODE_SESSION_ID": "cc-1", "SSH_AUTH_SOCK": agent},
			msg: []string{EnvPrivateKey, "empty"}, fix: []string{"the person"}},
		{name: "empty, in a cloud session with no harness name",
			env: map[string]string{EnvPrivateKey: "", "CLAUDE_CODE_REMOTE": "true", "SSH_AUTH_SOCK": agent},
			msg: []string{EnvPrivateKey, "empty"}, fix: []string{"the person"}},
		{name: "empty, with a harness, and a key file set too",
			env: map[string]string{EnvPrivateKey: "", "ARIES_HARNESS": "cursor", EnvKeyFile: keyFile, "SSH_AUTH_SOCK": agent},
			msg: []string{EnvPrivateKey, "empty"}, fix: []string{"the person"}, secret: keyFile},
		{name: "empty, with no harness",
			env: map[string]string{EnvPrivateKey: "", "SSH_AUTH_SOCK": agent},
			who: "other", offered: []string{other.fingerprint()}},
		{name: "whitespace only, with no harness",
			env: map[string]string{EnvPrivateKey: blank, "SSH_AUTH_SOCK": agent},
			who: "other", offered: []string{other.fingerprint()}},
		{name: "unset, with a harness",
			env: map[string]string{"ARIES_HARNESS": "claude-code", "SSH_AUTH_SOCK": agent},
			who: "other", offered: []string{other.fingerprint()}},
		{name: "a cloud flag that is not a cloud session",
			env: map[string]string{EnvPrivateKey: "", "CLAUDE_CODE_REMOTE": "1", "SSH_AUTH_SOCK": agent},
			who: "other", offered: []string{other.fingerprint()}},
		{name: "a key, with a harness",
			env: map[string]string{EnvPrivateKey: text, "ARIES_HARNESS": "claude-code", "SSH_AUTH_SOCK": agent},
			who: "me", offered: []string{mine.fingerprint()}},
		{name: "a key with space around it, in a cloud session",
			env: map[string]string{EnvPrivateKey: "\n  " + text + "  \n", "CLAUDE_CODE_REMOTE": "true", "SSH_AUTH_SOCK": agent},
			who: "me", offered: []string{mine.fingerprint()}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			who, offered, err := d.dial(t, "", tc.env)
			if tc.who != "" || tc.offered != nil {
				if who != tc.who || !slices.Equal(offered, tc.offered) {
					t.Errorf("signed in as %q having offered %v, Dial = %v\nwant %q having offered %v", who, offered, err, tc.who, tc.offered)
				}
				return
			}
			pe, ok := errors.AsType[*proto.Error](err)
			if !ok {
				t.Fatalf("Dial = %v, want a *proto.Error", err)
			}
			if who != "" || len(offered) != 0 || pe.Code != proto.CodeInvalid {
				t.Errorf("signed in as %q, %d keys offered, refused with %s; want it refused as invalid before anything is offered\n%v\nfix: %s",
					who, len(offered), pe.Code, pe.Message, pe.Fix)
			}
			for _, want := range tc.msg {
				if !strings.Contains(pe.Message, want) {
					t.Errorf("message %q lacks %q", pe.Message, want)
				}
			}
			for _, want := range tc.fix {
				if !strings.Contains(pe.Fix, want) {
					t.Errorf("fix %q lacks %q", pe.Fix, want)
				}
			}
			if tc.secret != "" {
				said := pe.Message + "\n" + pe.Fix + "\n" + err.Error()
				if strings.Contains(said, tc.secret) {
					t.Errorf("the refusal repeats the variable's value:\n%s", said)
				}
			}
		})
	}
}

// TestBlankPrivateKeyOnTheProcess is the path a command takes. Getenv is
// os.Getenv, which cannot tell an empty variable from one unset, so the
// read uses os.LookupEnv.
func TestBlankPrivateKeyOnTheProcess(t *testing.T) {
	// Serial: sets the process environment (t.Setenv).
	t.Setenv(EnvPrivateKey, " \t")
	t.Setenv("ARIES_HARNESS", "claude-code")
	home := func() (string, error) { return t.TempDir(), nil }
	_, err := OfferedKeys(&Config{Root: t.TempDir()}, os.Getenv, os.LookupEnv, home)
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok || pe.Code != proto.CodeInvalid || !strings.Contains(pe.Message, "whitespace") || !strings.Contains(pe.Fix, "the person") || strings.Contains(pe.Message+"\n"+pe.Fix, "\t") {
		t.Fatalf("OfferedKeys = %v, want a blank %s refused as invalid, with the person's fix and without the value", err, EnvPrivateKey)
	}
	if err := os.Unsetenv(EnvPrivateKey); err != nil {
		t.Fatal(err)
	}
	_, err = OfferedKeys(&Config{Root: t.TempDir()}, os.Getenv, os.LookupEnv, home)
	if pe, ok := errors.AsType[*proto.Error](err); ok && strings.Contains(pe.Message, "is set but") {
		t.Fatalf("an unset %s with a harness was refused as blank: %v", EnvPrivateKey, err)
	}
}

// TestKeyInfoOrigin pins where each kind of key is said to come from.
func TestKeyInfoOrigin(t *testing.T) {
	t.Parallel()
	tests := []struct {
		k    KeyInfo
		want string
	}{
		{KeyInfo{Source: "file", Path: "/home/alice/.ssh/id", By: EnvKeyFile}, strconv.Quote("/home/alice/.ssh/id")},
		{KeyInfo{Source: "agent", Path: "/home/alice/.ssh/id.pub", By: EnvKeyFile}, strconv.Quote("/home/alice/.ssh/id.pub")},
		{KeyInfo{Source: "agent", By: "ssh-agent"}, "ssh-agent"},
		{KeyInfo{Source: "env", By: EnvPrivateKey}, EnvPrivateKey},
	}
	for _, tc := range tests {
		if got := tc.k.Origin(); got != tc.want {
			t.Errorf("%+v.Origin() = %q, want %q", tc.k, got, tc.want)
		}
	}
	if !(KeyInfo{Source: "env", By: EnvPrivateKey}).Configured() {
		t.Errorf("a key from %s is not Configured, want it the one key offered", EnvPrivateKey)
	}
}

// A key that cannot sign is replaced where it came from: the fix names
// the variable that holds it, not ARIES_KEY_FILE, which a key from
// ARIES_PRIVATE_KEY did not come through.
func TestKeyInfoAnotherKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		k         KeyInfo
		want, not string
	}{
		{KeyInfo{Source: "env", By: EnvPrivateKey}, EnvPrivateKey, EnvKeyFile},
		{KeyInfo{Source: "file", Path: "/home/alice/.ssh/id", By: EnvKeyFile}, EnvKeyFile, EnvPrivateKey},
		{KeyInfo{Source: "agent", By: "ssh-agent"}, EnvKeyFile, EnvPrivateKey},
	}
	for _, tc := range tests {
		if got := tc.k.anotherKey(); !strings.Contains(got, tc.want) || strings.Contains(got, tc.not) {
			t.Errorf("%+v.anotherKey() = %q, want it to name %s and not %s", tc.k, got, tc.want, tc.not)
		}
	}
}
