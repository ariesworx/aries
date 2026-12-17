package oidc

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/oidc/oidctest"
)

// reloadFiles are a provider's files in a directory of the test's, which
// it changes between reloads.
type reloadFiles struct{ secret, ca, jwks string }

func newReloadFiles(t *testing.T, iss *oidctest.Issuer, secret string, jwks []byte) reloadFiles {
	t.Helper()
	dir := t.TempDir()
	f := reloadFiles{secret: filepath.Join(dir, "secret"), ca: filepath.Join(dir, "ca.pem"), jwks: filepath.Join(dir, "jwks.json")}
	ca, err := os.ReadFile(iss.CAFile)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.secret, []byte(secret+"\n"))
	writeFile(t, f.ca, ca)
	writeFile(t, f.jwks, jwks)
	return f
}

// writeFile replaces path's content, keeping its mode, or makes it 0600.
func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o600); err != nil { //nolint:gosec // a path in the test's own directory
		t.Fatal(err)
	}
}

// openStatic opens a provider with every endpoint written out and the
// keys from f.jwks, so that a sign-in reads all three of f's files.
func openStatic(t *testing.T, iss *oidctest.Issuer, f reloadFiles, clk *clock) *Provider {
	t.Helper()
	p, err := Open(Settings{Name: "corp", Kind: KindOIDC, Issuer: iss.URL, ClientID: oidctest.ClientID,
		ClientSecretFile: f.secret, CAFile: f.ca, Discovery: DiscoveryStatic,
		AuthorizationEndpoint: iss.URL + "/authorize", TokenEndpoint: iss.URL + "/token", JWKSFile: f.jwks}, options(clk))
	if err != nil {
		t.Fatalf("Open = %v", err)
	}
	return p
}

// signIn signs alice in at p, through iss, and checks her ID token: the
// client secret at the token endpoint, the CA for both requests, and
// the key set for the token.
func signIn(t *testing.T, p *Provider, iss *oidctest.Issuer) error {
	t.Helper()
	const redirect = "https://aries.example.com/auth/callback"
	verifier := "a-verifier-of-enough-length-for-pkce-0123456789abcdef"
	u, err := p.AuthorizeURL(t.Context(), AuthRequest{State: "st", Nonce: "nn", Challenge: challenge(verifier), Redirect: redirect})
	if err != nil {
		return err
	}
	idt, err := p.Exchange(t.Context(), authorize(t, iss, u).Get("code"), verifier, redirect)
	if err != nil {
		return err
	}
	_, err = p.Check(t.Context(), idt, Expect{Nonce: "nn"})
	return err
}

// TestProviderReload: a provider opened with a stale secret and a key set
// without the issuer's key signs no one in; once the files are replaced,
// Reload takes them, at once, with no restart.
func TestProviderReload(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	clk := newClock()
	iss.Clock(clk.Now)
	f := newReloadFiles(t, iss, "a-revoked-secret", iss.JWKSAs("a-retired-key"))
	p := openStatic(t, iss, f, clk)
	if err := signIn(t, p, iss); err == nil {
		t.Fatal("a sign-in with the stale secret and keys passed")
	}
	writeFile(t, f.secret, []byte(oidctest.Secret+"\n"))
	writeFile(t, f.jwks, iss.JWKS())
	if err := p.Reload(); err != nil {
		t.Fatalf("Reload = %v", err)
	}
	if err := signIn(t, p, iss); err != nil {
		t.Fatalf("a sign-in after Reload = %v, want the new secret and keys taken", err)
	}
	if s := p.Status(); len(s.Keys.KeyIDs) != 1 || s.Keys.KeyIDs[0] != "stand-in-1" || !s.Keys.ReadAt.Equal(clk.Now()) {
		t.Errorf("Status().Keys after Reload = %+v, want the new key, read now", s.Keys)
	}
}

