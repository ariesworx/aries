package client

import (
	"crypto/tls"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/pqtls"
	"github.com/ariesworx/aries/internal/proto"
)

// server.key_exchange and crypto: profile in .aries.yaml
// (docs/design/pqc.md §5.3): hybrid and nist by default from R2. Over
// SSH, only a hybrid written in the file narrows the exchange; unset,
// SSH keeps P0's list until a release by 31 March 2027 (PQ-4).
func TestParseConfigKeyExchange(t *testing.T) {
	t.Parallel()
	const base = "project: " + testProject + "\nserver:\n  url: https://aries.example.com\n"
	for _, tc := range []struct {
		name, body string
		want, ssh  pqtls.Policy
		err        string
	}{
		{"the default", base, pqtls.Policy{KeyExchange: "hybrid", Profile: "nist"}, pqtls.Policy{KeyExchange: "any", Profile: "nist"}, ""},
		{"hybrid", base + "  key_exchange: hybrid\n", pqtls.Policy{KeyExchange: "hybrid", Profile: "nist"}, pqtls.Policy{KeyExchange: "hybrid", Profile: "nist"}, ""},
		{"any", base + "  key_exchange: any\n", pqtls.Policy{KeyExchange: "any", Profile: "nist"}, pqtls.Policy{KeyExchange: "any", Profile: "nist"}, ""},
		{"cnsa2", base + "crypto:\n  profile: cnsa2\n", pqtls.Policy{KeyExchange: "hybrid", Profile: "cnsa2"}, pqtls.Policy{KeyExchange: "any", Profile: "cnsa2"}, ""},
		{"an unknown value", base + "  key_exchange: pq\n", pqtls.Policy{}, pqtls.Policy{}, `server.key_exchange: "pq"`},
		{"an unknown profile", base + "crypto:\n  profile: fips\n", pqtls.Policy{}, pqtls.Policy{}, `crypto: profile: "fips"`},
	} {
		c, err := ParseConfig([]byte(tc.body))
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: ParseConfig = %v; want an error naming %s", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: ParseConfig = %v", tc.name, err)
		}
		if got := c.KeyExchange(); got != tc.want {
			t.Errorf("%s: KeyExchange() = %+v; want %+v", tc.name, got, tc.want)
		}
		if got := c.SSHKeyExchange(); got != tc.ssh {
			t.Errorf("%s: SSHKeyExchange() = %+v; want %+v", tc.name, got, tc.ssh)
		}
		if len(c.Unknown) != 0 {
			t.Errorf("%s: unknown keys %q", tc.name, c.Unknown)
		}
	}
}

// warnings collects what a Dial warned of.
type warnings struct {
	mu   sync.Mutex
	got  []Warning
	said []string
}

func (w *warnings) warn(wn Warning) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.got = append(w.got, wn)
	w.said = append(w.said, wn.Text)
}

// all is the warnings' texts.
func (w *warnings) all() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.said)
}

// first is the first warning, or the zero Warning.
func (w *warnings) first() Warning {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.got) == 0 {
		return Warning{}
	}
	return w.got[0]
}

