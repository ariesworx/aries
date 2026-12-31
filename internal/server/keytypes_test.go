package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/statustext"
)

// Key types (docs/design/pqc.md §5.4, P3 R1): keys: accept:, the
// warnings of what the next releases refuse, and security keys taken
// until SecurityKeysEnd and refused after it.

// p384Line is an authorized_keys line of a new P-384 key, with comment.
func p384Line(t *testing.T, comment string) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) + " " + comment
}

// skLine is an authorized_keys line of a security key of owner's
// (sk-ssh-ed25519@openssh.com), which x/crypto parses but cannot make:
// its wire form is the type, the Ed25519 key and the application.
func skLine(t *testing.T, owner string) (line, fingerprint string) {
	t.Helper()
	sum := sha256.Sum256([]byte("sk " + owner))
	blob := ssh.Marshal(struct {
		Name string
		Key  []byte
		App  string
	}{ssh.KeyAlgoSKED25519, sum[:], "ssh:"})
	line = ssh.KeyAlgoSKED25519 + " " + base64.StdEncoding.EncodeToString(blob) + " " + owner + "@example.com"
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		t.Fatalf("parse the security key's line: %v", err)
	}
	return line, ssh.FingerprintSHA256(pub)
}

func TestKeysSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		accept []string
		want   string // in the refusal; "" for none
	}{
		{"none, every type", nil, ""},
		{"P-384 and ML-DSA-65", []string{ssh.KeyAlgoECDSA384, ssh.KeyAlgoMLDSA65}, ""},
		{"a security key's type", []string{ssh.KeyAlgoSKED25519}, ""},
		{"an unknown type", []string{"ssh-dss"}, `"ssh-dss" is not an SSH key type`},
		{"a type twice", []string{ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA384}, "twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := KeysSettings{Accept: tc.accept}.resolve()
			if (err == nil) != (tc.want == "") || (err != nil && (!strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "fix:"))) {
				t.Errorf("%s: keys: accept: %q = %v, want %q with a fix", tc.name, tc.accept, err, tc.want)
			}
		})
	}
}

// ariesd control init imports every key, and is told of one the server
// will not take: a type keys: accept: leaves out, or a security key
// after SecurityKeysEnd. A type it takes says nothing, so that a file
// of Ed25519 keys is not one note a line.
func TestKeyTypeNote(t *testing.T) {
	t.Parallel()
	before, after := SecurityKeysEnd.Add(-time.Hour), SecurityKeysEnd
	for _, tc := range []struct {
		name   string
		accept []string
		typ    string
		at     time.Time
		want   string // in the note; "" for none
	}{
		{"Ed25519, every type taken", nil, ssh.KeyAlgoED25519, before, ""},
		{"P-384, P-384 taken", []string{ssh.KeyAlgoECDSA384}, ssh.KeyAlgoECDSA384, before, ""},
		{"Ed25519, P-384 alone taken", []string{ssh.KeyAlgoECDSA384}, ssh.KeyAlgoED25519, before, "takes no ssh-ed25519 keys"},
		{"a security key before its end", nil, ssh.KeyAlgoSKED25519, before, ""},
		{"a security key at its end", nil, ssh.KeyAlgoSKED25519, after, "refused from 2028-01-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := KeyTypeNote(tc.accept, tc.typ, tc.at)
			if (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) || (got != "" && !strings.Contains(got, "it is imported")) {
				t.Errorf("KeyTypeNote(%q, %s, %v) = %q, want %q", tc.accept, tc.typ, tc.at, got, tc.want)
			}
		})
	}
}

