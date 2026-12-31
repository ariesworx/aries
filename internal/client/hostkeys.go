package client

import (
	"slices"

	"golang.org/x/crypto/ssh"
)

// preferredHostKeys are the host key algorithms the client asks for,
// strongest first (docs/design/pqc.md §5.4, decided 31 Dec 2026): a
// server presents the first of them it holds, so a server with an
// ML-DSA or P-384 key beside its Ed25519 key presents that, and one
// with Ubuntu's defaults (Ed25519, P-256, RSA) still presents Ed25519.
// The pin is by fingerprint alone, so an operator who adds a stronger
// key pins its fingerprint first (docs/server.md, host key rotation).
var preferredHostKeys = [...]string{ssh.KeyAlgoMLDSA87, ssh.KeyAlgoMLDSA65, ssh.KeyAlgoECDSA384, ssh.KeyAlgoED25519}

// hostKeyAlgorithms is preferredHostKeys, keeping those x/crypto
// supports in this build: it has no ML-DSA under FIPS 140-3 module
// v1.0.0, or before Go 1.27.
func hostKeyAlgorithms() []string {
	supported := ssh.SupportedAlgorithms().HostKeys
	out := make([]string, 0, len(preferredHostKeys))
	for _, a := range preferredHostKeys {
		if slices.Contains(supported, a) {
			out = append(out, a)
		}
	}
	return out
}
