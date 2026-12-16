package client

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/httpproxy/httpproxytest"
	"github.com/ariesworx/aries/internal/proto"
)

// proxySecrets are what no error may name: the credentials of the
// proxies below, as they are in the URL and decoded.
var proxySecrets = []string{"al@ice", "al%40ice", "pa:55", "pa%3A55", "w0rd", "%0A"}

const proxyUser, proxyPassword, proxyUserinfo = "al@ice", "pa:55\nw0rd", "al%40ice:pa%3A55%0Aw0rd@" //nolint:gosec // a planted stand-in, which the tests check is never printed

func noProxySecrets(t *testing.T, err error) {
	t.Helper()
	s := fmt.Sprintf("%v %+v %#v", err, err, err)
	if pe, ok := errors.AsType[*proto.Error](err); ok {
		s += " " + pe.Message + " " + pe.Fix
	}
	for _, x := range proxySecrets {
		if strings.Contains(s, x) {
			t.Fatalf("the error names %q: %s", x, s)
		}
	}
}

// behindProxy is a checkout whose server, the fake, is named
// example.com, a name only the proxy resolves, with HTTPS_PROXY naming
// the proxy (with userinfo, raw, before its address) and the rest of
// env set too.
func behindProxy(t *testing.T, f *fakeHTTPS, px *httpproxytest.Proxy, userinfo string, env map[string]string) (*Config, func(string) string, ssh.PublicKey) {
	t.Helper()
	cfg, getenv, pub := httpsUser(t, f, false, "")
	return cfg, func(k string) string {
		if k == "HTTPS_PROXY" && px != nil {
			return "http://" + userinfo + px.Addr
		}
		if v, ok := env[k]; ok {
			return v
		}
		return getenv(k)
	}, pub
}

func named(f *fakeHTTPS) { f.name = "example.com" }

// TestDialHTTPSThroughProxy connects through a CONNECT proxy, with and
// without its credentials: the proxy is asked for example.com, which
// only it resolves, and the key proof, bound to aries's own TLS
// session, holds through the tunnel.
func TestDialHTTPSThroughProxy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		user     string
		userinfo string
	}{
		{"no credentials", "", ""},
		{"credentials", proxyUser, proxyUserinfo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeHTTPS(t, named)
			px := httpproxytest.Start(t, httpproxytest.Options{User: tc.user, Password: proxyPassword,
				Hosts: map[string]string{"example.com": f.srv.Listener.Addr().String()}})
			cfg, getenv, pub := behindProxy(t, f, px, tc.userinfo, nil)
			f.known[ssh.FingerprintSHA256(pub)] = "alice"
			c, err := Dial(t.Context(), cfg, dialOpts(getenv))
			if err != nil {
				t.Fatalf("Dial through the proxy = %v", err)
			}
			defer func() { _ = c.Close() }()
			if c.Principal() != "alice" {
				t.Fatalf("principal %q", c.Principal())
			}
			if got := px.Targets(); len(got) != 1 || got[0] != "example.com:"+f.port() {
				t.Fatalf("the proxy was asked for %q", got)
			}
			if err := c.Call(t.Context(), proto.OpReady, proto.LimitArgs{}, nil); err != nil {
				t.Fatalf("a call through the proxy = %v", err)
			}
		})
	}
}

// TestDialHTTPSDirect: a server on loopback is never reached through
// the proxy, nor one NO_PROXY or ARIES_PROXY=off exempts.
func TestDialHTTPSDirect(t *testing.T) {
	t.Parallel()
	for _, env := range []map[string]string{nil, {"NO_PROXY": "127.0.0.1"}, {"ARIES_PROXY": "off"}} {
		t.Run(fmt.Sprint(env), func(t *testing.T) {
			t.Parallel()
			f := newFakeHTTPS(t, nil)
			px := httpproxytest.Start(t, httpproxytest.Options{})
			cfg, getenv, pub := behindProxy(t, f, px, "", env)
			f.known[ssh.FingerprintSHA256(pub)] = "alice"
			c, err := Dial(t.Context(), cfg, dialOpts(getenv))
			if err != nil {
				t.Fatalf("Dial = %v", err)
			}
			_ = c.Close()
			if got := px.Targets(); len(got) != 0 {
				t.Fatalf("the proxy was asked for %q", got)
			}
		})
	}
}