// keys: in the config file reaches Settings.Keys through
// ResolveSettings, which cmd/ariesd hands the server as
// Config.KeyTypes, and a type it does not know stops the start.
func TestKeysSettingsResolve(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	resolve := func(name, body string) (Settings, error) {
		t.Helper()
		path := filepath.Join(dir, name+".yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return ResolveSettings(Settings{}, path, func(string) string { return "" })
	}
	s, err := resolve("accept", "keys:\n  accept: [ecdsa-sha2-nistp384, ssh-mldsa-65]\n")
	if err != nil || !slices.Equal(s.Keys.Accept, []string{ssh.KeyAlgoECDSA384, ssh.KeyAlgoMLDSA65}) {
		t.Errorf("ResolveSettings(keys: accept: [P-384, ML-DSA-65]) = %+v, %v; want those two", s.Keys, err)
	}
	if s, err := resolve("none", ""); err != nil || s.Keys.Accept != nil {
		t.Errorf("ResolveSettings(no keys:) = %+v, %v; want none, every type", s.Keys, err)
	}
	if _, err := resolve("unknown", "keys:\n  accept: [ssh-dss]\n"); err == nil || !strings.Contains(err.Error(), "ssh-dss") || !strings.Contains(err.Error(), "fix:") {
		t.Errorf("ResolveSettings(keys: accept: [ssh-dss]) = %v, want a refusal with a fix", err)
	}
}

// With keys: accept: naming P-384 alone, key.add refuses another type
// with a fix naming how to make one, takes a P-384 key, and the keys
// file leaves out a stored key of another type; aries admin status
// counts the store's keys by type either way.
func TestKeysAccept(t *testing.T) {
	t.Parallel()
	m := newMultiWith(t, Limits{}, nil, nil, func(c *Config) { c.KeyTypes = []string{ssh.KeyAlgoECDSA384} }, dana.Principal)
	m.project(t, projA, "alice=admin", "bob", "carol")
	// carol's Ed25519 key was stored before the setting, by the operator.
	if _, err := m.ctl.AddKey(t.Context(), dana, "carol", keyLine(t, "carol")); err != nil {
		t.Fatal(err)
	}
	m.refresh(t.Context())
	d := mustDialTo(t, m.Server, dana, projA)

	_, perr := ask[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "bob", Key: keyLine(t, "bob")})
	if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, "no ssh-ed25519 keys") ||
		!strings.Contains(perr.Fix, "ssh-keygen -t ecdsa -b 384") || !strings.Contains(perr.Fix, "keys: accept:") {
		t.Errorf("key.add of an Ed25519 key, with keys: accept: [P-384] = %+v; want forbidden, with a fix to make a P-384 key or ask the operator", perr)
	}
	in := mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "bob", Key: p384Line(t, "bob@example.com")})
	if in.Change != "added" || in.Type != ssh.KeyAlgoECDSA384 || strings.Contains(in.Warning, "refused") {
		t.Errorf("key.add of a P-384 key = %+v; want it added, with no warning of a refusal", in)
	}
	if got := m.keysFileOf(t); strings.Contains(got, fingerprintOf(t, "carol")) || !strings.Contains(got, in.Fingerprint) || strings.Count(got, "\n") != 1 {
		t.Errorf("the keys file holds\n%swant bob's P-384 key alone: carol's Ed25519 key is of a type the server does not take", got)
	}
	// Said once while the set left out stays the same, not on each write.
	m.refresh(t.Context())
	m.refresh(t.Context())
	leftOut := "event=keys_file.key_left_out fingerprint=" + fingerprintOf(t, "carol") + " subject=carol reason=key_type"
	if n := strings.Count(m.log.String(), leftOut); n != 1 {
		t.Errorf("the log says %d times that carol's key was left out of the keys file, want once:\n%s", n, m.log.String())
	}

	st := mustAsk[proto.StatusResult](d, proto.OpStatus, proto.StatusArgs{})
	if st.Server == nil || st.Server.KeyTypes[ssh.KeyAlgoED25519] != 1 || st.Server.KeyTypes[ssh.KeyAlgoECDSA384] != 1 || len(st.Server.KeyTypes) != 2 {
		t.Fatalf("status's key types = %+v; want one Ed25519 key and one P-384 key", st.Server)
	}
	var b strings.Builder
	statustext.Print(&b, st)
	for _, want := range []string{"keys by type: 1 ecdsa-sha2-nistp384, 1 ssh-ed25519", "keys refused by default from the next release: 1 Ed25519 or P-256"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("aries admin status says\n%s\nwant it to say %q", b.String(), want)
		}
	}
}

