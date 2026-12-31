package keyproof

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func signer(t *testing.T, kind string) ssh.Signer {
	t.Helper()
	var key any
	var err error
	switch kind {
	case "ed25519":
		_, key, err = ed25519.GenerateKey(rand.Reader)
	case "ecdsa":
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "ecdsa-p384":
		key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	case "mldsa-65":
		key, err = mldsa.GenerateKey(mldsa.MLDSA65())
	case "mldsa-87":
		key, err = mldsa.GenerateKey(mldsa.MLDSA87())
	case "rsa":
		key, err = rsa.GenerateKey(rand.Reader, 2048)
	default:
		t.Fatalf("no test key of kind %q", kind)
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const serverURL = "https://aries.example.com"

// kinds are the key types a proof is tested with: those a person holds
// today, and P-384 and ML-DSA, which they move to before Ed25519 and
// P-256 are refused (docs/design/pqc.md §5.4).
var kinds = []string{"ed25519", "ecdsa", "ecdsa-p384", "mldsa-65", "mldsa-87", "rsa"}

func TestSignVerify(t *testing.T) {
	t.Parallel()
	nonce := NewNonce()
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			s := signer(t, kind)
			sig, err := Sign(s, serverURL, nonce)
			if err != nil {
				t.Fatalf("Sign(%s) = %v", kind, err)
			}
			if kind == "rsa" && sig.Format != ssh.KeyAlgoRSASHA256 {
				t.Errorf("Sign(rsa) used %s, want %s", sig.Format, ssh.KeyAlgoRSASHA256)
			}
			if err := Verify(s.PublicKey(), serverURL, nonce, sig); err != nil {
				t.Errorf("Verify(%s) of its own proof = %v, want nil", kind, err)
			}
		})
	}
}

func TestVerifyRefuses(t *testing.T) {
	t.Parallel()
	s, other := signer(t, "ed25519"), signer(t, "ed25519")
	nonce := NewNonce()
	good, err := Sign(s, serverURL, nonce)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey := signer(t, "rsa")
	sha1, err := rsaKey.(ssh.AlgorithmSigner).SignWithAlgorithm(rand.Reader, transcript(serverURL, nonce, rsaKey.PublicKey()), ssh.KeyAlgoRSA)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		pub   ssh.PublicKey
		url   string
		nonce []byte
		sig   *ssh.Signature
	}{
		{"another key", other.PublicKey(), serverURL, nonce, good},
		{"another URL", s.PublicKey(), "https://evil.example.com", nonce, good},
		{"another nonce", s.PublicKey(), serverURL, NewNonce(), good},
		{"a short nonce", s.PublicKey(), serverURL, nonce[:8], good},
		{"no signature", s.PublicKey(), serverURL, nonce, nil},
		{"rsa with SHA-1", rsaKey.PublicKey(), serverURL, nonce, sha1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := Verify(tc.pub, tc.url, tc.nonce, tc.sig); err == nil {
				t.Errorf("Verify with %s = nil, want a refusal", tc.name)
			}
		})
	}
}

