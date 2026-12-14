package client

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext/quotetest"
)

// aJWT reads as a compact JWT, which is all aries checks.
const aJWT = "eyJhbGciOiJFUzI1NiJ9.eyJpc3MiOiJ4In0.c2ln"

func envOf(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func TestPlatformTokenGitHub(t *testing.T) {
	t.Parallel()
	var got *http.Request
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		_ = json.NewEncoder(w).Encode(map[string]string{"value": aJWT})
	}))
	t.Cleanup(srv.Close)
	env := WorkloadEnv{Client: srv.Client(), Getenv: envOf(map[string]string{
		"ACTIONS_ID_TOKEN_REQUEST_URL": srv.URL + "/token?api-version=2.0", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "runtime-token"})}
	tok, err := PlatformToken(t.Context(), WorkloadGitHubActions, "https://aries.example.com/n/jkt", env)
	if err != nil || tok != aJWT {
		t.Fatalf("PlatformToken(github-actions) = %q, %v", tok, err)
	}
	if got.URL.Query().Get("audience") != "https://aries.example.com/n/jkt" || got.URL.Query().Get("api-version") != "2.0" ||
		got.Header.Get("Authorization") != "bearer runtime-token" {
		t.Errorf("the request = %s %v, want the audience added to the URL's query, and the runtime's token as a bearer", got.URL, got.Header)
	}

	// No id-token permission: the variables are missing.
	_, err = PlatformToken(t.Context(), WorkloadGitHubActions, "x", WorkloadEnv{Getenv: envOf(nil)})
	if pe, ok := err.(*proto.Error); !ok || pe.Code != proto.CodeInvalid || !strings.Contains(pe.Fix, "id-token: write") {
		t.Errorf("PlatformToken(no permission) = %v, want a fix naming id-token: write", err)
	}
	// Plain http to another machine is refused.
	insecure := map[string]string{"ACTIONS_ID_TOKEN_REQUEST_URL": "http://token.example.com/x", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "t"} //nolint:gosec // a test's stand-in, no credential
	_, err = PlatformToken(t.Context(), WorkloadGitHubActions, "x", WorkloadEnv{Getenv: envOf(insecure)})
	if err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("PlatformToken(http) = %v, want refused", err)
	}
}

func TestPlatformTokenGoogle(t *testing.T) {
	t.Parallel()
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		_, _ = w.Write([]byte(aJWT + "\n"))
	}))
	t.Cleanup(srv.Close)
	env := WorkloadEnv{Getenv: envOf(map[string]string{"GCE_METADATA_HOST": strings.TrimPrefix(srv.URL, "http://")})}
	tok, err := PlatformToken(t.Context(), WorkloadGoogle, "https://aries.example.com/n/jkt", env)
	if err != nil || tok != aJWT {
		t.Fatalf("PlatformToken(google) = %q, %v", tok, err)
	}
	if got.URL.Path != googleIdentityPath || got.URL.Query().Get("audience") != "https://aries.example.com/n/jkt" ||
		got.URL.Query().Get("format") != "full" || got.Header.Get("Metadata-Flavor") != "Google" {
		t.Errorf("the request = %s %v", got.URL, got.Header)
	}
}

func TestPlatformTokenAzure(t *testing.T) {
	t.Parallel()
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": aJWT, "token_type": "Bearer"})
	}))
	t.Cleanup(srv.Close)
	env := WorkloadEnv{Getenv: envOf(map[string]string{"IDENTITY_ENDPOINT": srv.URL + "/msi/token", "IDENTITY_HEADER": "app-service-secret"})}
	tok, err := PlatformToken(t.Context(), WorkloadAzure, "api://aries.example.com", env)
	if err != nil || tok != aJWT {
		t.Fatalf("PlatformToken(azure) = %q, %v", tok, err)
	}
	if got.URL.Query().Get("resource") != "api://aries.example.com" || got.Header.Get("X-IDENTITY-HEADER") != "app-service-secret" {
		t.Errorf("the request = %s %v", got.URL, got.Header)
	}
}