// TestProviderReloadKeeps: when one of a provider's files does not read,
// Reload changes nothing, the files that did read included, and the
// provider signs people in as it did.
func TestProviderReloadKeeps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		spoil func(t *testing.T, f reloadFiles)
		want  string
	}{
		{"a secret file others can read", func(t *testing.T, f reloadFiles) {
			if err := os.Chmod(f.secret, 0o644); err != nil { //nolint:gosec // too open, on purpose
				t.Fatal(err)
			}
		}, "0600"},
		{"no secret file", func(t *testing.T, f reloadFiles) { remove(t, f.secret) }, "client_secret_file"},
		{"an empty secret file", func(t *testing.T, f reloadFiles) { writeFile(t, f.secret, []byte("\n")) }, "empty"},
		{"no CA file", func(t *testing.T, f reloadFiles) { remove(t, f.ca) }, "ca_file"},
		{"a CA file with no certificate", func(t *testing.T, f reloadFiles) { writeFile(t, f.ca, []byte("not a certificate\n")) }, "no certificate"},
		{"no key set file", func(t *testing.T, f reloadFiles) { remove(t, f.jwks) }, "jwks_file"},
		{"a key set file that is not JSON", func(t *testing.T, f reloadFiles) { writeFile(t, f.jwks, []byte("{")) }, "jwks_file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if strings.Contains(tc.name, "others can read") && runtime.GOOS == "windows" {
				t.Skip("Windows has no mode bits to check")
			}
			iss := oidctest.New(t)
			clk := newClock()
			iss.Clock(clk.Now)
			f := newReloadFiles(t, iss, oidctest.Secret, iss.JWKS())
			p := openStatic(t, iss, f, clk)
			// Every file changes, and one of them does not read: the
			// ones that read are not taken either.
			writeFile(t, f.secret, []byte("a-secret-the-provider-does-not-know\n"))
			writeFile(t, f.jwks, iss.JWKSAs("a-key-the-provider-does-not-sign-with"))
			tc.spoil(t, f)
			err := p.Reload()
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "corp") {
				t.Fatalf("Reload(%s) = %v, want an error naming corp and %q", tc.name, err, tc.want)
			}
			if err := signIn(t, p, iss); err != nil {
				t.Errorf("a sign-in after a failed Reload = %v, want the secret, CA and keys the provider had", err)
			}
		})
	}
}

// anotherCA is the PEM of a self-signed certificate authority that has
// signed no certificate the stand-in serves. (Every stand-in serves
// httptest's one certificate, so another stand-in's CAFile would not do.)
func anotherCA(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "another CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// TestProviderReloadCA: a provider found by discovery takes a new CA file
// for its next request, the discovery that failed under the old one and
// the key set its verifier fetches included.
func TestProviderReloadCA(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	clk := newClock()
	iss.Clock(clk.Now)
	right, err := os.ReadFile(iss.CAFile)
	if err != nil {
		t.Fatal(err)
	}
	wrong := anotherCA(t)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	writeFile(t, ca, wrong)
	p, err := Open(Settings{Name: "corp", Kind: KindOIDC, Issuer: iss.URL, ClientID: oidctest.ClientID, CAFile: ca}, options(clk))
	if err != nil {
		t.Fatal(err)
	}
	req := AuthRequest{State: "st", Nonce: "nn", Challenge: challenge("a-verifier-of-enough-length-for-pkce-0123456789abcdef"),
		Redirect: "https://aries.example.com/auth/callback"}
	if _, err := p.AuthorizeURL(t.Context(), req); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("AuthorizeURL under another issuer's CA = %v, want ErrUnavailable", err)
	}
	writeFile(t, ca, right)
	if err := p.Reload(); err != nil {
		t.Fatalf("Reload = %v", err)
	}
	// The clock has not moved: the discovery that failed is tried again
	// at once, under the new CA, not a Refetch later.
	if _, err := p.AuthorizeURL(t.Context(), req); err != nil {
		t.Fatalf("AuthorizeURL after Reload = %v, want the discovery read under the new CA", err)
	}
	writeFile(t, ca, wrong)
	if err := p.Reload(); err != nil {
		t.Fatalf("Reload = %v", err)
	}
	now := clk.Now()
	tok := iss.Sign(map[string]any{"iss": iss.URL, "sub": "s-1", "aud": oidctest.ClientID, "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()})
	if _, err := p.Check(t.Context(), tok, Expect{}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Check, its keys fetched under another issuer's CA = %v, want ErrUnavailable: the verifier must fetch with the CA reloaded", err)
	}
	if iss.Keys.Load() != 0 {
		t.Errorf("the key set was fetched %d times under a CA that does not trust the issuer", iss.Keys.Load())
	}
}

// TestProviderReloadRace reloads a provider while requests read its
// secret and client and tokens its keys; -race holds it.
func TestProviderReloadRace(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	clk := newClock()
	iss.Clock(clk.Now)
	f := newReloadFiles(t, iss, oidctest.Secret, iss.JWKS())
	p := openStatic(t, iss, f, clk)
	now := clk.Now()
	tok := iss.Sign(map[string]any{"iss": iss.URL, "sub": "s-1", "aud": oidctest.ClientID, "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 5 {
				if _, err := p.Check(t.Context(), tok, Expect{}); err != nil {
					t.Errorf("Check during reloads = %v", err)
				}
				// A code the stand-in never issued: refused by the
				// provider, after the secret and client were read.
				if _, err := p.Exchange(t.Context(), "no-such-code", "a-verifier", "https://aries.example.com/auth/callback"); !errors.Is(err, ErrInvalidToken) {
					t.Errorf("Exchange(an unknown code) during reloads = %v, want the provider's refusal", err)
				}
			}
		})
	}
	for range 20 {
		if err := p.Reload(); err != nil {
			t.Errorf("Reload = %v", err)
		}
	}
	wg.Wait()
}