// A certificate is not a key the server holds: it is refused before it
// could be looked up.
func TestParseOffer(t *testing.T) {
	t.Parallel()
	s := signer(t, "ed25519")
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey())))
	// SignCert refuses a certificate with no principals. The offer is
	// refused because the key is a certificate.
	cert := &ssh.Certificate{
		Key:             s.PublicKey(),
		CertType:        ssh.UserCert,
		ValidPrincipals: []string{"alice"},
		ValidBefore:     ssh.CertTimeInfinity,
	}
	if err := cert.SignCert(rand.Reader, signer(t, "ed25519")); err != nil {
		t.Fatal(err)
	}
	certLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cert)))
	many := make([]string, MaxKeys+1)
	for i := range many {
		many[i] = line
	}
	tests := []struct {
		name string
		msg  string
		keys int
		err  string
	}{
		{name: "one key", msg: `{"t":"key.offer","url":"https://aries.example.com","keys":["` + line + `"]}`, keys: 1},
		{name: "a comment ignored", msg: `{"t":"key.offer","url":"https://aries.example.com","keys":["` + line + ` alice@example.com"]}`, keys: 1},
		{name: "another type", msg: `{"t":"hello","url":"https://aries.example.com","keys":["` + line + `"]}`, err: "key.offer"},
		{name: "no keys", msg: `{"t":"key.offer","url":"https://aries.example.com","keys":[]}`, err: "no key"},
		{name: "too many keys", msg: `{"t":"key.offer","url":"https://aries.example.com","keys":` + mustJSON(t, many) + `}`, err: "at most"},
		{name: "not a key", msg: `{"t":"key.offer","url":"https://aries.example.com","keys":["ssh-ed25519 notbase64"]}`, err: "key 1"},
		{name: "options", msg: `{"t":"key.offer","url":"https://aries.example.com","keys":["restrict ` + line + `"]}`, err: "key 1"},
		{name: "a certificate", msg: `{"t":"key.offer","url":"https://aries.example.com","keys":["` + certLine + `"]}`, err: "certificate"},
		{name: "not JSON", msg: `{"t":`, err: "offer"},
		{name: "no URL", msg: `{"t":"key.offer","keys":["` + line + `"]}`, err: "url"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o, err := ParseOffer([]byte(tc.msg))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("ParseOffer(%s) = %v, want an error naming %q", tc.name, err, tc.err)
				}
				return
			}
			if err != nil || len(o.Keys) != tc.keys {
				t.Errorf("ParseOffer(%s) = %d keys, %v; want %d", tc.name, len(o.Keys), err, tc.keys)
			}
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The three messages make a round trip through their JSON.
func TestMessages(t *testing.T) {
	t.Parallel()
	s := signer(t, "ed25519")
	b := NewOffer(serverURL, []ssh.PublicKey{s.PublicKey()})
	o, err := ParseOffer(b)
	if err != nil || o.URL != serverURL || len(o.Keys) != 1 || string(o.Keys[0].Marshal()) != string(s.PublicKey().Marshal()) {
		t.Fatalf("ParseOffer(NewOffer) = %+v, %v", o, err)
	}
	nonce := NewNonce()
	c, err := ParseChallenge(NewChallenge(0, nonce, ""))
	if err != nil || c.Key != 0 || string(c.Nonce) != string(nonce) {
		t.Fatalf("ParseChallenge(NewChallenge) = %+v, %v", c, err)
	}
	sig, err := Sign(s, serverURL, nonce)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseProof(NewProof(sig))
	if err != nil {
		t.Fatalf("ParseProof(NewProof) = %v", err)
	}
	if err := Verify(s.PublicKey(), serverURL, nonce, p.Sig); err != nil {
		t.Errorf("Verify of a proof through its JSON = %v", err)
	}
	for _, bad := range []string{`{"t":"key.proof","sig":"AAAA"}`, `{"t":"key.proof"}`, `{"t":"key.challenge","sig":""}`} {
		if _, err := ParseProof([]byte(bad)); err == nil {
			t.Errorf("ParseProof(%s) = nil, want an error", bad)
		}
	}
	for _, bad := range []string{`{"t":"key.challenge","key":0,"nonce":"AAAA"}`, `{"t":"key.challenge","key":-1,"nonce":"` + strings.Repeat("A", 44) + `"}`} {
		if _, err := ParseChallenge([]byte(bad)); err == nil {
			t.Errorf("ParseChallenge(%s) = nil, want an error", bad)
		}
	}
}

