package client

import (
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/dpop"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext/quotetest"
)

// fakeAS is a stand-in for the server's authorization endpoints: it
// signs whoever comes in at once, and checks what the token endpoint is
// sent as the server does.
type fakeAS struct {
	srv *httptest.Server
	url string

	mu      sync.Mutex
	codes   map[string]string // code → challenge
	proofs  int
	revoked []string
	refuse  *proto.Error // set: the token endpoint refuses with it
}

func newFakeAS(t *testing.T) (*fakeAS, *Config) {
	t.Helper()
	f := &fakeAS{codes: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/aries", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "test", "transports": []string{"https"}, "auth": []string{"key", "signin"},
			"providers": []map[string]string{{"name": "corp", "kind": "oidc"}, {"name": "other", "kind": "oidc"}}, "dpop_algs": []string{"ES384"}})
	})
	mux.HandleFunc("GET /oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != "aries-cli" || q.Get("code_challenge_method") != "S256" || q.Get("provider") != "corp" ||
			q.Get("scope") != "cli mcp" || q.Get("resource") != f.url {
			http.Error(w, "bad request "+r.URL.RawQuery, http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.codes["code-1"] = q.Get("code_challenge")
		f.mu.Unlock()
		v := url.Values{"code": {"code-1"}, "state": {q.Get("state")}, "iss": {f.url}}
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+v.Encode(), http.StatusFound) //nolint:gosec // a test's stand-in, redirecting where the test asks
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.refuse != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "access_denied", "error_description": f.refuse.Message,
				"code": string(f.refuse.Code), "fix": f.refuse.Fix})
			return
		}
		proof, err := dpop.Check(r.Header.Get("DPoP"), "POST", []string{f.url + "/oauth/token"}, "", time.Now())
		jkt := proof.JKT
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if err != nil || f.codes[r.PostForm.Get("code")] != base64.RawURLEncoding.EncodeToString(sum[:]) || r.PostForm.Get("machine") != "laptop" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": "no"})
			return
		}
		f.proofs++
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-" + jkt[:8], "token_type": "DPoP", "expires_in": 86400,
			"expires_at": "2026-10-17T12:00:00Z", "scope": "cli mcp", "principal": "alice", "provider": "corp", "grant": "g-1"})
	})
	mux.HandleFunc("POST /oauth/revoke", func(_ http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm.Get("token"))
		f.mu.Unlock()
	})
	f.srv = httptest.NewUnstartedServer(mux)
	f.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)
	f.url = f.srv.URL
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw}))
	cfg := &Config{Project: "00000000-0000-4000-8000-000000000001"}
	cfg.Server.URL, cfg.Server.CA = f.url, ca
	return f, cfg
}

// follow opens u as a browser would, following redirects until one
// leads to the loopback redirect, which it returns unopened.
func follow(t *testing.T, f *fakeAS, u, redirect string) string {
	t.Helper()
	c := f.srv.Client()
	c.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if strings.HasPrefix(req.URL.String(), redirect) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.Header.Get("Location")
}

func TestLogin(t *testing.T) {
	t.Parallel()
	f, cfg := newFakeAS(t)
	info, err := FetchServerInfo(t.Context(), cfg)
	if err != nil {
		t.Fatalf("FetchServerInfo = %v", err)
	}
	if len(info.Providers) != 2 || info.Providers[0].Name != "corp" {
		t.Fatalf("FetchServerInfo = %+v, want two providers, corp first", info)
	}
	const redirect = "http://127.0.0.1:53682/callback"
	l, err := StartLogin(cfg, info, "corp", redirect)
	if err != nil {
		t.Fatalf("StartLogin = %v", err)
	}
	// The stand-in lists ES384 first, so the sign-in's key is P-384.
	if l.key == nil || l.key.Curve != elliptic.P384() {
		t.Errorf("StartLogin's key = %v, want P-384 for a server that lists ES384", l.key)
	}
	if strings.Contains(l.URL, l.verifier) || !strings.HasPrefix(l.URL, f.url+"/oauth/authorize?") {
		t.Fatalf("StartLogin's URL = %s, want the server's authorization endpoint, never the verifier", l.URL)
	}
	back := follow(t, f, l.URL, redirect)
	s, err := l.Finish(t.Context(), back, "laptop", "loopback")
	if err != nil {
		t.Fatalf("Finish = %v", err)
	}
	if !strings.HasPrefix(s.Token, "tok-") || s.Principal != "alice" || s.Provider != "corp" || s.Grant != "g-1" ||
		s.Server != cfg.Server.URL || s.Key == nil || s.ExpiresAt.Format(time.RFC3339) != "2026-10-17T12:00:00Z" {
		t.Errorf("Finish = %+v, want alice's sign-in for the day, with its key", s)
	}
	if want := "tok-" + dpop.Thumbprint(&s.Key.PublicKey)[:8]; s.Token != want {
		t.Errorf("the token is bound to %s, want the sign-in's own key", s.Token)
	}
	if err := Logout(t.Context(), cfg, s); err != nil {
		t.Errorf("Logout = %v", err)
	}
	if len(f.revoked) != 1 || f.revoked[0] != s.Token {
		t.Errorf("Logout revoked %d tokens, want the sign-in's", len(f.revoked))
	}
}

