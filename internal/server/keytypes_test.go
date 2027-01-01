package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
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

// Key types (docs/design/pqc.md §5.4, P3 R1 and R2): keys: accept:,
// Ed25519 and P-256 refused unless crypto: legacy_signing: allow is set,
// and security keys taken until SecurityKeysEnd and refused after it.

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
		legacy bool
		want   string // in the refusal; "" for none
	}{
		{"none, every type", nil, false, ""},
		{"P-384 and ML-DSA-65", []string{ssh.KeyAlgoECDSA384, ssh.KeyAlgoMLDSA65}, false, ""},
		{"a security key's type", []string{ssh.KeyAlgoSKED25519}, false, ""},
		{"an unknown type", []string{"ssh-dss"}, false, `"ssh-dss" is not an SSH key type`},
		{"a type twice", []string{ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA384}, false, "twice"},
		{"Ed25519, without legacy_signing", []string{ssh.KeyAlgoECDSA384, ssh.KeyAlgoED25519}, false, "crypto: legacy_signing: allow"},
		{"P-256, without legacy_signing", []string{ssh.KeyAlgoECDSA256}, false, "crypto: legacy_signing: allow"},
		{"Ed25519, under legacy_signing: allow", []string{ssh.KeyAlgoED25519}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := KeysSettings{Accept: tc.accept}.resolve(tc.legacy)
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
		legacy bool
		typ    string
		at     time.Time
		want   string // in the note; "" for none
	}{
		{"Ed25519, by default", nil, false, ssh.KeyAlgoED25519, before, "refuses ssh-ed25519 keys"},
		{"P-256, by default", nil, false, ssh.KeyAlgoECDSA256, before, "refuses ecdsa-sha2-nistp256 keys"},
		{"Ed25519, under legacy_signing: allow", nil, true, ssh.KeyAlgoED25519, before, ""},
		{"P-384, P-384 taken", []string{ssh.KeyAlgoECDSA384}, false, ssh.KeyAlgoECDSA384, before, ""},
		{"Ed25519 under allow, P-384 alone taken", []string{ssh.KeyAlgoECDSA384}, true, ssh.KeyAlgoED25519, before, "takes no ssh-ed25519 keys"},
		{"a security key before its end", nil, false, ssh.KeyAlgoSKED25519, before, ""},
		{"a security key at its end", nil, false, ssh.KeyAlgoSKED25519, after, "refused from 2028-01-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := KeyTypeNote(tc.accept, tc.legacy, tc.typ, tc.at)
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
	if _, err := resolve("legacy", "keys:\n  accept: [ssh-ed25519]\n"); err == nil || !strings.Contains(err.Error(), "crypto: legacy_signing: allow") || !strings.Contains(err.Error(), "fix:") {
		t.Errorf("ResolveSettings(keys: accept: [ssh-ed25519]) = %v, want a refusal naming crypto: legacy_signing: allow", err)
	}
	s, err = resolve("allowed", "crypto:\n  legacy_signing: allow\nkeys:\n  accept: [ssh-ed25519]\n")
	if err != nil || !s.Crypto.AllowLegacySigning() || !slices.Equal(s.Keys.Accept, []string{ssh.KeyAlgoED25519}) {
		t.Errorf("ResolveSettings(legacy_signing: allow, keys: accept: [ssh-ed25519]) = %+v, %+v, %v; want it taken", s.Crypto, s.Keys, err)
	}
}

// crypto: legacy_signing: takes allow alone; left out, it refuses
// Ed25519 and P-256, ACME's P-256 certificates among them (PQ-9), and
// allow keeps ACME, with every refusal naming the removal date.
func TestLegacySigningSettings(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const acme = "https:\n  public_urls: [https://aries.example.com]\n  tls:\n    mode: acme\n    acme:\n      domains: [aries.example.com]\n"
	for _, tc := range []struct {
		name, body string
		allow      bool
		want       string // in the refusal; "" for none
	}{
		{"left out", "", false, ""},
		{"allow", "crypto:\n  legacy_signing: allow\n", true, ""},
		{"another value", "crypto:\n  legacy_signing: yes\n", false, `"yes" is not allow`},
		{"ACME, by default", acme, false, "mode: files with a P-384 or ML-DSA certificate"},
		{"ACME, under allow", "crypto:\n  legacy_signing: allow\n" + acme, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-")+".yaml")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := ResolveSettings(Settings{}, path, func(string) string { return "" })
			if tc.want == "" {
				if err != nil || s.Crypto.AllowLegacySigning() != tc.allow {
					t.Errorf("ResolveSettings(%q) = %+v, %v; want allow %v", tc.body, s.Crypto, err, tc.allow)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "fix:") || !strings.Contains(err.Error(), proto.LegacySigningRemoval) {
				t.Errorf("ResolveSettings(%q) = %v; want a refusal saying %q, with a fix naming %s", tc.body, err, tc.want, proto.LegacySigningRemoval)
			}
		})
	}
}

// With keys: accept: naming P-384 alone, key.add refuses another type
// with a fix naming how to make one, takes a P-384 key, and the keys
// file leaves out a stored key of another type; aries admin status
// counts the store's keys by type either way.
func TestKeysAccept(t *testing.T) {
	t.Parallel()
	m := newMultiWith(t, Limits{}, nil, nil, func(c *Config) { c.KeyTypes, c.LegacySigning = []string{ssh.KeyAlgoECDSA384}, true }, dana.Principal)
	m.project(t, projA, "alice=admin", "bob", "carol")
	// carol's Ed25519 key was stored before the setting, by the operator.
	if _, err := m.ctl.AddKey(t.Context(), dana, "carol", ed25519Line(t, "carol")); err != nil {
		t.Fatal(err)
	}
	m.refresh(t.Context())
	d := mustDialTo(t, m.Server, dana, projA)

	_, perr := ask[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "bob", Key: ed25519Line(t, "bob")})
	if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, "no ssh-ed25519 keys") ||
		!strings.Contains(perr.Fix, "ssh-keygen -t ecdsa -b 384") || !strings.Contains(perr.Fix, "keys: accept:") {
		t.Errorf("key.add of an Ed25519 key, with keys: accept: [P-384] = %+v; want forbidden, with a fix to make a P-384 key or ask the operator", perr)
	}
	in := mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "bob", Key: p384Line(t, "bob@example.com")})
	if in.Change != "added" || in.Type != ssh.KeyAlgoECDSA384 || strings.Contains(in.Warning, "refused") {
		t.Errorf("key.add of a P-384 key = %+v; want it added, with no warning of a refusal", in)
	}
	if got := m.keysFileOf(t); strings.Contains(got, ed25519Fingerprint(t, "carol")) || !strings.Contains(got, in.Fingerprint) || strings.Count(got, "\n") != 1 {
		t.Errorf("the keys file holds\n%swant bob's P-384 key alone: carol's Ed25519 key is of a type the server does not take", got)
	}
	// Said once while the set left out stays the same, not on each write.
	m.refresh(t.Context())
	m.refresh(t.Context())
	leftOut := "event=keys_file.key_left_out fingerprint=" + ed25519Fingerprint(t, "carol") + " subject=carol reason=key_type"
	if n := strings.Count(m.log.String(), leftOut); n != 1 {
		t.Errorf("the log says %d times that carol's key was left out of the keys file, want once:\n%s", n, m.log.String())
	}

	st := mustAsk[proto.StatusResult](d, proto.OpStatus, proto.StatusArgs{})
	if st.Server == nil || st.Server.KeyTypes[ssh.KeyAlgoED25519] != 1 || st.Server.KeyTypes[ssh.KeyAlgoECDSA384] != 1 || len(st.Server.KeyTypes) != 2 {
		t.Fatalf("status's key types = %+v; want one Ed25519 key and one P-384 key", st.Server)
	}
	var b strings.Builder
	statustext.Print(&b, st)
	for _, want := range []string{"keys by type: 1 ecdsa-sha2-nistp384, 1 ssh-ed25519", "keys taken only under crypto: legacy_signing: allow: 1 Ed25519 or P-256",
		"crypto: legacy_signing: allow: Ed25519 and P-256 signatures are taken", proto.LegacySigningRemoval} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("aries admin status says\n%s\nwant it to say %q", b.String(), want)
		}
	}
}

