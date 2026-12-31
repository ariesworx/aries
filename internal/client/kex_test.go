package client

// Which SSH key exchanges the client offers (docs/design/pqc.md §5.1).

import (
	"errors"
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