// TestPlatformTokenEnv: gitlab's and oidc's tokens are the job's own,
// which the pipeline puts in ARIES_WORKLOAD_TOKEN; aries reads it there,
// and refuses it missing or not a JWT, never quoting it.
func TestPlatformTokenEnv(t *testing.T) {
	t.Parallel()
	const aud = "https://aries.example.com"
	jwt := func(aud any) string {
		b, _ := json.Marshal(map[string]any{"iss": "https://gitlab.example.com", "aud": aud})
		return "eyJhbGciOiJFUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(b) + ".c2ln"
	}
	for _, kind := range []string{WorkloadGitLab, WorkloadOIDC} {
		for _, a := range []any{aud, []string{aud}} {
			want := jwt(a)
			tok, err := PlatformToken(t.Context(), kind, aud, WorkloadEnv{Getenv: envOf(map[string]string{WorkloadTokenEnv: " " + want + "\n"})})
			if err != nil || tok != want {
				t.Errorf("PlatformToken(%s, aud %v) = %q, %v", kind, a, tok, err)
			}
		}
		// A token for another audience is refused before it is sent: the
		// server named by server.url is not the one the pipeline asked
		// for.
		for _, a := range []any{"https://other.example.com", []string{"https://other.example.com"}, nil} {
			_, err := PlatformToken(t.Context(), kind, aud, WorkloadEnv{Getenv: envOf(map[string]string{WorkloadTokenEnv: jwt(a)})})
			if pe, ok := err.(*proto.Error); !ok || pe.Code != proto.CodeInvalid || !strings.Contains(pe.Message, aud) ||
				strings.Contains(pe.Message, "eyJ") || strings.Contains(pe.Fix, "eyJ") {
				t.Errorf("PlatformToken(%s, aud %v) = %v, want invalid naming the audience wanted, never quoting the token", kind, a, err)
			}
		}
		// A token that cannot be read is told apart from one for another
		// audience.
		hs := "eyJhbGciOiJIUzI1NiJ9." + strings.Split(jwt(aud), ".")[1] + ".c2ln"
		if _, err := PlatformToken(t.Context(), kind, aud, WorkloadEnv{Getenv: envOf(map[string]string{WorkloadTokenEnv: hs})}); err == nil ||
			!strings.Contains(err.Error(), "cannot be read") || strings.Contains(err.Error(), "audience") {
			t.Errorf("PlatformToken(%s, an HS256 token) = %v, want refused as unreadable, not for its audience", kind, err)
		}
		// No audience to match never matches a token with none.
		if _, err := PlatformToken(t.Context(), kind, "", WorkloadEnv{Getenv: envOf(map[string]string{WorkloadTokenEnv: jwt(nil)})}); err == nil {
			t.Errorf("PlatformToken(%s, no audience either side) = nil, want refused", kind)
		}
		if _, err := PlatformToken(t.Context(), kind, "", WorkloadEnv{Getenv: envOf(map[string]string{WorkloadTokenEnv: jwt("")})}); err == nil {
			t.Errorf("PlatformToken(%s, an empty audience either side) = nil, want refused", kind)
		}
		_, err := PlatformToken(t.Context(), kind, "a", WorkloadEnv{Getenv: envOf(nil)})
		if pe, ok := err.(*proto.Error); !ok || pe.Code != proto.CodeInvalid || !strings.Contains(pe.Fix, WorkloadTokenEnv) {
			t.Errorf("PlatformToken(%s, none) = %v, want invalid with a fix naming %s", kind, err, WorkloadTokenEnv)
		}
		_, err = PlatformToken(t.Context(), kind, "a", WorkloadEnv{Getenv: envOf(map[string]string{WorkloadTokenEnv: "not-a-secret-token"})})
		if pe, ok := err.(*proto.Error); !ok || pe.Code != proto.CodeInvalid || pe.Fix == "" || strings.Contains(pe.Message, "not-a-secret") {
			t.Errorf("PlatformToken(%s, not a JWT) = %v, want invalid, with a fix, not quoting it", kind, err)
		}
	}
	if !strings.Contains(strings.Join(WorkloadKinds, " "), "gitlab") || !strings.Contains(strings.Join(WorkloadKinds, " "), "oidc") {
		t.Errorf("WorkloadKinds = %v", WorkloadKinds)
	}
	if EnvTokenKind(WorkloadGitHubActions) || !EnvTokenKind(WorkloadGitLab) || !EnvTokenKind(WorkloadOIDC) {
		t.Error("EnvTokenKind is wrong")
	}
}

