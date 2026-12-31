package relay

import (
	"runtime"
	"strings"
	"testing"
)

// natsBase is base with the NATS adapter and only the url it must have.
const natsBase = base + "adapter: nats\nnats:\n  url: tls://nats.example.com:4222\n"

// The NATS adapter takes the defaults, and reads each secret it names
// once, at start.
func TestParseNATS(t *testing.T) {
	t.Parallel()
	cfg, err := Parse([]byte(natsBase), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	n := cfg.NATS
	if cfg.Adapter != AdapterNATS || n == nil || n.URL != "tls://nats.example.com:4222" || n.SubjectPrefix != DefaultSubjectPrefix || n.JetStream {
		t.Fatalf("adapter %q, nats %+v; want nats with the defaults", cfg.Adapter, n)
	}

	user, pass := secretFile(t, "relay\n", 0o600), secretFile(t, "s3cret\n", 0o600)
	key, cert, ca := secretFile(t, "KEY", 0o600), secretFile(t, "CERT", 0o644), secretFile(t, "CA", 0o644)
	cfg, err = Parse([]byte(base+`adapter: nats
nats:
  url: nats://nats.example.com:4222
  subject_prefix: acme_events-1
  jetstream: true
  username_file: `+user+`
  password_file: `+pass+`
  tls_ca_file: `+ca+`
  tls_cert_file: `+cert+`
  tls_key_file: `+key+`
`), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	n = cfg.NATS
	if !n.JetStream || n.SubjectPrefix != "acme_events-1" || n.user != "relay" || n.password != "s3cret" || n.TLSCAFile != ca {
		t.Errorf("nats %+v: want jetstream, the prefix, and the user and password read", n)
	}

	token := secretFile(t, "t0ken\n", 0o600)
	cfg, err = Parse([]byte(natsBase+"  token_file: "+token+"\n"), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.NATS.token != "t0ken" {
		t.Errorf("token %q, want t0ken", cfg.NATS.token)
	}
	// creds_file and nkey_file sign the server's nonce and send no
	// secret, so plain NATS may carry them.
	plain := base + "adapter: nats\nnats:\n  url: nats://nats.example.com:4222\n"
	for _, k := range []string{"creds_file", "nkey_file"} {
		f := secretFile(t, "-----BEGIN NATS USER JWT-----\nx\n------END NATS USER JWT------\n", 0o600)
		if _, err := Parse([]byte(plain+"  "+k+": "+f+"\n"), t.TempDir()); err != nil {
			t.Errorf("Parse with %s over nats://: %v", k, err)
		}
	}
	// A token over nats:// with a CA of its own is TLS, so it is allowed.
	if _, err := Parse([]byte(plain+"  token_file: "+token+"\n  tls_ca_file: "+ca+"\n"), t.TempDir()); err != nil {
		t.Errorf("Parse with a token over nats:// and tls_ca_file: %v", err)
	}
}

func TestParseRefusesNATS(t *testing.T) {
	t.Parallel()
	secret := secretFile(t, "s3cret\n", 0o600)
	tests := []struct{ name, yaml, want string }{
		{"nats without the adapter", base + "nats:\n  url: nats://nats.example.com:4222\n", "nats: is set and adapter: is stdout"},
		{"adapter without nats", base + "adapter: nats\n", "adapter: nats and nats.url is not set"},
		{"no url", base + "adapter: nats\nnats:\n  jetstream: true\n", "nats.url is not set"},
		{"unknown key", natsBase + "  buffer_size: 10\n", "field buffer_size not found"},
		{"userinfo", base + "adapter: nats\nnats:\n  url: nats://relay:pw@nats.example.com:4222\n", "nats.url holds userinfo"},
		{"scheme", base + "adapter: nats\nnats:\n  url: https://nats.example.com\n", `scheme "https" is not nats or tls`},
		{"no port", base + "adapter: nats\nnats:\n  url: nats.example.com\n", "is not HOST:PORT"},
		{"no host", base + "adapter: nats\nnats:\n  url: nats://\n", "is not HOST:PORT"},
		{"userinfo in a list", base + "adapter: nats\nnats:\n  url: nats://alice:s3cret@a.example.com:4222,nats://b.example.com:4222\n", "nats.url holds userinfo"},
		{"two urls", base + "adapter: nats\nnats:\n  url: nats://a.example.com:4222,nats://b.example.com:4222\n", "one server"},
		{"prefix dot", natsBase + "  subject_prefix: aries.prod\n", "nats.subject_prefix"},
		{"prefix wildcard", natsBase + "  subject_prefix: '>'\n", "nats.subject_prefix"},
		{"prefix long", natsBase + "  subject_prefix: " + strings.Repeat("a", 65) + "\n", "nats.subject_prefix"},
		{"user alone", natsBase + "  username_file: " + secret + "\n", "username_file is set and password_file is not"},
		{"password alone", natsBase + "  password_file: " + secret + "\n", "password_file is set and username_file is not"},
		{"two methods", natsBase + "  token_file: " + secret + "\n  creds_file: " + secret + "\n", "more than one auth method"},
		{"relative creds", natsBase + "  creds_file: relay.creds\n", "nats.creds_file is not an absolute path"},
		{"missing nkey", natsBase + "  nkey_file: /nonexistent/relay.nk\n", "nats.nkey_file cannot be read"},
		{"relative ca", natsBase + "  tls_ca_file: ca.pem\n", "nats.tls_ca_file is not an absolute path"},
		{"half client cert", natsBase + "  tls_cert_file: /etc/aries-relay/nats.crt\n", "tls_cert_file is set and tls_key_file is not"},
		{"half client key", natsBase + "  tls_key_file: " + secret + "\n", "tls_key_file is set and tls_cert_file is not"},
		{"password over plain nats", base + "adapter: nats\nnats:\n  url: nats://nats.example.com:4222\n  username_file: " + secret + "\n  password_file: " + secret + "\n", "a password or token over plain NATS"},
		{"token over a bare host", base + "adapter: nats\nnats:\n  url: nats.example.com:4222\n  token_file: " + secret + "\n", "a password or token over plain NATS"},
		{"token over plain nats with a client cert", base + "adapter: nats\nnats:\n  url: nats://nats.example.com:4222\n  token_file: " + secret + "\n  tls_cert_file: /etc/aries-relay/nats.crt\n  tls_key_file: " + secret + "\n", "a password or token over plain NATS"},
		{"token two lines", natsBase + "  token_file: " + secretFile(t, "a\nb\n", 0o600) + "\n", "control character"},
	}
	if runtime.GOOS != "windows" {
		open := secretFile(t, "s3cret\n", 0o644)
		tests = append(tests,
			struct{ name, yaml, want string }{"token readable", natsBase + "  token_file: " + open + "\n", "which others can read"},
			struct{ name, yaml, want string }{"creds readable", natsBase + "  creds_file: " + open + "\n", "which others can read"},
			struct{ name, yaml, want string }{"tls key readable", natsBase + "  tls_cert_file: " + open + "\n  tls_key_file: " + open + "\n", "which others can read"},
		)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse([]byte(tt.yaml), t.TempDir())
			if err != nil && strings.Contains(err.Error(), "s3cret") {
				t.Errorf("Parse = %q, which quotes a password (rule 2)", err)
			}
			if err == nil {
				t.Fatalf("Parse = nil error, want %q", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "fix: ") {
				t.Errorf("Parse = %q, want %q and a fix", err, tt.want)
			}
		})
	}
}
