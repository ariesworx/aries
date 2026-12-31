package server

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/proto"
)

// The SSH key types the server knows, as an authorized_keys line names
// them: what keys: accept: may list (docs/design/pqc.md §5.4).
var knownKeyTypes = [...]string{
	ssh.KeyAlgoMLDSA87, ssh.KeyAlgoMLDSA65, ssh.KeyAlgoMLDSA44, ssh.KeyAlgoMLDSA44Ed25519,
	ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoECDSA256, ssh.KeyAlgoED25519, ssh.KeyAlgoRSA,
	ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256,
}

// SecurityKeysEnd is when FIDO security keys (sk-ssh-ed25519,
// sk-ecdsa-sha2-nistp256) stop being taken: NIST disallows signing with
// Ed25519 and P-256 after 31 December 2027, and no security-key type of
// another algorithm exists (PQ-10, decided 31 Dec 2026). Until then they
// are taken with a warning, unless keys: accept: lists types and leaves
// theirs out, which refuses them as any type it leaves out.
var SecurityKeysEnd = proto.SecurityKeysEnd

// securityKey reports whether t is a FIDO security key's type.
func securityKey(t string) bool { return t == ssh.KeyAlgoSKED25519 || t == ssh.KeyAlgoSKECDSA256 }

// legacyKeyType reports whether t signs with Ed25519 or P-256, which
// the server refuses unless crypto: legacy_signing: allow is set
// (docs/design/pqc.md §5.4, P3 R2). A security key is not one: it is
// taken until SecurityKeysEnd either way (PQ-10).
func legacyKeyType(t string) bool { return t == ssh.KeyAlgoED25519 || t == ssh.KeyAlgoECDSA256 }

// KeysSettings is the server's keys: section: which SSH key types the
// control store takes and the keys file and the key proof let in.
type KeysSettings struct {
	// Accept lists the types taken, as authorized_keys names them
	// (ecdsa-sha2-nistp384, ssh-mldsa-65, ...); empty takes every type
	// the server knows but Ed25519 and P-256, which it takes only under
	// crypto: legacy_signing: allow. It narrows what that setting allows,
	// and cannot widen it.
	Accept []string `yaml:"accept"`
}

// resolve checks Accept: each a type the server knows, none twice, and
// none of Ed25519 and P-256 unless legacy, crypto: legacy_signing:
// allow, is set, so that the list cannot keep them past the setting's
// removal.
func (k KeysSettings) resolve(legacy bool) error {
	for i, t := range k.Accept {
		if !slices.Contains(knownKeyTypes[:], t) {
			return fmt.Errorf("keys: accept: %q is not an SSH key type this server knows; fix: list types from %s, or leave keys: accept: out to take them all",
				t, strings.Join(knownKeyTypes[:], ", "))
		}
		if slices.Contains(k.Accept[:i], t) {
			return fmt.Errorf("keys: accept: lists %s twice; fix: delete one", t)
		}
		if legacyKeyType(t) && !legacy {
			return fmt.Errorf("keys: accept: lists %s, which signs with Ed25519 or P-256 and is refused unless crypto: legacy_signing: allow is set; fix: remove it from keys: accept:, or set crypto: legacy_signing: allow, which keeps it until a release by %s removes the setting",
				t, proto.LegacySigningRemoval)
		}
	}
	return nil
}

// keyTypeRefusal is why the server refuses a key of type t at now, or
// nil: a type keys: accept: does not list, or a security key after
// SecurityKeysEnd.
func (s *Server) keyTypeRefusal(t string, now time.Time) *proto.Error {
	return keyTypeRefused(s.cfg.KeyTypes, s.cfg.LegacySigning, t, now)
}

// KeyTypeNote is what the operator is told of a key of type t that
// `ariesd control init` imports at now, under keys: accept: accept and
// crypto: legacy_signing: allow when legacy: why
// the server will not take it, or "". The import takes every key it
// reads, as before; the server decides at the keys file and the key
// proof. What is coming for a type it takes (keyTypeWarning) is not
// said for each line, which would be every line of most files today;
// `aries admin status` counts them.
func KeyTypeNote(accept []string, legacy bool, t string, now time.Time) string {
	if perr := keyTypeRefused(accept, legacy, t, now); perr != nil {
		return perr.Message + "; it is imported, and the keys file leaves it out and the key proof refuses it"
	}
	return ""
}

// keyTypeRefused is keyTypeRefusal under keys: accept: accept, and
// crypto: legacy_signing: allow when legacy.
func keyTypeRefused(accept []string, legacy bool, t string, now time.Time) *proto.Error {
	if securityKey(t) && !now.Before(SecurityKeysEnd) {
		return proto.Errf(proto.CodeForbidden, "make a key of another type, such as `ssh-keygen -t ecdsa -b 384`, and have an admin add it",
			fmt.Sprintf("a security key (%s) is refused from %s: NIST disallows signing with Ed25519 and P-256 after 2027, and no security key of another algorithm exists",
				t, SecurityKeysEnd.Format(time.DateOnly)))
	}
	if legacyKeyType(t) && !legacy {
		return proto.Errf(proto.CodeForbidden, "make a P-384 key, `ssh-keygen -t ecdsa -b 384`, and have an admin add it (`aries admin key add PRINCIPAL FILE.pub`); "+legacySigningFix,
			fmt.Sprintf("this server refuses %s keys: NIST disallows signing with Ed25519 and P-256 after 2027 (docs/server.md, Moving off Ed25519 and P-256)", t))
	}
	if a := accept; len(a) > 0 && !slices.Contains(a, t) {
		return proto.Errf(proto.CodeForbidden, fmt.Sprintf("make a key of a type it takes (%s), such as `ssh-keygen -t ecdsa -b 384`, or ask the server's operator to add %s to keys: accept:", strings.Join(a, ", "), t),
			fmt.Sprintf("this server takes no %s keys (keys: accept:)", t))
	}
	return nil
}

// keyTypeWarning is what the server says of a key of type t it takes
// at now, or "": a security key until SecurityKeysEnd, and an Ed25519 or
// P-256 key, which it takes only under crypto: legacy_signing: allow.
func keyTypeWarning(t string, now time.Time) string {
	switch {
	case securityKey(t) && now.Before(SecurityKeysEnd):
		return fmt.Sprintf("a security key (%s) is taken until %s and refused after it; add a key of another type before then, such as `ssh-keygen -t ecdsa -b 384`",
			t, SecurityKeysEnd.Add(-time.Second).Format(time.DateOnly))
	case legacyKeyType(t):
		return fmt.Sprintf("%s keys are taken only under crypto: legacy_signing: allow, which a release by %s removes (docs/server.md, Moving off Ed25519 and P-256); add a P-384 key, `ssh-keygen -t ecdsa -b 384`",
			t, proto.LegacySigningRemoval)
	}
	return ""
}

// storeNow is the store's time where there is a control store (rule
// 19), and the server's clock otherwise.
func (s *Server) storeNow() time.Time {
	if s.cfg.Control != nil {
		return s.cfg.Control.Now()
	}
	return s.now()
}
