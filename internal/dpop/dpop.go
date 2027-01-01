// Package dpop is OAuth 2.0 Demonstrating Proof of Possession (RFC
// 9449), with ES384 and ES256 and the standard library: aries signs a
// short proof for each request that presents its token, with a key it
// keeps, and ariesd checks the proof and that the token is bound to that
// key's thumbprint (docs/design/transport.md §6.4). aries makes a P-384
// key (ES384) for a server that lists ES384, and, where the person
// allows it, a P-256 key (ES256) for an older one; ariesd checks both,
// and accepts ES256 only under crypto: legacy_signing: allow, since it is
// refused by default from P3 R2 (docs/design/pqc.md §5.4). A token leaked
// alone, into a log or through a proxy, is useless without the key. It
// does not protect against theft of the user's data directory: the key
// is kept beside the token, so a copy or a backup of the directory
// holds both.
//
// The server remembers each proof's jti for the window in which its iat
// is accepted, so that a proof is used once; the memory is bounded
// (rule 18) and is the daemon's own: several daemons in front of one
// database would each remember their own (transport.md §13).
package dpop

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ariesworx/aries/internal/jose"
)

// Skew is how far a proof's iat may be from the server's time, either
// way.
const Skew = time.Minute

// Window is how long a proof is remembered: every iat Skew would
// accept.
const Window = 2 * Skew

// MaxProof bounds the size of a proof.
const MaxProof = 4 << 10

// maxJTI bounds a proof's jti.
const maxJTI = 64

// typ is the type a proof's header names (RFC 9449 §4.2).
const typ = "dpop+jwt"

// Reason says why a proof was refused, for the log and the counts; the
// message says it to a person.
type Reason string

// The reasons a proof is refused.
const (
	ReasonMissing   Reason = "missing"   // no proof
	ReasonMalformed Reason = "malformed" // not a proof of this form
	ReasonSignature Reason = "signature" // not signed by the key it carries
	ReasonRequest   Reason = "request"   // for another method or URL
	ReasonToken     Reason = "token"     // for another access token (ath)
	ReasonTime      Reason = "time"      // iat too far from the server's time
	ReasonReplayed  Reason = "replayed"  // its jti was seen in the window
	ReasonBusy      Reason = "busy"      // the proofs remembered are at their bound
	ReasonKey       Reason = "key"       // signed by another key than the token is bound to
)

// Error refuses a proof.
type Error struct {
	Reason Reason
	msg    string
}

func (e *Error) Error() string { return "dpop proof: " + e.msg }

func refuse(r Reason, format string, a ...any) *Error {
	return &Error{Reason: r, msg: fmt.Sprintf(format, a...)}
}

// Algs returns the algorithms a server accepts for proofs, the one it
// prefers first: what it advertises. ES384 alone by default, and ES256
// after it when legacy, crypto: legacy_signing: allow, keeps P-256
// proofs (docs/design/pqc.md §5.4, P3 R2). Each call returns a new
// slice, so that no caller can change what another serves.
func Algs(legacy bool) []string {
	if legacy {
		return []string{jose.AlgES384, jose.AlgES256}
	}
	return []string{jose.AlgES384}
}

// ReasonAlg is a proof that verified, in an algorithm Check knows that
// the server does not accept (Accepted).
const ReasonAlg Reason = "alg"

// Accepted refuses v, a proof Check passed, unless its algorithm is one
// of algs, what the server advertises (Algs): Check verifies ES256 as
// well as ES384, so that the server can say why it refuses a P-256
// proof and how to make another.
func Accepted(v Verified, algs []string) error {
	if slices.Contains(algs, v.Alg) {
		return nil
	}
	return refuse(ReasonAlg, "signed %s, which this server does not accept (it accepts %s)", v.Alg, strings.Join(algs, ", "))
}

// curveOf is the curve of alg, an algorithm accepted; a function, not
// a package variable, so that nothing is set up as a binary starts.
func curveOf(alg string) (elliptic.Curve, bool) {
	switch alg {
	case jose.AlgES384:
		return elliptic.P384(), true
	case jose.AlgES256:
		return elliptic.P256(), true
	}
	return nil, false
}

// NewKey makes a P-384 key for proofs (ES384).
func NewKey() (*ecdsa.PrivateKey, error) { return ecdsa.GenerateKey(elliptic.P384(), rand.Reader) }