// With no keys: accept:, an Ed25519 key is taken, with a warning that
// the next release (R2) refuses it by default.
func TestKeyAddWarnsOfR2(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	d := mustDialTo(t, m.Server, dana, projA)
	in := mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "bob", Key: keyLine(t, "bob")})
	if in.Change != "added" || !strings.Contains(in.Warning, "refused by default from the next release") || !strings.Contains(in.Warning, "ssh-keygen -t ecdsa -b 384") {
		t.Errorf("key.add of an Ed25519 key = %+v; want it added, warning of the refusal to come", in)
	}
	p := mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "frank", Key: p384Line(t, "frank@example.com")})
	if p.Change != "added" || p.Warning != "" {
		t.Errorf("key.add of a P-384 key = %+v; want it added, with no warning", p)
	}
}

// A security key is taken with a warning until SecurityKeysEnd, and its
// line in the keys file ends then, or at its own earlier end, so that
// sshd refuses it. At SecurityKeysEnd, on the store's clock (PQ-10), the
// expiry timer wakes, closes the connections security keys signed in
// and leaves them out of the keys file; the handshake refuses one, as a
// keys file written before would let it past sshd; and key.add refuses
// a new one.
//
// The key proof over HTTPS refuses a security key the same way, by
// keyTypeRefusal, once proved; that path is not run here, since x/crypto
// signs with no FIDO key, and TestHTTPSKeyType runs it for another type.
func TestSecurityKeysEnd(t *testing.T) {
	t.Parallel()
	ck := &clock{t: SecurityKeysEnd.Add(-time.Hour)}
	m := adminWorldAt(t, Limits{}, ck)
	ctx := t.Context()
	d := mustDialTo(t, m.Server, dana, projA)

	line, fp := skLine(t, "bob")
	in := mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "bob", Key: line})
	if in.Change != "added" || !strings.Contains(in.Warning, "taken until 2027-12-31 and refused after it") {
		t.Errorf("key.add of a security key before %s = %+v; want it added, with a warning naming 2027-12-31", SecurityKeysEnd, in)
	}
	// carol's security key ends a minute from now, before SecurityKeysEnd:
	// its line keeps its own end.
	early, earlyFP := skLine(t, "carol")
	mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "carol", Key: early, ExpiresIn: "1m"})
	got := m.keysFileOf(t)
	if !strings.Contains(got, `restrict,expiry-time="20280101000000Z",command="/usr/local/bin/ariesd stdio --principal bob --key `+fp+`"`) {
		t.Errorf("the keys file holds\n%swant bob's security key's line to end at %s", got, SecurityKeysEnd)
	}
	if !strings.Contains(got, `restrict,expiry-time="20271231230100Z",command="/usr/local/bin/ariesd stdio --principal carol --key `+earlyFP+`"`) {
		t.Errorf("the keys file holds\n%swant carol's security key's line to keep its own end, a minute on", got)
	}
	_, byKey, _ := dialKey(t, m.Server, bob, projA, fp)
	if !byKey.alive() {
		t.Fatal("bob's connection by his security key is not open before its end")
	}
	ck.advance(2 * time.Minute) // carol's key has ended; the next end is SecurityKeysEnd
	if next := m.ExpireKeys(ctx); !next.Equal(SecurityKeysEnd) {
		t.Errorf("ExpireKeys before SecurityKeysEnd = next %v, want %v: the timer wakes for it", next, SecurityKeysEnd)
	}
	if !byKey.alive() {
		t.Fatal("bob's connection closed before SecurityKeysEnd")
	}

	ck.advance(time.Hour)
	m.ExpireKeys(ctx)
	if !byKey.dropped() {
		t.Error("bob's connection by his security key is still open after SecurityKeysEnd")
	}
	if got := m.keysFileOf(t); strings.Contains(got, fp) {
		t.Errorf("the keys file holds\n%safter %s, want bob's security key left out", got, SecurityKeysEnd)
	}
	w, _, _ := dialKey(t, m.Server, bob, projA, fp)
	if w == nil || w.Err == nil || w.Err.Code != proto.CodeForbidden || !strings.Contains(w.Err.Message, "refused from 2028-01-01") {
		t.Errorf("a handshake by bob's security key after %s = %+v; want refused forbidden", SecurityKeysEnd, w)
	}
	line2, _ := skLine(t, "frank")
	_, perr := ask[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "frank", Key: line2})
	if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, "refused from 2028-01-01") || !strings.Contains(perr.Fix, "ssh-keygen -t ecdsa -b 384") {
		t.Errorf("key.add of a security key at %s = %+v; want forbidden, with a fix to make a key of another type", SecurityKeysEnd, perr)
	}
}

