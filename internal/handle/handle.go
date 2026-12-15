// Package handle is the opaque stand-in for a principal (design §15.6
// depth 2, decision 97). One constructor, [New], turns a principal's
// name into the p_ value the journal, the audit stream, a span and an
// exported log record all share. The same key and the same HMAC make a
// session's stand-in, which is how a session id that names a machine
// stays off those lines.
//
// The key never leaves the caller. A handle is not a secret, and it is
// not a name: resolving it is a separate, authorized read.
package handle

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Kind says which stand-in [New] makes. Person and Session share one
// key and one HMAC; the domain keeps a session id from colliding with
// a principal of the same text.
type Kind int

const (
	// Person is a principal's handle: p_ and 16 hex digits.
	Person Kind = iota
	// Session is a session id's stand-in: s_ and 16 hex digits.
	Session
	// Machine is a client machine's stand-in, which an event stores
	// under record_machine: hash: m_ and 16 hex digits.
	Machine
	// TrustRule is a trust rule's stand-in on a journal line: t_ and 16
	// hex digits. A rule's name is one an admin chose, and may be a
	// person's, so it is no more written than a principal's.
	TrustRule
)

// KeyBytes is the HMAC key [New] requires, 256 bits, the size of the
// file telemetry keeps for it.
const KeyBytes = 32

// Unavailable is what a journal writes for a principal or a session
// when it has no key. It is not a name and not a handle: [Valid] and
// [ValidSession] refuse it. The journal warns once when it uses it.
const Unavailable = "unavailable"

const (
	personPrefix  = "p_"
	sessionPrefix = "s_"
	// sessionDomain keeps a session's stand-in apart from a principal
	// whose name is the same text. It is part of the value the HMAC
	// covers, and changing it would unlink every session stand-in
	// already exported.
	sessionDomain = "session\x00"
	machinePrefix = "m_"
	// machineDomain keeps a machine's stand-in apart from a principal's
	// and a session's of the same text. Changing it would change every
	// machine an event log already stores.
	machineDomain = "machine\x00"
	trustPrefix   = "t_"
	// trustDomain keeps a trust rule's stand-in apart from a principal's
	// of the same text: a rule an admin named after a person does not
	// share that person's handle. Changing it would unlink every rule's
	// stand-in already in a journal.
	trustDomain = "trust_rule\x00"
	hexDigits   = 16
)

// Handle is a stand-in. The zero Handle is no stand-in: [New] returns
// it when it cannot make one, and [Handle.String] is empty.
type Handle struct{ s string }

// New is the only constructor. key is the server's 256-bit HMAC key
// and value is the principal's name or the session id. A key of any
// other length, an empty value, or a kind this package does not know
// returns the zero Handle, so a caller cannot log the name in its place.
func New(key []byte, kind Kind, value string) Handle {
	if len(key) != KeyBytes || value == "" {
		return Handle{}
	}
	var prefix, domain string
	switch kind {
	case Person:
		prefix = personPrefix
	case Session:
		prefix, domain = sessionPrefix, sessionDomain
	case Machine:
		prefix, domain = machinePrefix, machineDomain
	case TrustRule:
		prefix, domain = trustPrefix, trustDomain
	default:
		return Handle{}
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain))
	_, _ = mac.Write([]byte(value))
	return Handle{s: prefix + hex.EncodeToString(mac.Sum(nil))[:hexDigits]}
}

// String is the stand-in, or "" for the zero Handle.
func (h Handle) String() string { return h.s }

// IsZero reports whether h is the zero Handle.
func (h Handle) IsZero() bool { return h.s == "" }

// Valid reports whether s has the form of a principal's handle.
func Valid(s string) bool { return valid(s, personPrefix) }

// ValidSession reports whether s has the form of a session's stand-in.
func ValidSession(s string) bool { return valid(s, sessionPrefix) }

// ValidMachine reports whether s has the form of a machine's stand-in.
func ValidMachine(s string) bool { return valid(s, machinePrefix) }

// ValidTrustRule reports whether s has the form of a trust rule's
// stand-in.
func ValidTrustRule(s string) bool { return valid(s, trustPrefix) }

func valid(s, prefix string) bool {
	rest, ok := strings.CutPrefix(s, prefix)
	if !ok || len(rest) != hexDigits {
		return false
	}
	for i := range len(rest) {
		c := rest[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Namer makes the handles for a server's key. It reports false when it
// has no key, and then the caller writes nothing in place of the name.
type Namer interface {
	Principal(name string) (Handle, bool)
	Session(id string) (Handle, bool)
	TrustRule(name string) (Handle, bool)
}

// KeyNamer is a [Namer] over key. The key is copied.
func KeyNamer(key []byte) Namer {
	k := make([]byte, len(key))
	copy(k, key)
	return keyNamer{key: k}
}

type keyNamer struct{ key []byte }

func (k keyNamer) Principal(name string) (Handle, bool) {
	h := New(k.key, Person, name)
	return h, !h.IsZero()
}

func (k keyNamer) Session(id string) (Handle, bool) {
	h := New(k.key, Session, id)
	return h, !h.IsZero()
}

func (k keyNamer) TrustRule(name string) (Handle, bool) {
	h := New(k.key, TrustRule, name)
	return h, !h.IsZero()
}

// TargetTrustRule reports whether an audit line's target for op is a
// trust rule's name, which the journal writes as the rule's stand-in.
func TargetTrustRule(op string) bool {
	switch op {
	case "trust.add", "trust.set", "trust.remove":
		return true
	default:
		return false
	}
}

// TargetPrincipal reports the principal an audit line's target names.
// project is set when the target is PROJECT/PRINCIPAL, as a membership's
// and the role @coordinators' are. ok is false when the target is not a
// principal: a project id, a key's fingerprint, or a trust rule's name
// ([TargetTrustRule]).
func TargetPrincipal(op, target string) (principal, project string, ok bool) {
	switch op {
	case "principal.add", "principal.disable", "principal.enable", "principal.set",
		"identity.invite", "identity.remove", "identity.bind",
		"signin.grant", "signin.end":
		return target, "", target != ""
	case "member.set", "member.remove", "coordinator.grant", "coordinator.revoke":
		project, principal, found := strings.Cut(target, "/")
		if !found || principal == "" {
			return "", "", false
		}
		return principal, project, true
	default:
		return "", "", false
	}
}