// Over HTTPS, a server that negotiates a classical group is refused
// under hybrid, the default from R2, with a fix naming the server's
// key_exchange and the opt-out, never Unreachable, so nothing is queued
// for it; and warned of under any. A server that offers a hybrid is
// neither.
func TestDialHTTPSKeyExchange(t *testing.T) {
	t.Parallel()
	classical := []tls.CurveID{tls.X25519}
	const hybrid, anyKex = "  key_exchange: hybrid\n", "  key_exchange: any\n"
	for _, tc := range []struct {
		name           string
		groups         []tls.CurveID
		extra, profile string
		warns, refused bool
	}{
		{"a hybrid server, the default", nil, "", "", false, false},
		{"a hybrid server, any", nil, anyKex, "", false, false},
		{"a hybrid server, hybrid", nil, hybrid, "", false, false},
		{"a classical server, the default", classical, "", "", false, true},
		{"a classical server, any", classical, anyKex, "", true, false},
		{"a classical server, hybrid", classical, hybrid, "", false, true},
		{"a classical server, cnsa2", classical, hybrid, pqtls.CNSA2, false, true},
		// Go's server takes SecP384r1MLKEM1024 when it is all the client
		// offers.
		{"a hybrid server, cnsa2", nil, hybrid, pqtls.CNSA2, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeHTTPS(t, func(f *fakeHTTPS) { f.groups = tc.groups })
			cfg, getenv, pub := httpsUser(t, f, false, tc.extra)
			cfg.Crypto.Profile = tc.profile
			f.known[ssh.FingerprintSHA256(pub)] = "alice"
			var w warnings
			opts := dialOpts(getenv)
			opts.Warn = w.warn
			c, err := Dial(t.Context(), cfg, opts)
			if tc.refused {
				pe, ok := errors.AsType[*proto.Error](err)
				if !ok || Unreachable(err) {
					t.Fatalf("Dial = %v; want a refusal that is not Unreachable", err)
				}
				for _, s := range []string{"key_exchange", "X25519MLKEM768", "server.key_exchange: any", pqtls.Removal} {
					if !strings.Contains(pe.Fix, s) {
						t.Errorf("fix %q does not name %q", pe.Fix, s)
					}
				}
				if !strings.Contains(pe.Message, "post-quantum") {
					t.Errorf("message %q does not say why", pe.Message)
				}
				if got := strings.Contains(pe.Message, "the default"); got != (tc.extra == "") {
					t.Errorf("message %q names the default %v; want %v", pe.Message, got, tc.extra == "")
				}
				return
			}
			if err != nil {
				t.Fatalf("Dial = %v", err)
			}
			// prime says it every time, whatever stderr showed.
			notices := c.Notices("")
			_ = c.Close()
			if got := slices.ContainsFunc(notices, func(n string) bool { return strings.Contains(n, "not post-quantum") }); got != tc.warns {
				t.Errorf("Notices = %q; want the key exchange's warning %v", notices, tc.warns)
			}
			said := w.all()
			if tc.warns != (len(said) == 1) || len(said) > 1 {
				t.Fatalf("warned %q; want a warning %v", said, tc.warns)
			}
			if tc.warns {
				for _, s := range []string{"X25519", "not post-quantum", "fix:", "server.key_exchange"} {
					if !strings.Contains(said[0], s) {
						t.Errorf("warning %q does not say %q", said[0], s)
					}
				}
				if wn := w.first(); wn.Transport != TransportHTTPS || wn.KeyExchange != "X25519" || wn.Profile != "" || wn.Server != hostOf(cfg.Server.URL) {
					t.Errorf("warning's fields %+v; want https, X25519 and the server", wn)
				}
			}
		})
	}
}

// aries login's requests, and a workload's sign-in, which Sextant and
// aries-relay make, are refused under hybrid by a classical server as
// the WebSocket is: never Unreachable, with the fix naming key_exchange.
func TestLoginRequestsHybridRefused(t *testing.T) {
	t.Parallel()
	f := newFakeHTTPS(t, func(f *fakeHTTPS) { f.groups = []tls.CurveID{tls.X25519} })
	// The default, hybrid from R2, refuses it as hybrid written does.
	cfg, getenv, _ := httpsUser(t, f, false, "")
	cfg.Getenv = getenv
	for _, kex := range []string{"", pqtls.Hybrid} {
		cfg.Server.KeyExchange = kex
		_, err := FetchServerInfo(t.Context(), cfg)
		pe, ok := errors.AsType[*proto.Error](err)
		if !ok || Unreachable(err) {
			t.Fatalf("FetchServerInfo under %q = %v; want a refusal that is not Unreachable", kex, err)
		}
		if !strings.Contains(pe.Fix, "key_exchange") || !strings.Contains(pe.Message, "post-quantum") {
			t.Errorf("FetchServerInfo's refusal under %q %q, fix %q; want it to say why and name key_exchange", kex, pe.Message, pe.Fix)
		}
	}
	cfg.Server.KeyExchange = pqtls.Any
	if _, err := FetchServerInfo(t.Context(), cfg); err != nil && !strings.Contains(err.Error(), "Aries server") {
		t.Errorf("FetchServerInfo under any = %v; want the classical server reached", err)
	}
}

// Under server.key_exchange: hybrid the SSH client offers the hybrid
// alone, and otherwise P0's list, the hybrid first.
func TestSSHKeyExchangesByPolicy(t *testing.T) {
	t.Parallel()
	if got := sshKeyExchanges(pqtls.Policy{KeyExchange: pqtls.Hybrid, Profile: pqtls.NIST}); !slices.Equal(got, []string{ssh.KeyExchangeMLKEM768X25519}) {
		t.Errorf("under hybrid: %q; want mlkem768x25519-sha256 alone", got)
	}
	if got := sshKeyExchanges(pqtls.Policy{KeyExchange: pqtls.Any, Profile: pqtls.NIST}); !slices.Equal(got, keyExchanges) {
		t.Errorf("under any: %q; want %q", got, keyExchanges)
	}
	if got := sshKeyExchanges(pqtls.Policy{KeyExchange: pqtls.Hybrid, Profile: pqtls.CNSA2}); !slices.Equal(got, []string{ssh.KeyExchangeMLKEM768X25519}) {
		t.Errorf("under hybrid and cnsa2: %q; want mlkem768x25519-sha256 alone, x/crypto's one hybrid", got)
	}
}