// es384 is what a server of this release says of its DPoP algorithms.
var es384 = &ServerInfo{DPoPAlgs: []string{"ES384"}}

// TestLoginKeyByAlgs: the sign-in's DPoP key follows the server's
// dpop_algs: P-384 where it lists ES384; P-256 where it lists ES256
// alone or nothing (a server older than ES384, whose sign-in still
// completes) only under crypto: legacy_signing: allow, and otherwise
// refused with a fix (docs/design/pqc.md §5.4, P3 R2); algorithms this
// aries does not know passed over, and a list with neither refused
// before the browser is sent anywhere.
func TestLoginKeyByAlgs(t *testing.T) {
	t.Parallel()
	f, cfg := newFakeAS(t)
	for _, info := range []*ServerInfo{nil, {}, {DPoPAlgs: []string{"ES256"}}, {DPoPAlgs: []string{"ML-DSA-65", "ES256"}}} {
		_, err := StartLogin(cfg, info, "corp", "http://127.0.0.1:53682/callback")
		var perr *proto.Error
		if !errors.As(err, &perr) || perr.Code != proto.CodeVersion || !strings.Contains(perr.Message, "ES256 (P-256) alone") ||
			!strings.Contains(perr.Fix, "crypto: legacy_signing: allow") || !strings.Contains(perr.Fix, proto.LegacySigningRemoval) {
			t.Errorf("StartLogin(%+v), without legacy_signing = %v; want refused version, with a fix naming the setting", info, err)
		}
	}
	cfg.Crypto.LegacySigning = proto.LegacySigningAllow
	const redirect = "http://127.0.0.1:53682/callback"
	for _, tc := range []struct {
		name string
		info *ServerInfo
		want elliptic.Curve
	}{
		{"no server info", nil, elliptic.P256()},
		{"an older server, with no dpop_algs", &ServerInfo{}, elliptic.P256()},
		{"ES256 alone", &ServerInfo{DPoPAlgs: []string{"ES256"}}, elliptic.P256()},
		{"ES384 and ES256", &ServerInfo{DPoPAlgs: []string{"ES384", "ES256"}}, elliptic.P384()},
		{"an unknown one first", &ServerInfo{DPoPAlgs: []string{"ML-DSA-65", "ES384", "ES256"}}, elliptic.P384()},
		{"an unknown one beside ES256", &ServerInfo{DPoPAlgs: []string{"ML-DSA-65", "ES256"}}, elliptic.P256()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Serial: the stand-in issues one code, code-1, which each
			// sign-in spends in turn.
			l, err := StartLogin(cfg, tc.info, "corp", redirect)
			if err != nil || l.key.Curve != tc.want {
				t.Fatalf("StartLogin = %v; want a %s key", err, tc.want.Params().Name)
			}
			if tc.want == elliptic.P256() {
				s, err := l.Finish(t.Context(), follow(t, f, l.URL, redirect), "laptop", "loopback")
				if err != nil || s.Key.Curve != elliptic.P256() {
					t.Errorf("Finish = %v, %v; want the sign-in, with its P-256 key", s, err)
				}
			}
		})
	}
	_, err := StartLogin(cfg, &ServerInfo{DPoPAlgs: []string{"ML-DSA-65", "EdDSA"}}, "corp", redirect)
	var perr *proto.Error
	if !errors.As(err, &perr) || perr.Code != proto.CodeVersion || !strings.Contains(perr.Fix, "upgrade") || !strings.Contains(perr.Message, "ES384 or ES256") {
		t.Errorf("StartLogin(a server that takes neither ES384 nor ES256) = %v, want refused version, with a fix to upgrade", err)
	}
}