// NewKeyFor makes a key for proofs to a server that accepts algs: P-384
// where they list ES384, and otherwise P-256, for a server older than
// ES384, which lists ES256 alone or nothing.
func NewKeyFor(algs []string) (*ecdsa.PrivateKey, error) {
	switch {
	case slices.Contains(algs, jose.AlgES384):
		return NewKey()
	case len(algs) == 0 || slices.Contains(algs, jose.AlgES256):
		return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	return nil, fmt.Errorf("the server accepts DPoP proofs in %s, and aries signs them in ES384 or ES256", strings.Join(algs, ", "))
}

// MarshalKey is k in PKCS #8 PEM, as the key's file holds it.
func MarshalKey(k *ecdsa.PrivateKey) ([]byte, error) {
	b, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}), nil
}

// ParseKey reads a P-384 or P-256 key MarshalKey wrote.
func ParseKey(b []byte) (*ecdsa.PrivateKey, error) {
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "PRIVATE KEY" {
		return nil, errors.New("the DPoP key is not a PKCS #8 private key in PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("the DPoP key: %w", err)
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok || (ek.Curve != elliptic.P384() && ek.Curve != elliptic.P256()) {
		return nil, errors.New("the DPoP key is not a P-384 or P-256 key")
	}
	return ek, nil
}

// Thumbprint is the JWK thumbprint (RFC 7638) of pub, which a bound
// token records as its key (cnf.jkt).
func Thumbprint(pub *ecdsa.PublicKey) string {
	j, err := jose.PublicJWK(pub, "")
	if err != nil {
		return ""
	}
	return j.Thumbprint()
}

type claims struct {
	JTI string `json:"jti"`
	HTM string `json:"htm"`
	HTU string `json:"htu"`
	IAT int64  `json:"iat"`
	ATH string `json:"ath,omitempty"`
}

// ath is the access token's hash a proof carries (RFC 9449 §4.2).
func ath(token string) string {
	if token == "" {
		return ""
	}
	h := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// Proof makes a proof for one request: method to htu, the request's URL
// without query, presenting token (empty at the token endpoint, where
// there is none yet), at the time at.
func Proof(key *ecdsa.PrivateKey, method, htu, token string, at time.Time) (string, error) {
	j, err := jose.PublicJWK(&key.PublicKey, "")
	if err != nil {
		return "", err
	}
	return jose.Sign(key, jose.Header{Typ: typ, JWK: &j}, claims{JTI: rand.Text(), HTM: method, HTU: htu, IAT: at.Unix(), ATH: ath(token)})
}

// Verified is a proof that passed Check: the thumbprint of the key that
// signed it, which the caller compares with the token's, its algorithm,
// and its jti, for Spend.
type Verified struct {
	JKT string
	Alg string
	jti string
}

// Check checks proof for a request of method to one of htus (each a URL
// without query: the server's own URLs and the path, never the request's
// Host), presenting token, at the server's time now. A refusal is an
// *Error. Check remembers nothing: anyone may sign a proof with a key of
// their own, so a proof is remembered (Verifier.Spend) only once the
// request it came with has shown it is owed a token or holds one.
func Check(proof, method string, htus []string, token string, now time.Time) (Verified, error) {
	switch {
	case proof == "":
		return Verified{}, refuse(ReasonMissing, "none was sent")
	case len(proof) > MaxProof:
		return Verified{}, refuse(ReasonMalformed, "over %d bytes", MaxProof)
	}
	j, err := jose.Parse(proof)
	if err != nil {
		return Verified{}, refuse(ReasonMalformed, "%v", err)
	}
	h := j.Header
	curve, ok := curveOf(h.Alg)
	if h.Typ != typ || !ok || h.JWK == nil || h.JWK.Kty != "EC" {
		return Verified{}, refuse(ReasonMalformed, "typ, alg or key not accepted: dpop+jwt, and ES384 with a P-384 key or ES256 with a P-256 key")
	}
	pub, err := h.JWK.PublicKey()
	if err != nil {
		return Verified{}, refuse(ReasonMalformed, "its key: %v", err)
	}
	if ek, ok := pub.(*ecdsa.PublicKey); !ok || ek.Curve != curve {
		return Verified{}, refuse(ReasonMalformed, "an %s proof whose key is of another curve", h.Alg)
	}
	if err := j.Verify(pub); err != nil {
		return Verified{}, refuse(ReasonSignature, "%v", err)
	}
	var c claims
	if err := json.Unmarshal(j.Payload, &c); err != nil {
		return Verified{}, refuse(ReasonMalformed, "claims: %v", err)
	}
	if c.JTI == "" || len(c.JTI) > maxJTI {
		return Verified{}, refuse(ReasonMalformed, "jti missing or over %d bytes", maxJTI)
	}
	if c.HTM != method {
		return Verified{}, refuse(ReasonRequest, "for %q, not %s", c.HTM, method)
	}
	if u, ok := normalize(c.HTU); !ok || !slices.Contains(htus, u) {
		return Verified{}, refuse(ReasonRequest, "for another URL than this server's %s", strings.Join(htus, " or "))
	}
	if c.ATH != ath(token) {
		return Verified{}, refuse(ReasonToken, "not made for the token it comes with")
	}
	iat := time.Unix(c.IAT, 0)
	if iat.Before(now.Add(-Skew)) || iat.After(now.Add(Skew)) {
		return Verified{}, refuse(ReasonTime, "made at %s, more than %s from the server's time %s; check this machine's clock",
			iat.UTC().Format(time.RFC3339), Skew, now.UTC().Format(time.RFC3339))
	}
	return Verified{JKT: h.JWK.Thumbprint(), Alg: h.Alg, jti: c.JTI}, nil
}

// Verifier remembers each proof spent for Window, so that a proof is
// used once. It holds at most a bounded number; past that a proof is
// refused, busy, until the oldest age out. It is safe for concurrent
// use.
type Verifier struct {
	max int

	mu   sync.Mutex
	seen map[string]time.Time // jti → when it may be forgotten
	// order is the proofs remembered in the order they were spent, which
	// is the order they may be forgotten in while now does not go
	// backward (the store's time does not, rule 19); so forgetting is
	// from the front, and costs nothing for a proof still remembered.
	order []spent
}

// spent is one proof remembered.
type spent struct {
	jti   string
	until time.Time
}

// NewVerifier returns a Verifier that remembers at most most proofs.
func NewVerifier(most int) *Verifier {
	return &Verifier{max: most, seen: map[string]time.Time{}}
}

// Len is how many proofs are remembered.
func (v *Verifier) Len() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.seen)
}

// Verify is Check, for a token bound to the key whose thumbprint is
// jkt, and Spend: a proof by another key is refused (ReasonKey) before
// it is remembered, so that a token without its key fills nothing. It
// returns the proof it passed.
func (v *Verifier) Verify(proof, method string, htus []string, token, jkt string, now time.Time) (Verified, error) {
	p, err := Check(proof, method, htus, token, now)
	if err != nil {
		return Verified{}, err
	}
	if p.JKT != jkt {
		return Verified{}, refuse(ReasonKey, "signed by another key than the token is bound to")
	}
	if err := v.Spend(p, now); err != nil {
		return Verified{}, err
	}
	return p, nil
}

// Spend remembers p, which Check passed, for Window from now: a proof
// remembered already is refused (ReasonReplayed), and one past the
// bound (ReasonBusy).
func (v *Verifier) Spend(p Verified, now time.Time) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.forget(now)
	if until, ok := v.seen[p.jti]; ok && now.Before(until) {
		return refuse(ReasonReplayed, "used already")
	}
	if len(v.order) >= v.max {
		return refuse(ReasonBusy, "the server holds %d proofs from the last %s, the most it may", v.max, Window)
	}
	until := now.Add(Window)
	v.seen[p.jti] = until
	v.order = append(v.order, spent{jti: p.jti, until: until})
	return nil
}

// Prune forgets the proofs whose window has passed at now.
func (v *Verifier) Prune(now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.forget(now)
}

// forget drops the proofs at the front of order whose window has passed
// at now; v.mu is held.
func (v *Verifier) forget(now time.Time) {
	i := 0
	for ; i < len(v.order) && !now.Before(v.order[i].until); i++ {
		// Were now ever to go backward, a jti forgotten could be spent
		// again before its first entry reached the front; that entry
		// must not forget the second.
		if e := v.order[i]; v.seen[e.jti].Equal(e.until) {
			delete(v.seen, e.jti)
		}
	}
	clear(v.order[:i]) // let go of the jtis before append reuses the array
	v.order = v.order[i:]
}

// normalize is htu as the server's URLs are written: https, the host in
// lowercase without the default port, and the path, with no query or
// fragment (RFC 9449 §4.3).
func normalize(htu string) (string, bool) {
	u, err := url.Parse(htu)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" && p != "443" {
		host += ":" + p
	}
	return "https://" + host + u.EscapedPath(), true
}
