package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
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
		err := KeysSettings{Accept: tc.accept}.resolve()
		if (err == nil) != (tc.want == "") || (err != nil && (!strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "fix:"))) {
			t.Errorf("keys: accept: %q = %v, want %q with a fix", tc.accept, err, tc.want)
		}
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
	if !strings.Contains(m.log.String(), "event=keys_file.key_left_out fingerprint="+fingerprintOf(t, "carol")) {
		t.Errorf("the log does not say carol's key was left out of the keys file:\n%s", m.log.String())
	}

	st := mustAsk[proto.StatusResult](d, proto.OpStatus, proto.StatusArgs{})
	if st.Server == nil || st.Server.KeyTypes[ssh.KeyAlgoED25519] != 1 || st.Server.KeyTypes[ssh.KeyAlgoECDSA384] != 1 || len(st.Server.KeyTypes) != 2 {
		t.Fatalf("status's key types = %+v; want one Ed25519 key and one P-384 key", st.Server)
	}
	var b strings.Builder
	statustext.Print(&b, st)
	for _, want := range []string{"keys by type: 1 ecdsa-sha2-nistp384, 1 ssh-ed25519", "keys refused by default from the release after next: 1 Ed25519 or P-256"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("aries admin status says\n%s\nwant it to say %q", b.String(), want)
		}
	}
}

// With no keys: accept:, an Ed25519 key is taken, with a warning that
// the release after next refuses it by default.
func TestKeyAddWarnsOfR2(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	d := mustDialTo(t, m.Server, dana, projA)
	in := mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "bob", Key: keyLine(t, "bob")})
	if in.Change != "added" || !strings.Contains(in.Warning, "refused by default from the release after next") || !strings.Contains(in.Warning, "ssh-keygen -t ecdsa -b 384") {
		t.Errorf("key.add of an Ed25519 key = %+v; want it added, warning of the refusal to come", in)
	}
	p := mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "frank", Key: p384Line(t, "frank@example.com")})
	if p.Change != "added" || p.Warning != "" {
		t.Errorf("key.add of a P-384 key = %+v; want it added, with no warning", p)
	}
}

// A security key is taken with a warning until SecurityKeysEnd, its
// line in the keys file ends then so that sshd refuses it, and from then
// on key.add and the key proof refuse it, on the store's clock (PQ-10).
func TestSecurityKeysEnd(t *testing.T) {
	t.Parallel()
	ck := &clock{t: SecurityKeysEnd.Add(-time.Hour)}
	var u string
	var pool *x509.CertPool
	m := newMultiWith(t, Limits{}, ck, nil, func(c *Config) { u, pool = listenHTTPS(t, c, nil) }, dana.Principal)
	m.project(t, projA, "alice=admin", "bob", "carol")
	m.refresh(t.Context())
	serving(t, m.Server)
	d := mustDialTo(t, m.Server, dana, projA)

	line, fp := skLine(t, "bob")
	in := mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "bob", Key: line})
	if in.Change != "added" || !strings.Contains(in.Warning, "taken until 2027-12-31 and refused after it") {
		t.Errorf("key.add of a security key before %s = %+v; want it added, with a warning naming 2027-12-31", SecurityKeysEnd, in)
	}
	if got := m.keysFileOf(t); !strings.Contains(got, `restrict,expiry-time="20280101000000Z",command="/usr/local/bin/ariesd stdio --principal bob --key `+fp+`"`) {
		t.Errorf("the keys file holds\n%swant bob's security key's line to end at %s", got, SecurityKeysEnd)
	}

	ck.advance(time.Hour)
	line2, _ := skLine(t, "carol")
	_, perr := ask[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "carol", Key: line2})
	if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, "refused from 2028-01-01") || !strings.Contains(perr.Fix, "ssh-keygen -t ecdsa -b 384") {
		t.Errorf("key.add of a security key at %s = %+v; want forbidden, with a fix to make a key of another type", SecurityKeysEnd, perr)
	}
	m.refresh(t.Context())
	if got := m.keysFileOf(t); strings.Contains(got, fp) {
		t.Errorf("the keys file holds\n%safter %s, want bob's security key left out", got, SecurityKeysEnd)
	}
	_ = u
	_ = pool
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