func TestLoginFinishRefuses(t *testing.T) {
	t.Parallel()
	f, cfg := newFakeAS(t)
	const redirect = "http://127.0.0.1:53682/callback"
	l, err := StartLogin(cfg, es384, "corp", redirect)
	if err != nil {
		t.Fatal(err)
	}
	back := follow(t, f, l.URL, redirect)
	u, _ := url.Parse(back)
	with := func(k, v string) string {
		q := u.Query()
		if v == "" {
			q.Del(k)
		} else {
			q.Set(k, v)
		}
		c := *u
		c.RawQuery = q.Encode()
		return c.String()
	}
	for _, tc := range []struct{ name, address, want string }{
		{"another sign-in's address", with("state", "not-this-one"), "another sign-in"},
		{"no state", with("state", ""), "another sign-in"},
		{"another server's", with("iss", "https://evil.example.com"), "evil.example.com"},
		{"no iss", with("iss", ""), "names no server"},
		{"no code", with("code", ""), "no code"},
		{"another address", strings.Replace(back, "53682", "1", 1), "53682"},
		{"not an address", "%zz", "address"},
		{"the provider refused", with("error", "access_denied") + "&error_description=" + url.QueryEscape("no invitation for you"), "no invitation for you"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := l.Finish(t.Context(), tc.address, "laptop", "url")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Finish(%s) = %v, want a refusal naming %q", tc.name, err, tc.want)
			}
		})
	}
}

// The refusal a sign-in's address carries, its error and its
// error_description, is text anyone who sends the browser there writes:
// aries names it only within quotes.
func TestLoginCallbackQuotesRefusal(t *testing.T) {
	t.Parallel()
	f, cfg := newFakeAS(t)
	const redirect = "http://127.0.0.1:53682/callback"
	l, err := StartLogin(cfg, es384, "corp", redirect)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(follow(t, f, l.URL, redirect))
	for i, p := range quotetest.Payloads {
		for _, field := range []string{"error", "error_description"} {
			t.Run(field+"/"+strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				q := u.Query()
				q.Set("error", "access_denied")
				q.Set(field, p)
				c := *u
				c.RawQuery = q.Encode()
				_, err := l.Finish(t.Context(), c.String(), "laptop", "url")
				pe, ok := errors.AsType[*proto.Error](err)
				if !ok || !strings.Contains(pe.Message, "evil.example.com") {
					t.Fatalf("Finish with %s %q = %v, want a refusal naming it", field, p, err)
				}
				for _, problem := range quotetest.Problems(pe.Message, false, p) {
					t.Errorf("Finish's refusal = %q %s", pe.Message, problem)
				}
			})
		}
	}
}

// TestLoginRefusalCarriesFix: the server's refusal at the token
// endpoint, an uninvited person's say, reaches aries as the protocol's
// refusal, with its code and fix.
func TestLoginRefusalCarriesFix(t *testing.T) {
	t.Parallel()
	f, cfg := newFakeAS(t)
	f.refuse = proto.Errf(proto.CodeForbidden, "ask an admin of your project to invite this address", "no invitation for this address at corp")
	const redirect = "http://127.0.0.1:53682/callback"
	l, err := StartLogin(cfg, es384, "corp", redirect)
	if err != nil {
		t.Fatal(err)
	}
	_, err = l.Finish(t.Context(), follow(t, f, l.URL, redirect), "laptop", "loopback")
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok || pe.Code != proto.CodeForbidden || pe.Fix != f.refuse.Fix || pe.Message != f.refuse.Message {
		t.Errorf("Finish(refused) = %v, want %v", err, f.refuse)
	}
}
