package client

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/proto"
)

// hostSigner is a host key of kind: ed25519, p256, p384, mldsa65 or
// mldsa87.
func hostSigner(t *testing.T, kind string) ssh.Signer {
	t.Helper()
	var key crypto.Signer
	var err error
	switch kind {
	case "ed25519":
		_, key, err = ed25519.GenerateKey(rand.Reader)
	case "p256":
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "p384":
		key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	case "mldsa65":
		key, err = mldsa.GenerateKey(mldsa.MLDSA65())
	case "mldsa87":
		key, err = mldsa.GenerateKey(mldsa.MLDSA87())
	default:
		t.Fatalf("no host key of kind %q", kind)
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

// TestHostKeyAlgorithms: the client asks for ML-DSA-87, ML-DSA-65,
// P-384 and Ed25519 host keys, in that order (docs/design/pqc.md §5.4,
// decided 31 Dec 2026), keeping only those x/crypto supports in the
// build, so that a server with several presents its strongest; and a
// server is still taken by any pinned fingerprint, as before.
func TestHostKeyAlgorithms(t *testing.T) {
	t.Parallel()
	// The order is the decided one, with what this build's x/crypto does
	// not support left out: ML-DSA under FIPS 140-3 module v1.0.0.
	supported := ssh.SupportedAlgorithms().HostKeys
	mldsa := slices.Contains(supported, ssh.KeyAlgoMLDSA65)
	want := []string{ssh.KeyAlgoECDSA384, ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256}
	if mldsa {
		want = append([]string{ssh.KeyAlgoMLDSA87, ssh.KeyAlgoMLDSA65}, want...)
	}
	if got := hostKeyAlgorithms(); !slices.Equal(got, want) {
		t.Errorf("hostKeyAlgorithms() = %q, want %q (ML-DSA supported in this build: %v)", got, want, mldsa)
	}
	for _, a := range hostKeyAlgorithms() {
		if !slices.Contains(supported, a) {
			t.Errorf("hostKeyAlgorithms() has %s, which x/crypto does not support in this build", a)
		}
	}
	ok := server(proto.ProtoMin, proto.ProtoMax)
	for _, tc := range []struct {
		name      string
		kinds     []string // the server's host keys
		presented int      // the index of the one presented
		mldsa     bool     // needs ML-DSA in the build
		legacy    bool     // taken only under crypto: legacy_signing: allow
	}{
		{"Ed25519 alone, under allow", []string{"ed25519"}, 0, false, true},
		{"Ubuntu's defaults, Ed25519 and P-256, under allow", []string{"p256", "ed25519"}, 1, false, true},
		{"P-384 beside Ed25519, as the installer makes them", []string{"ed25519", "p384"}, 1, false, false},
		{"P-384 alone", []string{"p384"}, 0, false, false},
		{"ML-DSA-65 beside P-384 and Ed25519", []string{"ed25519", "p384", "mldsa65"}, 2, true, false},
		{"ML-DSA-87 beside ML-DSA-65", []string{"mldsa65", "mldsa87", "ed25519"}, 1, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.mldsa && !mldsa {
				t.Skip("this build's x/crypto has no ML-DSA host keys")
			}
			var keys []ssh.Signer
			var fprs []string
			for _, k := range tc.kinds {
				s := hostSigner(t, k)
				keys = append(keys, s)
				fprs = append(fprs, ssh.FingerprintSHA256(s.PublicKey()))
			}
			w := newWelcomerKeys(t, ok, keys...)
			w.legacy = tc.legacy
			if _, err := w.dialPinned(t, fprs[tc.presented]); err != nil {
				t.Errorf("Dial pinning the %s key of %q = %v, want it presented and taken", tc.kinds[tc.presented], tc.kinds, err)
			}
			// Pinning both, as the installer and a rotation do, takes it too.
			if _, err := w.dialPinned(t, fprs...); err != nil {
				t.Errorf("Dial pinning every key of %q = %v, want it taken", tc.kinds, err)
			}
			for i, f := range fprs {
				if i == tc.presented {
					continue
				}
				_, err := w.dialPinned(t, f)
				if pe, ok := errors.AsType[*proto.Error](err); !ok || pe.Code != proto.CodeAuth || !strings.Contains(pe.Message, "presented "+fprs[tc.presented]) {
					t.Errorf("Dial pinning only the %s key of %q = %v, want refused for the %s key presented", tc.kinds[i], tc.kinds, err, tc.kinds[tc.presented])
				}
			}
		})
	}
}

// TestDialPinsAnyListedHostKey: a dial takes the server for itself when
// it presents any one of the pinned host keys, wherever that key is in
// the list, and refuses it as before when it presents none of them,
// naming the key it was offered and every pinned one by fingerprint.
func TestDialPinsAnyListedHostKey(t *testing.T) {
	t.Parallel()
	w := newWelcomer(t, server(proto.ProtoMin, proto.ProtoMax))
	for _, tc := range []struct {
		name string
		pins []string
	}{
		{"the one key pinned", []string{w.hostKey}},
		{"the first of two", []string{w.hostKey, testFprNew}},
		{"the second of two, as while a new key is rolled out", []string{testFpr, w.hostKey}},
		{"the last of three", []string{testFpr, testFprNew, w.hostKey}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := w.dialPinned(t, tc.pins...); err != nil {
				t.Errorf("Dial pinning %v, to a server presenting %s = %v, want it welcomed", tc.pins, w.hostKey, err)
			}
		})
	}
	for _, tc := range []struct {
		name string
		pins []string
		msg  []string
	}{
		{"one key, another", []string{testFpr},
			[]string{"host key mismatch for 127.0.0.1: the server presented " + w.hostKey + ", a ecdsa-sha2-nistp384 key, but .aries.yaml pins " + testFpr}},
		{"two keys, neither", []string{testFpr, testFprNew},
			[]string{"the server presented " + w.hostKey + ", a ecdsa-sha2-nistp384 key, but .aries.yaml pins " + testFpr + " and " + testFprNew}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := w.dialPinned(t, tc.pins...)
			pe, ok := errors.AsType[*proto.Error](err)
			if !ok || pe.Code != proto.CodeAuth {
				t.Fatalf("Dial pinning %v, to a server presenting %s = %v, want refused with code auth", tc.pins, w.hostKey, err)
			}
			for _, m := range tc.msg {
				if !strings.Contains(pe.Message, m) {
					t.Errorf("Dial pinning %v: message %q, want it to say %q", tc.pins, pe.Message, m)
				}
			}
			if !strings.Contains(pe.Fix, "server.host_keys") || !strings.Contains(pe.Fix, "docs/server.md, Adding a P-384 host key") {
				t.Errorf("Dial pinning %v: fix %q, want it to name server.host_keys and the guide's section on adding a key", tc.pins, pe.Fix)
			}
		})
	}
}