// server.key_exchange: hybrid written in .aries.yaml offers SSH the
// hybrid alone, so Dial to an sshd that offers curve25519-sha256 alone
// is refused, a setup error that is not Unreachable, with the fix
// naming HTTPS and the opt-out; nothing is warned of.
func TestDialSSHHybridWrittenRefusesClassical(t *testing.T) {
	t.Parallel()
	var w warnings
	_, err := dialOneServerWith(t, &ssh.ServerConfig{Config: ssh.Config{KeyExchanges: []string{ssh.KeyExchangeCurve25519}}},
		func(c *Config, o *Options) { c.Server.KeyExchange = pqtls.Hybrid; o.Warn = w.warn })
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok || Unreachable(err) {
		t.Fatalf("Dial = %v; want a refusal that is not Unreachable", err)
	}
	for _, s := range []string{"server.url", "server.key_exchange: any"} {
		if !strings.Contains(pe.Fix, s) {
			t.Errorf("fix %q does not name %q", pe.Fix, s)
		}
	}
	if !strings.Contains(pe.Message, "server.key_exchange: hybrid offers mlkem768x25519-sha256 alone") {
		t.Errorf("message %q does not say why", pe.Message)
	}
	if said := w.all(); len(said) != 0 {
		t.Errorf("warned %q; want a refusal alone", said)
	}
}

// Under hybrid, an sshd without the hybrid is refused with a fix that
// names HTTPS, sshd's upgrade and the opt-out, not curve25519.
func TestKexRefusedHybrid(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("ssh: handshake failed: %w", &ssh.AlgorithmNegotiationError{What: "key exchange", RequestedAlgorithms: []string{"curve25519-sha256"}})
	e := kexRefusedBy("aries.example.com:22", err, pqtls.Policy{KeyExchange: pqtls.Hybrid, Profile: pqtls.NIST})
	pe, ok := errors.AsType[*proto.Error](e)
	if !ok || Unreachable(e) {
		t.Fatalf("kexRefusedBy = %v; want a refusal that is not Unreachable", e)
	}
	for _, s := range []string{"server.url", "OpenSSH 9.9", "server.key_exchange: any"} {
		if !strings.Contains(pe.Fix, s) {
			t.Errorf("fix %q does not name %q", pe.Fix, s)
		}
	}
	if strings.Contains(pe.Fix, "+curve25519") {
		t.Errorf("fix %q asks for a classical exchange under hybrid", pe.Fix)
	}
}

// Over SSH, a classical exchange is warned of once per Dial with
// server.key_exchange left out, the default, which keeps P0's list
// until R3 (PQ-4), naming HTTPS and the date it is refused.
func TestDialSSHWarnsClassical(t *testing.T) {
	t.Parallel()
	var w warnings
	_, _ = dialOneServerWith(t, &ssh.ServerConfig{Config: ssh.Config{KeyExchanges: []string{ssh.KeyExchangeCurve25519}}}, func(_ *Config, o *Options) { o.Warn = w.warn })
	said := w.all()
	if len(said) != 1 {
		t.Fatalf("warned %q; want one warning", said)
	}
	for _, s := range []string{"curve25519-sha256", "not post-quantum", pqtls.Removal, "server.url", "OpenSSH 9.9"} {
		if !strings.Contains(said[0], s) {
			t.Errorf("warning %q does not say %q", said[0], s)
		}
	}
	if wn := w.first(); wn.Transport != TransportSSH || wn.KeyExchange != ssh.KeyExchangeCurve25519 || wn.Profile != "" {
		t.Errorf("warning's fields %+v; want ssh and curve25519-sha256", wn)
	}
	var none warnings
	_, _ = dialOneServerWith(t, &ssh.ServerConfig{}, func(_ *Config, o *Options) { o.Warn = none.warn })
	if said := none.all(); len(said) != 0 {
		t.Errorf("a hybrid exchange warned %q", said)
	}
	// crypto: profile: cnsa2 cannot apply over SSH, hybrid or not
	// (PQ-0b): the client says so, as the server does.
	var cnsa warnings
	_, _ = dialOneServerWith(t, &ssh.ServerConfig{}, func(c *Config, o *Options) { c.Crypto.Profile = pqtls.CNSA2; o.Warn = cnsa.warn })
	if wn := cnsa.first(); wn.Profile != pqtls.CNSA2 || wn.KeyExchange != ssh.KeyExchangeMLKEM768X25519 || !strings.Contains(wn.Text, "fix: connect over HTTPS") {
		t.Errorf("cnsa2 over SSH warned %+v; want the profile named, with HTTPS as the fix", wn)
	}
}