// TestDialHTTPSProxyFailures: how each failure on the way through the
// proxy is reported, which are Unreachable (a write is queued), and
// that no refusal names the proxy's credentials.
func TestDialHTTPSProxyFailures(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	_ = ln.Close()
	inspecting, inspectingPEM := httpproxytest.Certificate(t, "example.com")
	for _, tc := range []struct {
		name        string
		opts        func(f *fakeHTTPS) httpproxytest.Options
		userinfo    string
		proxyAddr   string // in place of the proxy's
		env         map[string]string
		trustProxy  bool
		code        proto.Code
		message     []string
		fix         []string
		unreachable bool
		proofs      int32
	}{
		{name: "credentials wanted", opts: func(*fakeHTTPS) httpproxytest.Options {
			return httpproxytest.Options{User: proxyUser, Password: proxyPassword}
		}, code: proto.CodeUnavailable, message: []string{"wants credentials", "407"}, fix: []string{"HTTPS_PROXY's URL", `add "example.com" to NO_PROXY`, "ARIES_PROXY=off"}},
		{name: "credentials refused", opts: func(*fakeHTTPS) httpproxytest.Options {
			return httpproxytest.Options{User: proxyUser, Password: "other"}
		}, userinfo: proxyUserinfo, code: proto.CodeUnavailable, message: []string{"refused the credentials", "407"}, fix: []string{"HTTPS_PROXY's URL"}},
		{name: "CONNECT refused", opts: func(*fakeHTTPS) httpproxytest.Options {
			return httpproxytest.Options{Refuse: http.StatusForbidden}
		}, userinfo: proxyUserinfo, code: proto.CodeUnavailable, message: []string{"refused CONNECT", "403"}, fix: []string{"allow CONNECT", "NO_PROXY"}},
		{name: "the proxy not reached", proxyAddr: closed, userinfo: proxyUserinfo, code: proto.CodeUnavailable,
			message: []string{"cannot reach the proxy at http://" + closed}, fix: []string{"HTTPS_PROXY", "NO_PROXY"}, unreachable: true},
		{name: "the server not reached by the proxy", opts: func(*fakeHTTPS) httpproxytest.Options {
			return httpproxytest.Options{Hosts: map[string]string{"example.com": closed}}
		}, code: proto.CodeUnavailable, message: []string{"refused CONNECT", "502"}, fix: []string{"retry"}, unreachable: true},
		{name: "a proxy that inspects TLS, not trusted", opts: func(f *fakeHTTPS) httpproxytest.Options {
			return httpproxytest.Options{Hosts: map[string]string{"example.com": f.srv.Listener.Addr().String()},
				Terminate: &tls.Config{Certificates: []tls.Certificate{inspecting}}, Upstream: &tls.Config{RootCAs: f.srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}}
		}, userinfo: proxyUserinfo, code: proto.CodeAuth, message: []string{"certificate", "through the proxy at http://", "appears to terminate TLS"}, fix: []string{"NO_PROXY", "ARIES_PROXY=off", "without inspecting"}},
		{name: "a proxy that inspects TLS, trusted", opts: func(f *fakeHTTPS) httpproxytest.Options {
			return httpproxytest.Options{Hosts: map[string]string{"example.com": f.srv.Listener.Addr().String()},
				Terminate: &tls.Config{Certificates: []tls.Certificate{inspecting}}, Upstream: &tls.Config{RootCAs: f.srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}}
		}, userinfo: proxyUserinfo, trustProxy: true, code: proto.CodeAuth, message: []string{"key proof", "through the proxy at http://", "appears to terminate TLS"}, fix: []string{`add "example.com" to NO_PROXY`, "ARIES_PROXY=off", `pass "example.com" through`, "never"}, proofs: 1},
		{name: "an answer that is not HTTP", proxyAddr: "garbage", userinfo: proxyUserinfo, code: proto.CodeUnavailable,
			message: []string{"is not an HTTP proxy", "http://127.0.0.1:"}, fix: []string{"names an HTTP proxy", `"example.com"`, "NO_PROXY"}},
		{name: "ARIES_PROXY misspelled", env: map[string]string{"ARIES_PROXY": "of"}, code: proto.CodeInvalid, message: []string{`it is "of"`}, fix: []string{"set ARIES_PROXY to off"}},
		{name: "a SOCKS proxy", proxyAddr: "socks", code: proto.CodeInvalid, message: []string{`scheme "socks5"`}, fix: []string{"http://", "NO_PROXY"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeHTTPS(t, named)
			opts := httpproxytest.Options{Hosts: map[string]string{"example.com": f.srv.Listener.Addr().String()}}
			if tc.opts != nil {
				opts = tc.opts(f)
			}
			px := httpproxytest.Start(t, opts)
			cfg, getenv, pub := behindProxy(t, f, px, tc.userinfo, tc.env)
			switch tc.proxyAddr {
			case "":
			case "garbage":
				// A port that is not an HTTP proxy: it answers in SSH.
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = ln.Close() })
				go func() {
					for {
						c, err := ln.Accept()
						if err != nil {
							return
						}
						go func() {
							defer func() { _ = c.Close() }()
							_, _ = c.Read(make([]byte, 4096)) // the CONNECT
							_, _ = c.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
							_, _ = io.Copy(io.Discard, c)
						}()
					}
				}()
				inner := getenv
				getenv = func(k string) string {
					if k == "HTTPS_PROXY" {
						return "http://" + tc.userinfo + ln.Addr().String()
					}
					return inner(k)
				}
			case "socks":
				inner := getenv
				getenv = func(k string) string {
					if k == "HTTPS_PROXY" {
						return "socks5://" + proxyUserinfo + "127.0.0.1:1080"
					}
					return inner(k)
				}
			default:
				inner := getenv
				getenv = func(k string) string {
					if k == "HTTPS_PROXY" {
						return "http://" + tc.userinfo + tc.proxyAddr
					}
					return inner(k)
				}
			}
			if tc.trustProxy {
				cfg.Server.CA = f.caPEM() + inspectingPEM
			}
			f.known[ssh.FingerprintSHA256(pub)] = "alice"
			c, err := Dial(t.Context(), cfg, dialOpts(getenv))
			if err == nil {
				_ = c.Close()
				t.Fatal("Dial succeeded")
			}
			noProxySecrets(t, err)
			pe, ok := errors.AsType[*proto.Error](err)
			if !ok || pe.Code != tc.code {
				t.Fatalf("Dial = %v; want %s", err, tc.code)
			}
			for _, m := range tc.message {
				if !strings.Contains(pe.Message, m) {
					t.Errorf("message %q does not name %q", pe.Message, m)
				}
			}
			for _, m := range tc.fix {
				if !strings.Contains(pe.Fix, m) {
					t.Errorf("fix %q does not name %q", pe.Fix, m)
				}
			}
			if Unreachable(err) != tc.unreachable {
				t.Errorf("Unreachable = %v, want %v", Unreachable(err), tc.unreachable)
			}
			if got := f.proofs.Load(); got != tc.proofs {
				t.Errorf("the server was sent %d proofs, want %d: no proof bound to nothing follows a refusal", got, tc.proofs)
			}
		})
	}
}