// TestLegacyHostKey: by default aries refuses a server whose host key is
// Ed25519 or P-256, even pinned, since the fingerprint says nothing of
// the type (docs/design/pqc.md §5.4, P3 R2), with a fix naming a P-384
// host key and the allow setting; under crypto: legacy_signing: allow it
// takes it and warns, naming the removal date, on the connection's
// notices as prime says them.
func TestLegacyHostKey(t *testing.T) {
	t.Parallel()
	ok := server(proto.ProtoMin, proto.ProtoMax)
	for _, kind := range []string{"ed25519", "p256"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			s := hostSigner(t, kind)
			w := newWelcomerKeys(t, ok, s)
			_, err := w.dialPinned(t, w.hostKey)
			pe, isPE := errors.AsType[*proto.Error](err)
			if !isPE || pe.Code != proto.CodeAuth || !strings.Contains(pe.Message, "a "+s.PublicKey().Type()+" host key") ||
				!strings.Contains(pe.Fix, "Adding a P-384 host key") || !strings.Contains(pe.Fix, "crypto: legacy_signing: allow") || !strings.Contains(pe.Fix, proto.LegacySigningRemoval) {
				t.Errorf("Dial to a pinned %s host key = %v; want refused, naming its type, with a fix naming a P-384 host key and the setting", kind, err)
			}
			w.legacy = true
			c, err := w.dialPinned(t, w.hostKey)
			if err != nil {
				t.Fatalf("Dial to a pinned %s host key under allow = %v, want it taken", kind, err)
			}
			notices := strings.Join(c.Notices(""), "\n")
			if !strings.Contains(notices, "host key is "+s.PublicKey().Type()) || !strings.Contains(notices, proto.LegacySigningRemoval) {
				t.Errorf("the notices of a connection to a %s host key under allow = %q; want a warning naming the type and %s", kind, notices, proto.LegacySigningRemoval)
			}
		})
	}
}