func TestPlatformTokenRefusals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"a refusal", http.StatusForbidden, `{"value":"x"}`},
		{"not JSON", http.StatusOK, `token`},
		{"not a JWT", http.StatusOK, `{"value":"not a token"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			env := WorkloadEnv{Client: srv.Client(), Getenv: envOf(map[string]string{
				"ACTIONS_ID_TOKEN_REQUEST_URL": srv.URL + "/t?sig=secret", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "t"})}
			_, err := PlatformToken(t.Context(), WorkloadGitHubActions, "a", env)
			if pe, ok := err.(*proto.Error); !ok || pe.Code != proto.CodeUnavailable || pe.Fix == "" || strings.Contains(pe.Message, "secret") {
				t.Errorf("PlatformToken(%s) = %v, want unavailable, with a fix, and no query", tc.name, err)
			}
		})
	}
	if _, err := PlatformToken(t.Context(), "kubernetes", "a", WorkloadEnv{Getenv: envOf(nil)}); err == nil || !strings.Contains(err.Error(), "no workload kind") {
		t.Errorf("PlatformToken(kubernetes) = %v", err)
	}
}

// A platform's status line, its reason phrase among it, is the
// platform's or a proxy's text: the refusal names it only within quotes.
func TestPlatformTokenQuotesStatus(t *testing.T) {
	t.Parallel()
	for i, p := range quotetest.Payloads {
		reason := strings.ReplaceAll(p, "\n", "") // a status line holds no newline
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				c, buf, err := http.NewResponseController(w).Hijack()
				if err != nil {
					return
				}
				defer func() { _ = c.Close() }()
				_, _ = buf.WriteString("HTTP/1.1 403 " + reason + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
				_ = buf.Flush()
			}))
			srv.Config.ErrorLog = log.New(io.Discard, "", 0)
			t.Cleanup(srv.Close)
			env := WorkloadEnv{Client: srv.Client(), Getenv: envOf(map[string]string{
				"ACTIONS_ID_TOKEN_REQUEST_URL": srv.URL + "/t", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "t"})}
			_, err := PlatformToken(t.Context(), WorkloadGitHubActions, "a", env)
			pe, ok := errors.AsType[*proto.Error](err)
			if !ok || !strings.Contains(pe.Message, "evil.example.com") {
				t.Fatalf("PlatformToken(a 403 of reason %q) = %v, want a refusal naming it", reason, err)
			}
			for _, problem := range quotetest.Problems(pe.Message, false, "403 "+reason) {
				t.Errorf("PlatformToken's refusal = %q %s", pe.Message, problem)
			}
		})
	}
}

func TestChooseWorkload(t *testing.T) {
	t.Parallel()
	gha := WorkloadInfo{Name: "github-actions", Kind: WorkloadGitHubActions, Audience: "https://aries.example.com", Bound: true}
	ghes := WorkloadInfo{Name: "ghes", Kind: WorkloadGitHubActions, Audience: "https://aries.example.com", Bound: true}
	az := WorkloadInfo{Name: "azure", Kind: WorkloadAzure, Audience: "api://aries.example.com"}
	for _, tc := range []struct {
		name     string
		have     []WorkloadInfo
		kind     string
		provider string
		want     string // a provider's name, or what the refusal names
		ok       bool
	}{
		{"the one of its kind", []WorkloadInfo{gha, az}, WorkloadAzure, "", "azure", true},
		{"named", []WorkloadInfo{gha, ghes}, WorkloadGitHubActions, "ghes", "ghes", true},
		{"two of a kind", []WorkloadInfo{gha, ghes}, WorkloadGitHubActions, "", "--provider", false},
		{"none of the kind", []WorkloadInfo{gha}, WorkloadGoogle, "", `"github-actions" ("github-actions")`, false},
		{"none at all", nil, WorkloadGoogle, "", "workload: providers", false},
	} {
		w, err := chooseWorkload(&ServerInfo{Workloads: tc.have}, tc.kind, tc.provider)
		if tc.ok && (err != nil || w.Name != tc.want) || !tc.ok && (err == nil || !strings.Contains(err.Error()+err.(*proto.Error).Fix, tc.want)) {
			t.Errorf("chooseWorkload(%s) = %+v, %v; want %q", tc.name, w, err, tc.want)
		}
	}
}