// keys: accept: covers the hand-maintained authorized_keys file too: a
// line's key of a type the server does not take is refused by the key
// proof, and logged once while the file and the setting stay as they
// are, though sshd still reads the line as the operator wrote it.
func TestKeysAcceptHandFile(t *testing.T) {
	t.Parallel()
	var u string
	var pool *x509.CertPool
	m := newMultiWith(t, Limits{}, nil, nil, func(c *Config) {
		c.KeyTypes = []string{ssh.KeyAlgoECDSA384}
		u, pool = listenHTTPS(t, c, nil)
	}, dana.Principal)
	m.project(t, projA, "erin")
	if err := os.WriteFile(m.byHand, []byte(bridgeLine(t, "erin", "erin")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.refresh(t.Context())
	m.refresh(t.Context())
	serving(t, m.Server)
	line := "event=authorized_keys.key_type fingerprint=" + fingerprintOf(t, "erin") + " reason=key_type"
	if n := strings.Count(m.log.String(), line); n != 1 {
		t.Errorf("the log has %d lines for erin's hand-file key of a refused type after two writes, want 1:\n%s", n, m.log.String())
	}
	c, _, err := wsDial(t, u, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := prove(t, c, u, signerOf(t, "erin"), nil)
	if f == nil {
		f = refusalIn(mustRead(t, c))
	}
	if f == nil || f.Err == nil || f.Err.Code != proto.CodeForbidden || !strings.Contains(f.Err.Message, "no ssh-ed25519 keys") {
		t.Errorf("erin's proof by her hand-file Ed25519 key, with keys: accept: [P-384] = %+v; want refused forbidden, naming the type", f)
	}
}

// Over HTTPS, a key of the store's of a type the server does not take
// is refused once proved, saying why, and counted as key_type.
func TestHTTPSKeyType(t *testing.T) {
	t.Parallel()
	var u string
	var pool *x509.CertPool
	m := newMultiWith(t, Limits{}, nil, nil, func(c *Config) {
		c.KeyTypes = []string{ssh.KeyAlgoECDSA384}
		u, pool = listenHTTPS(t, c, nil)
	}, dana.Principal)
	m.project(t, projA, "carol")
	if _, err := m.ctl.AddKey(t.Context(), dana, "carol", keyLine(t, "carol")); err != nil {
		t.Fatal(err)
	}
	m.refresh(t.Context())
	serving(t, m.Server)
	c, _, err := wsDial(t, u, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := prove(t, c, u, signerOf(t, "carol"), nil)
	if f == nil {
		f = refusalIn(mustRead(t, c))
	}
	if f == nil || f.Err == nil || f.Err.Code != proto.CodeForbidden || !strings.Contains(f.Err.Message, "no ssh-ed25519 keys") || f.Err.Fix == "" {
		t.Errorf("carol's proof by her Ed25519 key, with keys: accept: [P-384] = %+v; want refused forbidden, naming the type, with a fix", f)
	}
}