// TestFetchServerInfoThroughProxy: aries login's requests take the
// same route as the WebSocket.
func TestFetchServerInfoThroughProxy(t *testing.T) {
	t.Parallel()
	f := newFakeHTTPS(t, func(f *fakeHTTPS) {
		f.name = "example.com"
		f.answer = func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(ServerInfo{Version: "v1.0.0", Transports: []string{"https"}})
		}
	})
	px := httpproxytest.Start(t, httpproxytest.Options{User: proxyUser, Password: proxyPassword,
		Hosts: map[string]string{"example.com": f.srv.Listener.Addr().String()}})
	cfg, getenv, _ := behindProxy(t, f, px, proxyUserinfo, nil)
	cfg.Getenv = getenv
	info, err := FetchServerInfo(t.Context(), cfg)
	if err != nil {
		t.Fatalf("FetchServerInfo through the proxy = %v", err)
	}
	if info.Version != "v1.0.0" {
		t.Fatalf("info = %+v", info)
	}
	if got := px.Targets(); len(got) != 1 || got[0] != "example.com:"+f.port() {
		t.Fatalf("the proxy was asked for %q", got)
	}

	refusing := httpproxytest.Start(t, httpproxytest.Options{User: proxyUser, Password: "other"})
	cfg2, getenv2, _ := behindProxy(t, f, refusing, proxyUserinfo, nil)
	cfg2.Getenv = getenv2
	_, err = FetchServerInfo(t.Context(), cfg2)
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok || !strings.Contains(pe.Message, "refused the credentials") || !strings.Contains(pe.Fix, "NO_PROXY") {
		t.Fatalf("FetchServerInfo through a proxy that refuses = %v", err)
	}
	noProxySecrets(t, err)
}