func TestNormalizeURL(t *testing.T) {
	t.Parallel()
	tests := []struct{ in, want, err string }{
		{in: "https://aries.example.com", want: "https://aries.example.com"},
		{in: "https://Aries.Example.COM/", want: "https://aries.example.com"},
		{in: "HTTPS://aries.example.com:443", want: "https://aries.example.com"},
		{in: "https://aries.example.com:8443/", want: "https://aries.example.com:8443"},
		{in: "https://aries.example.com/aries/", want: "https://aries.example.com/aries"},
		{in: "https://[::1]:8443", want: "https://[::1]:8443"},
		{in: "http://aries.example.com", err: "https"},
		{in: "https://aries.example.com?x=1", err: "query"},
		{in: "https://alice@aries.example.com", err: "user"},
		{in: "https://aries.example.com/#x", err: "fragment"},
		{in: "https://", err: "host"},
		{in: "aries.example.com", err: "https"},
		{in: "https://aries.example.com/a b", err: "path"},
	}
	for _, tc := range tests {
		got, err := NormalizeURL(tc.in)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("NormalizeURL(%q) = %q, %v; want an error naming %q", tc.in, got, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}

func TestConnectURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ in, want string }{
		{"https://aries.example.com", "wss://aries.example.com/v1/connect"},
		{"https://aries.example.com:8443/aries", "wss://aries.example.com:8443/aries/v1/connect"},
	} {
		if got := ConnectURL(tc.in); got != tc.want {
			t.Errorf("ConnectURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func FuzzParseOffer(f *testing.F) {
	f.Add([]byte(`{"t":"key.offer","url":"https://aries.example.com","keys":["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGrjpvZtqfZ6W0d0bdz9l3ip2MEqI1vk8JjkxfvF2wJ8"]}`))
	f.Add([]byte(`{"t":"key.offer","url":"https://a","keys":["","x"]}`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		o, err := ParseOffer(b)
		if err != nil {
			return
		}
		if len(o.Keys) == 0 || len(o.Keys) > MaxKeys {
			t.Fatalf("ParseOffer accepted %d keys", len(o.Keys))
		}
		if _, err := NormalizeURL(o.URL); err != nil {
			t.Fatalf("ParseOffer accepted the URL %q: %v", o.URL, err)
		}
	})
}

func FuzzParseProof(f *testing.F) {
	f.Add([]byte(`{"t":"key.proof","sig":"AAAAC3NzaC1lZDI1NTE5AAAAQA=="}`))
	f.Add([]byte(`{"t":"key.proof","sig":""}`))
	f.Add([]byte(`{"t":"key.proof","v":2,"sig":"AAAAC3NzaC1lZDI1NTE5AAAAQA=="}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := ParseProof(b)
		if err == nil && (p.Sig == nil || p.Sig.Format == "" || len(p.Sig.Blob) == 0 || (p.V != 1 && p.V != 2)) {
			t.Fatalf("ParseProof(%q) = %+v and no error, want a whole signature", b, p)
		}
	})
}

// The transcript begins with its domain as an SSH string, so that no
// signature a key makes for SSH (a userauth request begins with the
// session id, 20 to 64 bytes) or for SSHSIG (whose blob begins with the
// bare magic "SSHSIG") is also a key proof; and every part is framed by
// its length, so that moving bytes between the URL and the nonce makes
// another transcript.
func TestTranscriptFraming(t *testing.T) {
	t.Parallel()
	s := signer(t, "ed25519")
	nonce := NewNonce()
	tr := transcript(serverURL, nonce, s.PublicKey())
	want := append([]byte{0, 0, 0, byte(len(domain))}, domain...)
	if !strings.HasPrefix(string(tr), string(want)) {
		t.Fatalf("the transcript begins %q, want the domain %q as an SSH string", tr[:len(want)], want)
	}
	if n := len(domain); n >= 20 && n <= 64 {
		t.Errorf("the domain's length %d is that of an SSH session id", n)
	}
	shifted := transcript(serverURL+string(nonce[:1]), append(nonce[1:], 0), s.PublicKey())
	if string(shifted) == string(tr) {
		t.Error("a byte moved from the nonce to the URL makes the same transcript")
	}
}

// A signature is checked in its key's own algorithm: one whose format
// names another type is refused before it is verified, and RSA may sign
// with SHA-512 as well as SHA-256.
func TestVerifyAlgorithms(t *testing.T) {
	t.Parallel()
	nonce := NewNonce()
	rsaKey := signer(t, "rsa")
	sha512, err := rsaKey.(ssh.AlgorithmSigner).SignWithAlgorithm(rand.Reader, transcript(serverURL, nonce, rsaKey.PublicKey()), ssh.KeyAlgoRSASHA512)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(rsaKey.PublicKey(), serverURL, nonce, sha512); err != nil {
		t.Errorf("Verify of an RSA proof in SHA-512 = %v, want nil", err)
	}
	ec := signer(t, "ecdsa")
	good, err := Sign(ec, serverURL, nonce)
	if err != nil {
		t.Fatal(err)
	}
	relabeled := *good
	relabeled.Format = ssh.KeyAlgoED25519
	if err := Verify(ec.PublicKey(), serverURL, nonce, &relabeled); err == nil || !strings.Contains(err.Error(), "by a key of type") {
		t.Errorf("Verify of an ECDSA proof labeled %s = %v, want refused for its format", relabeled.Format, err)
	}
	if err := Verify(rsaKey.PublicKey(), serverURL, nonce, good); err == nil {
		t.Error("Verify of an ECDSA signature for an RSA key = nil, want a refusal")
	}
	// An ML-DSA-65 signature under an ML-DSA-87 key's name, and a P-256
	// signature for a P-384 key: each refused for its format.
	m65, m87 := signer(t, "mldsa-65"), signer(t, "mldsa-87")
	sig65, err := Sign(m65, serverURL, nonce)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(m87.PublicKey(), serverURL, nonce, sig65); err == nil || !strings.Contains(err.Error(), "by a key of type") {
		t.Errorf("Verify of an ML-DSA-65 proof for an ML-DSA-87 key = %v, want refused for its format", err)
	}
	if err := Verify(signer(t, "ecdsa-p384").PublicKey(), serverURL, nonce, good); err == nil || !strings.Contains(err.Error(), "by a key of type") {
		t.Errorf("Verify of a P-256 proof for a P-384 key = %v, want refused for its format", err)
	}
}

// What a server's URL may not be, beyond TestNormalizeURL's: an
// escaped path, a URL that carries a query or a fragment however empty,
// and one whose host is not plain. Each would let one spelling stand for
// two URLs, or two spellings of one compare unequal. (A path with "." or
// ".." segments is taken as written, and so only ever compares unequal
// to the configured URL: refused, never confused.)
func TestNormalizeURLRefuses(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"https://aries.example.com/%61ries",
		"https://aries.example.com/a%2Fb",
		"https://aries.example.com?",
		"https://aries.example.com#",
		"https://aries.example.com\\@evil.example.com",
		"https://:443",
		"ftp://aries.example.com",
	} {
		if got, err := NormalizeURL(in); err == nil {
			t.Errorf("NormalizeURL(%q) = %q, want an error", in, got)
		}
	}
}
