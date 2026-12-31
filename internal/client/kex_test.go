package client

// Which SSH key exchanges the client offers (docs/design/pqc.md §5.1).

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/proto"
)

// finiteField are the finite-field Diffie-Hellman exchanges x/crypto
// knows, insecure or not.
var finiteField = []string{
	ssh.InsecureKeyExchangeDH1SHA1,
	ssh.InsecureKeyExchangeDH14SHA1,
	ssh.KeyExchangeDH14SHA256,
	ssh.KeyExchangeDH16SHA512,
	ssh.InsecureKeyExchangeDHGEXSHA1,
	ssh.KeyExchangeDHGEXSHA256,
}

func TestKeyExchanges(t *testing.T) {
	t.Parallel()
	want := []string{
		"mlkem768x25519-sha256",
		"curve25519-sha256",
		"ecdh-sha2-nistp384",
		"ecdh-sha2-nistp521",
		"ecdh-sha2-nistp256",
	}
	if !slices.Equal(keyExchanges, want) {
		t.Fatalf("keyExchanges = %q, want %q", keyExchanges, want)
	}
	for _, k := range keyExchanges {
		if slices.Contains(finiteField, k) || strings.HasPrefix(k, "diffie-hellman") {
			t.Errorf("keyExchanges offers the finite-field exchange %q", k)
		}
		if slices.Contains(ssh.InsecureAlgorithms().KeyExchanges, k) {
			t.Errorf("keyExchanges offers the insecure exchange %q", k)
		}
		if !slices.Contains(ssh.SupportedAlgorithms().KeyExchanges, k) {
			t.Errorf("keyExchanges offers %q, which x/crypto does not support", k)
		}
	}
}

// kexRefusedBy turns only a failed key exchange into its refusal, and its
// fix holds for an sshd before 9.9, which has no mlkem768x25519-sha256.
func TestKexRefused(t *testing.T) {
	t.Parallel()
	kex := &ssh.AlgorithmNegotiationError{What: "key exchange", RequestedAlgorithms: []string{"sntrup761x25519-sha512@openssh.com"}}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"another error", errors.New("EOF"), false},
		{"a failed key exchange, wrapped", fmt.Errorf("ssh: handshake failed: %w", kex), true},
		{"no common host key", fmt.Errorf("ssh: handshake failed: %w", &ssh.AlgorithmNegotiationError{What: "host key"}), false},
		{"no common cipher", &ssh.AlgorithmNegotiationError{What: "client to server cipher"}, false},
	} {
		// The default over SSH keeps P0's list (SSHKeyExchange, PQ-4).
		e := kexRefusedBy("aries.example.com:22", tc.err, (&Config{}).SSHKeyExchange())
		if (e != nil) != tc.want {
			t.Errorf("%s: kexRefusedBy = %v, want a refusal %v", tc.name, e, tc.want)
		}
		if e == nil {
			continue
		}
		pe, ok := errors.AsType[*proto.Error](e)
		if !ok || Unreachable(e) {
			t.Fatalf("%s: kexRefusedBy = %v, want a *proto.Error that is not Unreachable", tc.name, e)
		}
		for _, s := range []string{"KexAlgorithms +curve25519-sha256", "sshd -T", "mlkem768x25519-sha256"} {
			if !strings.Contains(pe.Fix, s) {
				t.Errorf("fix %q does not name %q", pe.Fix, s)
			}
		}
		for _, s := range []string{"offers no key exchange aries offers", "sntrup761x25519-sha512@openssh.com"} {
			if !strings.Contains(pe.Message, s) {
				t.Errorf("message %q does not say %q", pe.Message, s)
			}
		}
	}
}

// A server with no cipher in common is not refused as a key exchange:
// its words are the handshake's own.
func TestNoCommonCipherNotKexRefusal(t *testing.T) {
	t.Parallel()
	_, err := dialOneServer(t, &ssh.ServerConfig{Config: ssh.Config{Ciphers: []string{"aes128-cbc"}}})
	if err == nil {
		t.Fatal("Dial succeeded against a server with no cipher in common")
	}
	if pe, ok := errors.AsType[*proto.Error](err); ok && strings.Contains(pe.Fix, "KexAlgorithms") {
		t.Errorf("Dial: %v, a cipher failure refused as a key exchange's", err)
	}
}

