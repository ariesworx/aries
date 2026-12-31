package client

import (
	"fmt"
	"slices"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/proto"
)

// preferredHostKeys are the host key algorithms the client asks for,
// strongest first (docs/design/pqc.md §5.4, decided 31 Dec 2026): a
// server presents the first of them it holds, so a server with an
// ML-DSA or P-384 key beside its Ed25519 key presents that, and one
// with Ubuntu's defaults (Ed25519, P-256, RSA) still presents Ed25519.
// The pin is by fingerprint alone, so an operator who adds a stronger
// key pins its fingerprint first (docs/server.md, host key rotation).
var preferredHostKeys = [...]string{ssh.KeyAlgoMLDSA87, ssh.KeyAlgoMLDSA65, ssh.KeyAlgoECDSA384, ssh.KeyAlgoED25519}

// hostKeyMismatch refuses a server whose host key, of its type,
// .aries.yaml does not pin. A server that also holds a P-384 or ML-DSA
// key presents it to this aries first, which reads like a changed key
// to a file that pins Ed25519 alone: the message names the key's type,
// and the fix the guide's section on adding one.
func hostKeyMismatch(host string, key ssh.PublicKey, pinned []string) *proto.Error {
	return proto.Errf(proto.CodeAuth,
		"if the server's host key was changed or added, confirm the key it presents with the admin out of band, then add it to server.host_keys (docs/server.md, Adding a P-384 host key); otherwise do not connect",
		fmt.Sprintf("host key mismatch for %s: the server presented %s, a %s key, but %s pins %s", host, ssh.FingerprintSHA256(key), key.Type(), ConfigFile, andList(pinned)))
}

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