// ed25519Fingerprint is the fingerprint of owner's Ed25519 key
// (ed25519Line).
func ed25519Fingerprint(t *testing.T, owner string) string {
	t.Helper()
	return ssh.FingerprintSHA256(ed25519Signer(t, owner).PublicKey())
}

// By default (P3 R2), with no keys: accept:, an Ed25519 key is refused
// with a fix naming a P-384 key and the allow setting, a stored one is
// left out of the keys file and counted as refused by aries admin
// status; under crypto: legacy_signing: allow it is taken, warned, and
// written to the keys file.
func TestLegacyKeys(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy_signing allow %v", legacy), func(t *testing.T) {
			t.Parallel()
			m := newMultiWith(t, Limits{}, nil, nil, func(c *Config) { c.LegacySigning = legacy }, dana.Principal)
			m.project(t, projA, "alice=admin", "bob", "carol", "frank")
			// carol's Ed25519 key was stored before the upgrade.
			if _, err := m.ctl.AddKey(t.Context(), dana, "carol", ed25519Line(t, "carol")); err != nil {
				t.Fatal(err)
			}
			m.refresh(t.Context())
			d := mustDialTo(t, m.Server, dana, projA)
			in, perr := ask[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "bob", Key: ed25519Line(t, "bob")})
			file := m.keysFileOf(t)
			var b strings.Builder
			st := mustAsk[proto.StatusResult](d, proto.OpStatus, proto.StatusArgs{})
			statustext.Print(&b, st)
			if !legacy {
				if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, "refuses ssh-ed25519 keys") ||
					!strings.Contains(perr.Fix, "ssh-keygen -t ecdsa -b 384") || !strings.Contains(perr.Fix, "crypto: legacy_signing: allow") || !strings.Contains(perr.Fix, proto.LegacySigningRemoval) {
					t.Errorf("key.add of an Ed25519 key, by default = %+v; want forbidden, with a fix to make a P-384 key or ask for the allow setting", perr)
				}
				if strings.Contains(file, ed25519Fingerprint(t, "carol")) {
					t.Errorf("the keys file holds\n%swant carol's Ed25519 key left out", file)
				}
				// A keys file written before the upgrade still lets the key
				// past sshd: the handshake refuses it.
				if w, _, _ := dialKey(t, m.Server, carol, projA, ed25519Fingerprint(t, "carol")); w == nil || w.Err == nil || w.Err.Code != proto.CodeForbidden ||
					!strings.Contains(w.Err.Message, "refuses ssh-ed25519 keys") {
					t.Errorf("a handshake by carol's Ed25519 key, by default = %+v; want refused forbidden", w)
				}
				if st.Server.LegacySigning != proto.LegacySigningRefused || !strings.Contains(b.String(), "keys refused: 1 Ed25519 or P-256") || strings.Contains(b.String(), "crypto: legacy_signing: allow:") {
					t.Errorf("aries admin status (%q) says\n%s\nwant one key refused, and no warning of the setting", st.Server.LegacySigning, b.String())
				}
			} else {
				if perr != nil || in.Change != "added" || !strings.Contains(in.Warning, "taken only under crypto: legacy_signing: allow") || !strings.Contains(in.Warning, "ssh-keygen -t ecdsa -b 384") {
					t.Errorf("key.add of an Ed25519 key, under allow = %+v, %+v; want it added, warned", in, perr)
				}
				if !strings.Contains(file, ed25519Fingerprint(t, "carol")) {
					t.Errorf("the keys file holds\n%swant carol's Ed25519 key, under allow", file)
				}
				if w, _, _ := dialKey(t, m.Server, carol, projA, ed25519Fingerprint(t, "carol")); w == nil || w.Err != nil {
					t.Errorf("a handshake by carol's Ed25519 key, under allow = %+v; want welcomed", w)
				}
				if st.Server.LegacySigning != proto.LegacySigningAllowed || !strings.Contains(b.String(), "crypto: legacy_signing: allow: Ed25519 and P-256 signatures are taken") {
					t.Errorf("aries admin status (%q) says\n%s\nwant the setting warned of", st.Server.LegacySigning, b.String())
				}
			}
			p := mustAsk[proto.KeyResult](d, proto.OpKeyAdd, proto.KeyAddArgs{Name: "frank", Key: p384Line(t, "frank@example.com")})
			if p.Change != "added" || p.Warning != "" {
				t.Errorf("key.add of a P-384 key = %+v; want it added, with no warning", p)
			}
		})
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
		c.KeyTypes, c.LegacySigning = []string{ssh.KeyAlgoECDSA384}, true
		u, pool = listenHTTPS(t, c, nil)
	}, dana.Principal)
	m.project(t, projA, "erin")
	hand := `restrict,command="/usr/local/bin/ariesd stdio --principal erin" ` + ed25519Line(t, "erin")
	if err := os.WriteFile(m.byHand, []byte(hand+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.refresh(t.Context())
	m.refresh(t.Context())
	serving(t, m.Server)
	line := "event=authorized_keys.key_type fingerprint=" + ed25519Fingerprint(t, "erin") + " reason=key_type"
	if n := strings.Count(m.log.String(), line); n != 1 {
		t.Errorf("the log has %d lines for erin's hand-file key of a refused type after two writes, want 1:\n%s", n, m.log.String())
	}
	c, _, err := wsDial(t, u, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := prove(t, c, u, ed25519Signer(t, "erin"), nil)
	if f == nil {
		f = refusalIn(mustRead(t, c))
	}
	if f == nil || f.Err == nil || f.Err.Code != proto.CodeForbidden || !strings.Contains(f.Err.Message, "no ssh-ed25519 keys") {
		t.Errorf("erin's proof by her hand-file Ed25519 key, with keys: accept: [P-384] = %+v; want refused forbidden, naming the type", f)
	}
}

// Over HTTPS, a key of the store's of a type the server does not take
// is refused once proved, saying why, and counted as key_type: an
// Ed25519 key by default (P3 R2), with a fix naming the allow setting,
// and under that setting one keys: accept: leaves out.
func TestHTTPSKeyType(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		accept  []string
		legacy  bool
		message string
		fix     string
	}{
		{"by default", nil, false, "refuses ssh-ed25519 keys", "crypto: legacy_signing: allow"},
		{"keys: accept: [P-384], under allow", []string{ssh.KeyAlgoECDSA384}, true, "no ssh-ed25519 keys", "keys: accept:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var u string
			var pool *x509.CertPool
			m := newMultiWith(t, Limits{}, nil, nil, func(c *Config) {
				c.KeyTypes, c.LegacySigning = tc.accept, tc.legacy
				u, pool = listenHTTPS(t, c, nil)
			}, dana.Principal)
			m.project(t, projA, "carol")
			if _, err := m.ctl.AddKey(t.Context(), dana, "carol", ed25519Line(t, "carol")); err != nil {
				t.Fatal(err)
			}
			m.refresh(t.Context())
			serving(t, m.Server)
			c, _, err := wsDial(t, u, pool, nil)
			if err != nil {
				t.Fatal(err)
			}
			f := prove(t, c, u, ed25519Signer(t, "carol"), nil)
			if f == nil {
				f = refusalIn(mustRead(t, c))
			}
			if f == nil || f.Err == nil || f.Err.Code != proto.CodeForbidden || !strings.Contains(f.Err.Message, tc.message) || !strings.Contains(f.Err.Fix, tc.fix) {
				t.Errorf("carol's proof by her Ed25519 key = %+v; want refused forbidden, saying %q, with a fix naming %q", f, tc.message, tc.fix)
			}
		})
	}
}