// dialOneServer runs Dial against a server of sc that takes one
// connection, and returns what the server's handshake failed with.
func dialOneServer(t *testing.T, sc *ssh.ServerConfig) (serverErr, err error) {
	t.Helper()
	return dialOneServerWith(t, sc, nil)
}

// dialOneServerWith is dialOneServer with Dial's config and options
// edited by edit, when it is not nil.
func dialOneServerWith(t *testing.T, sc *ssh.ServerConfig, edit func(*Config, *Options)) (serverErr, err error) {
	t.Helper()
	host := newKeyPair(t)
	signer, err := ssh.NewSignerFromKey(host.priv)
	if err != nil {
		t.Fatal(err)
	}
	sc.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }
	sc.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		nc, err := l.Accept()
		if err != nil {
			done <- err
			return
		}
		defer func() { _ = nc.Close() }()
		_, _, _, err = ssh.NewServerConn(nc, sc)
		done <- err
	}()
	cfg := &Config{Project: testProject, Key: "id", Root: t.TempDir()}
	cfg.Server.Host, cfg.Server.Port, cfg.Server.User, cfg.Server.HostKeys = "127.0.0.1", l.Addr().(*net.TCPAddr).Port, "aries", []string{host.fingerprint()}
	newKeyPair(t).write(t, cfg.Root, "id", "", false)
	opts := Options{Timeout: patience, Getenv: noEnv,
		UserHomeDir: func() (string, error) { return cfg.Root, nil }}
	if edit != nil {
		edit(cfg, &opts)
	}
	c, err := Dial(t.Context(), cfg, opts)
	if err == nil {
		_ = c.Close()
	}
	_ = l.Close()
	return <-done, err
}

// TestFiniteFieldOnlyServerRefused dials a server that offers only
// finite-field groups: Dial offers it none, and is refused with a fix
// that names sshd's KexAlgorithms.
func TestFiniteFieldOnlyServerRefused(t *testing.T) {
	t.Parallel()
	host := newKeyPair(t)
	signer, err := ssh.NewSignerFromKey(host.priv)
	if err != nil {
		t.Fatal(err)
	}
	sc := &ssh.ServerConfig{
		Config:            ssh.Config{KeyExchanges: finiteField},
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil },
	}
	sc.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		wg      sync.WaitGroup
		offered []string // what the client offered, as the server saw it
	)
	t.Cleanup(func() { _ = l.Close(); wg.Wait() })
	wg.Go(func() {
		nc, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = nc.Close() }()
		_, _, _, err = ssh.NewServerConn(nc, sc)
		if ne, ok := errors.AsType[*ssh.AlgorithmNegotiationError](err); ok {
			offered = ne.RequestedAlgorithms
		}
	})

	cfg := &Config{Project: testProject, Key: "id", Root: t.TempDir()}
	cfg.Server.Host, cfg.Server.Port, cfg.Server.User, cfg.Server.HostKeys = "127.0.0.1", l.Addr().(*net.TCPAddr).Port, "aries", []string{host.fingerprint()}
	newKeyPair(t).write(t, cfg.Root, "id", "", false)
	c, err := Dial(t.Context(), cfg, Options{Timeout: patience, Getenv: noEnv,
		UserHomeDir: func() (string, error) { return cfg.Root, nil }})
	if err == nil {
		_ = c.Close()
		t.Fatal("Dial succeeded against a server with only finite-field groups")
	}
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok {
		t.Fatalf("Dial: %v, want a *proto.Error", err)
	}
	if !strings.Contains(pe.Fix, "KexAlgorithms") {
		t.Errorf("fix %q does not name KexAlgorithms", pe.Fix)
	}
	if !strings.Contains(pe.Message, "diffie-hellman-group14-sha256") {
		t.Errorf("message %q does not name what the server offered", pe.Message)
	}
	if Unreachable(err) {
		t.Errorf("Unreachable(%v) = true: no later attempt gets past it, so nothing should be queued", err)
	}
	_ = l.Close()
	wg.Wait()
	for _, k := range offered {
		if slices.Contains(finiteField, k) {
			t.Errorf("the client offered %q; it offered %q", k, offered)
		}
	}
	if len(offered) == 0 {
		t.Error("the server saw no offer from the client")
	}
}
