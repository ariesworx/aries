// Package pqtls is the policy for TLS key exchange that aries, ariesd,
// Sextant and aries-relay share (docs/design/pqc.md §5.0 and §5.3, P2):
// the values of a `key_exchange:` setting, `hybrid` or `any`, and of
// `crypto: profile:`, `nist` or `cnsa2`; the groups each allows, applied
// to a *tls.Config; and whether a negotiated group is post-quantum.
//
// crypto/tls orders the groups it offers and accepts by its own
// preference, whatever the order of CurvePreferences, which only says
// which are enabled: so a policy is a set, not an order.
//
// Standard library only; it opens no connection.
package pqtls

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
)

// The values of key_exchange:. Any is the default until a later
// release makes Hybrid the default and then removes Any (pqc.md §5,
// PQ-11: announced in R1, the default in R2, Any removed by 31 March
// 2027).
const (
	// Hybrid allows only key exchanges that combine ML-KEM with an
	// elliptic curve (or, under CNSA2, ML-KEM-1024 alone), and so TLS
	// 1.3, the only version that has them.
	Hybrid = "hybrid"
	// Any allows Go's defaults: a hybrid where the peer offers one, and
	// otherwise a classical curve.
	Any = "any"
)

// The values of crypto: profile:.
const (
	// NIST is NIST's parameters, the default (PQ-0).
	NIST = "nist"
	// CNSA2 narrows to CNSA 2.0's: ML-KEM-1024, as SecP384r1MLKEM1024
	// or MLKEM1024 alone (PQ-1).
	CNSA2 = "cnsa2"
)

// Removal is the date by which a release removes Any (pqc.md §5, PQ-2),
// as warnings and fixes word it.
const Removal = "31 March 2027"

// Policy is one key_exchange: and crypto: profile:, as Parse resolves
// them.
type Policy struct {
	KeyExchange string
	Profile     string
}

// Default is the policy of a setting left out.
var Default = Policy{KeyExchange: Any, Profile: NIST}

// Parse resolves kex and profile, each as a setting gives it, empty for
// the default; the error names the setting and its fix, for the caller
// to prefix with where it is.
func Parse(kex, profile string) (Policy, error) {
	p := Default
	switch kex {
	case "":
	case Hybrid, Any:
		p.KeyExchange = kex
	default:
		return Policy{}, fmt.Errorf("key_exchange: %q is not hybrid or any; fix: set it to hybrid, or leave it out", kex)
	}
	switch profile {
	case "":
	case NIST, CNSA2:
		p.Profile = profile
	default:
		return Policy{}, fmt.Errorf("profile: %q is not nist or cnsa2; fix: set it to cnsa2 for CNSA 2.0, or leave it out", profile)
	}
	return p, nil
}

// IsHybrid reports whether p refuses a classical key exchange.
func (p Policy) IsHybrid() bool { return p.KeyExchange == Hybrid }

var (
	hybrids = []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024}
	cnsa2   = []tls.CurveID{tls.SecP384r1MLKEM1024, tls.MLKEM1024}
	// classical are the elliptic curves crypto/tls enables by default.
	classical = []tls.CurveID{tls.CurveP384, tls.CurveP521, tls.X25519, tls.CurveP256}
)

// Groups are the groups p allows, or nil for crypto/tls's defaults.
func (p Policy) Groups() []tls.CurveID {
	switch {
	case p.Profile == CNSA2 && p.IsHybrid():
		return slices.Clone(cnsa2)
	case p.Profile == CNSA2:
		return slices.Concat(cnsa2, classical)
	case p.IsHybrid():
		return slices.Clone(hybrids)
	}
	return nil
}

// Apply sets cfg's groups to p's and, under Hybrid, its least version
// to TLS 1.3. Under Any with NIST it leaves cfg as it is.
func (p Policy) Apply(cfg *tls.Config) {
	if g := p.Groups(); g != nil {
		cfg.CurvePreferences = g
	}
	if p.IsHybrid() {
		cfg.MinVersion = tls.VersionTLS13
	}
}

// Client applies p to cfg, a client's, and, when onClassical is set,
// tells it of each handshake that negotiated no post-quantum group,
// once for each group: so it is called at most as many times as
// crypto/tls has classical groups, however many peers and handshakes
// there are. It chains any VerifyConnection cfg had.
func (p Policy) Client(cfg *tls.Config, onClassical func(tls.CurveID)) {
	p.Apply(cfg)
	if onClassical == nil {
		return
	}
	var (
		mu   sync.Mutex
		seen = map[tls.CurveID]bool{}
	)
	next := cfg.VerifyConnection
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if next != nil {
			if err := next(cs); err != nil {
				return err
			}
		}
		if PostQuantum(cs.CurveID) {
			return nil
		}
		mu.Lock()
		first := !seen[cs.CurveID]
		seen[cs.CurveID] = true
		mu.Unlock()
		if first {
			onClassical(cs.CurveID)
		}
		return nil
	}
}

// Allowed reports whether a handshake that negotiated id meets p.
func (p Policy) Allowed(id tls.CurveID) bool {
	if g := p.Groups(); g != nil {
		return slices.Contains(g, id)
	}
	return true
}

// PostQuantum reports whether id is a post-quantum key exchange: a
// hybrid of ML-KEM with an elliptic curve, or ML-KEM-1024 alone.
func PostQuantum(id tls.CurveID) bool {
	return slices.Contains(hybrids, id) || id == tls.MLKEM1024
}

// Refused reports whether err, from a TLS handshake, is the peer's
// alert that it shares no group or version with this end:
// handshake_failure (40), protocol_version (70) or
// insufficient_security (71); or this end's own refusal of the same.
// Under Hybrid that is what meeting a classical peer looks like.
//
// crypto/tls returns a peer's alert as a *net.OpError whose Op is
// "remote error", around an alert of a type it does not export, so the
// alert is known by its text, which is crypto/tls's own and fixed.
func Refused(err error) bool {
	if a, ok := errors.AsType[tls.AlertError](err); ok {
		return a == 40 || a == 70 || a == 71
	}
	op, ok := errors.AsType[*net.OpError](err)
	if !ok || op.Op != "remote error" || op.Err == nil {
		return false
	}
	switch op.Err.Error() {
	case "tls: handshake failure", "tls: protocol version not supported", "tls: insufficient security level":
		return true
	}
	return false
}
