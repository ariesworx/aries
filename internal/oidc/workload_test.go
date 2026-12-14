package oidc

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/oidc/oidctest"
)

const (
	serverAudience = "https://aries.example.com"
	jobKey         = "thumbprint-of-the-jobs-key-0000000000000000"
)

// keyFile writes iss's key set to a file, as an operator would copy it.
func keyFile(t *testing.T, iss *oidctest.Issuer) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "jwks.json")
	if err := os.WriteFile(p, iss.JWKS(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// workloadToken is a token of iss for aud, issued at now, with claims.
func workloadToken(iss *oidctest.Issuer, aud string, now time.Time, claims map[string]any) string {
	c := map[string]any{"iss": iss.URL, "aud": aud, "sub": "repo:example/app:ref:refs/heads/main", "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"jti": "00000000-0000-4000-8000-000000000001"}
	maps.Copy(c, claims)
	return iss.Sign(c)
}

func TestOpenWorkload(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	file := keyFile(t, iss)
	for _, tc := range []struct {
		name string
		s    WorkloadSettings
		want string // in the refusal; "" for none
	}{
		{"github-actions", WorkloadSettings{Name: "github-actions", Kind: KindGitHubActions, Issuer: iss.URL}, ""},
		{"azure", WorkloadSettings{Name: "azure", Kind: KindAzure, Issuer: iss.URL, Audience: "api://aries.example.com"}, ""},
		{"a key set file", WorkloadSettings{Name: "gcp", Kind: KindGoogle, Issuer: iss.URL, Discovery: DiscoveryStatic, JWKSFile: file}, ""},
		{"gitlab", WorkloadSettings{Name: "gitlab", Kind: KindGitLab, Issuer: iss.URL}, ""},
		{"gitlab with an audience", WorkloadSettings{Name: "gitlab", Kind: KindGitLab, Issuer: iss.URL, Audience: "aries"}, ""},
		{"oidc", WorkloadSettings{Name: "circleci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Required: []string{"oidc.circleci.com/org-id", "oidc.circleci.com/project-id"},
			Launch: []string{"oidc.circleci.com/vcs-ref"}}, ""},
		{"oidc nested", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Audience: "0000-org", Required: []string{"sub", "org.id"}}, ""},
		{"oidc pins nothing", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL}, "required is required"},
		{"oidc pins sub alone", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Required: []string{"sub"}}, "sub alone"},
		{"oidc pins the audience", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Required: []string{"project_id", "aud"}}, `"aud" is checked by the verifier`},
		{"oidc pins a time", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Required: []string{"project_id", "iat"}}, `"iat" is checked by the verifier`},
		{"oidc pins a claim twice", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Required: []string{"project_id", "project_id"}}, "twice"},
		{"oidc a claim's name", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Required: []string{"project id"}}, "not a claim's name"},
		{"oidc a launch claim's name", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Required: []string{"project_id"}, Launch: []string{""}}, "not a claim's name"},
		{"oidc pins too many", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Required: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}}, "at most 8"},
		{"oidc launches too many", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Required: []string{"a"},
			Launch: strings.Split("a b c d e f g h i j k l m n o p q", " ")}, "at most 16"},
		{"gitlab with required", WorkloadSettings{Name: "gitlab", Kind: KindGitLab, Issuer: iss.URL, Required: []string{"project_id"}}, "fixed for gitlab"},
		{"github-actions with launch", WorkloadSettings{Name: "gha", Kind: KindGitHubActions, Issuer: iss.URL, Launch: []string{"run_id"}}, "fixed for github-actions"},
		{"a name", WorkloadSettings{Name: "GitHub", Kind: KindGitHubActions, Issuer: iss.URL}, "lowercase letter"},
		{"a kind", WorkloadSettings{Name: "k8s", Kind: "kubernetes", Issuer: iss.URL}, "azure, github-actions, gitlab, google, oidc"},
		{"no issuer", WorkloadSettings{Name: "gha", Kind: KindGitHubActions}, "issuer is required"},
		{"plain http", WorkloadSettings{Name: "gha", Kind: KindGitHubActions, Issuer: "http://issuer.example.com"}, "not https"},
		{"an audience of its own", WorkloadSettings{Name: "gha", Kind: KindGitHubActions, Issuer: iss.URL, Audience: "x"}, "bound to its key"},
		{"azure without an audience", WorkloadSettings{Name: "azure", Kind: KindAzure, Issuer: iss.URL}, "Application ID URI"},
		{"static with no keys", WorkloadSettings{Name: "gha", Kind: KindGitHubActions, Issuer: iss.URL, Discovery: DiscoveryStatic}, "one of them"},
		{"fetch with a key file", WorkloadSettings{Name: "gha", Kind: KindGitHubActions, Issuer: iss.URL, JWKSFile: file}, "discovery: static"},
		{"a discovery", WorkloadSettings{Name: "gha", Kind: KindGitHubActions, Issuer: iss.URL, Discovery: "maybe"}, "not fetch or static"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := OpenWorkload(tc.s, serverAudience, options(newClock()))
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("OpenWorkload(%s) = %v, want %q", tc.name, err, tc.want)
			}
		})
	}
}

func TestWorkloadVerify(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	clk := newClock()
	o := options(clk)
	o.MaxAge = 2 * time.Minute
	gha, err := OpenWorkload(WorkloadSettings{Name: "github-actions", Kind: KindGitHubActions, Issuer: iss.URL, CAFile: iss.CAFile}, serverAudience, o)
	if err != nil {
		t.Fatal(err)
	}
	if !gha.Bound() || gha.Audience() != serverAudience || gha.Kind() != KindGitHubActions || gha.Issuer() != iss.URL {
		t.Errorf("gha = bound %t, audience %q", gha.Bound(), gha.Audience())
	}
	claims := map[string]any{"repository_id": "123456789", "repository_owner_id": "111111111"}
	bound := BoundAudience(serverAudience, jobKey)
	c, err := gha.Verify(t.Context(), workloadToken(iss, bound, clk.Now(), claims), jobKey)
	if err != nil || c.String("repository_id") != "123456789" {
		t.Fatalf("Verify(a token bound to the job's key) = %+v, %v", c, err)
	}
	if n := iss.Discovery.Load(); n != 1 {
		t.Errorf("discovery read %d times, want once", n)
	}
	for _, tc := range []struct {
		name string
		tok  string
		jkt  string
	}{
		{"the audience unbound", workloadToken(iss, serverAudience, clk.Now(), claims), jobKey},
		{"bound to another key", workloadToken(iss, BoundAudience(serverAudience, "another"), clk.Now(), claims), jobKey},
		{"presented with another key", workloadToken(iss, bound, clk.Now(), claims), "another"},
		{"older than two minutes", workloadToken(iss, bound, clk.Now().Add(-3*time.Minute), claims), jobKey},
		{"another issuer", func() string {
			return iss.Sign(map[string]any{"iss": "https://issuer.example.com", "aud": bound, "iat": clk.Now().Unix(), "exp": clk.Now().Add(time.Minute).Unix()})
		}(), jobKey},
	} {
		if _, err := gha.Verify(t.Context(), tc.tok, tc.jkt); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("Verify(%s) = %v, want ErrInvalidToken", tc.name, err)
		}
	}

	// Azure's audience is fixed, and bound to nothing.
	az, err := OpenWorkload(WorkloadSettings{Name: "azure", Kind: KindAzure, Issuer: iss.URL, Audience: "api://aries.example.com",
		Discovery: DiscoveryStatic, JWKSFile: keyFile(t, iss)}, serverAudience, o)
	if err != nil {
		t.Fatal(err)
	}
	if az.Bound() {
		t.Error("azure is bound")
	}
	if _, err := az.Verify(t.Context(), workloadToken(iss, "api://aries.example.com", clk.Now(), nil), jobKey); err != nil {
		t.Errorf("Verify(azure) = %v", err)
	}
	if _, err := az.Verify(t.Context(), workloadToken(iss, serverAudience, clk.Now(), nil), jobKey); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("Verify(azure, the server's audience) = %v, want ErrInvalidToken", err)
	}
	if s := az.Status(); s.Name != "azure" || s.Discovery != DiscoveryStatic || !s.Discovered || s.Keys.Source != SourceFile {
		t.Errorf("Status = %+v", s)
	}
}

// TestWorkloadUnbound: gitlab's and oidc's tokens are bound to no key.
// Their audience is the server's unless the provider names its own, and
// is checked exactly; the claims a rule pins and those of a launch are
// the preset's or the provider's settings.
func TestWorkloadUnbound(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	clk := newClock()
	o := options(clk)
	o.MaxAge = 2 * time.Minute
	gl, err := OpenWorkload(WorkloadSettings{Name: "gitlab", Kind: KindGitLab, Issuer: iss.URL, CAFile: iss.CAFile}, serverAudience, o)
	if err != nil {
		t.Fatal(err)
	}
	if gl.Bound() || gl.Audience() != serverAudience || gl.Kind() != KindGitLab {
		t.Errorf("gitlab = bound %t, audience %q, kind %q", gl.Bound(), gl.Audience(), gl.Kind())
	}
	if want := []string{"namespace_id", "project_id"}; !slices.Equal(gl.Required(), want) {
		t.Errorf("gitlab Required = %v, want %v", gl.Required(), want)
	}
	claims := map[string]any{"namespace_id": "72", "project_id": "1234", "project_path": "example/app", "pipeline_id": "5001",
		"job_id": "9001", "ref": "main", "user_id": "42", "sub": "project_path:example/app:ref_type:branch:ref:main"}
	c, err := gl.Verify(t.Context(), workloadToken(iss, serverAudience, clk.Now(), claims), jobKey)
	if err != nil {
		t.Fatalf("Verify(gitlab) = %v", err)
	}
	flat := FlatClaims(c.All)
	for _, k := range gl.Launch() {
		if flat[k] == "" {
			t.Errorf("gitlab launch claim %s is missing from %v", k, flat)
		}
	}
	for _, tc := range []struct{ name, tok string }{
		{"bound to the job's key", workloadToken(iss, BoundAudience(serverAudience, jobKey), clk.Now(), claims)},
		{"another audience", workloadToken(iss, "https://other.example.com", clk.Now(), claims)},
		{"older than two minutes", workloadToken(iss, serverAudience, clk.Now().Add(-3*time.Minute), claims)},
		// A token for another service too could be spent there as well
		// as here: one bound to no key is for Aries alone.
		{"for another service too", workloadToken(iss, "", clk.Now(), func() map[string]any {
			c := maps.Clone(claims)
			c["aud"] = []any{serverAudience, "https://vault.example.com"}
			return c
		}())},
	} {
		if _, err := gl.Verify(t.Context(), tc.tok, jobKey); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("Verify(gitlab, %s) = %v, want ErrInvalidToken", tc.name, err)
		}
	}

	ci, err := OpenWorkload(WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Issuer: iss.URL, Audience: "0000-org", Discovery: DiscoveryStatic,
		JWKSFile: keyFile(t, iss), Required: []string{"org.id", "project_id"}, Launch: []string{"org.run", "job"}}, serverAudience, o)
	if err != nil {
		t.Fatal(err)
	}
	if ci.Bound() || ci.Audience() != "0000-org" || !slices.Equal(ci.Required(), []string{"org.id", "project_id"}) ||
		!slices.Equal(ci.Launch(), []string{"org.run", "job"}) {
		t.Errorf("oidc = bound %t, audience %q, required %v, launch %v", ci.Bound(), ci.Audience(), ci.Required(), ci.Launch())
	}
	c, err = ci.Verify(t.Context(), workloadToken(iss, "0000-org", clk.Now(), map[string]any{"org": map[string]any{"id": "7", "run": "8"}, "project_id": "9", "job": "1"}), jobKey)
	if err != nil {
		t.Fatalf("Verify(oidc) = %v", err)
	}
	if flat := FlatClaims(c.All); flat["org.id"] != "7" || flat["org.run"] != "8" {
		t.Errorf("FlatClaims(oidc) = %v", flat)
	}
	if _, err := ci.Verify(t.Context(), workloadToken(iss, serverAudience, clk.Now(), nil), jobKey); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("Verify(oidc, the server's audience) = %v, want ErrInvalidToken", err)
	}
	// The provider's lists are its own: changing what is returned
	// changes nothing.
	ci.Required()[0] = "sub"
	if ci.Required()[0] != "org.id" {
		t.Error("Required returns the provider's own slice")
	}
}

// TestWorkloadAudienceLists: a token bound to no key of kind gitlab or
// oidc must name one audience alone, while azure's, bound by its fixed
// audience, and github-actions', bound to the job's key, still take a
// list that holds theirs.
func TestWorkloadAudienceLists(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	clk := newClock()
	o := options(clk)
	o.MaxAge = 2 * time.Minute
	file := keyFile(t, iss)
	const other = "https://vault.example.com"
	for _, tc := range []struct {
		name string
		s    WorkloadSettings
		aud  string // the provider's own, or bound
		ok   bool
	}{
		{"oidc", WorkloadSettings{Name: "ci", Kind: KindWorkloadOIDC, Required: []string{"project_id"}}, serverAudience, false},
		{"gitlab", WorkloadSettings{Name: "gitlab", Kind: KindGitLab}, serverAudience, false},
		{"azure", WorkloadSettings{Name: "azure", Kind: KindAzure, Audience: "api://aries.example.com"}, "api://aries.example.com", true},
		{"github-actions", WorkloadSettings{Name: "gha", Kind: KindGitHubActions}, BoundAudience(serverAudience, jobKey), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.s.Issuer, tc.s.Discovery, tc.s.JWKSFile = iss.URL, DiscoveryStatic, file
			w, err := OpenWorkload(tc.s, serverAudience, o)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Verify(t.Context(), workloadToken(iss, tc.aud, clk.Now(), nil), jobKey); err != nil {
				t.Errorf("Verify(%s, its audience alone) = %v", tc.name, err)
			}
			_, err = w.Verify(t.Context(), workloadToken(iss, "", clk.Now(), map[string]any{"aud": []any{tc.aud, other}}), jobKey)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrInvalidToken) {
				t.Errorf("Verify(%s, a list with another service) = %v, want accepted %t", tc.name, err, tc.ok)
			}
		})
	}
}

// TestWorkloadLandedJob: the token GitHub Actions gives the job that
// reports landed on every push to the default branch (docs/ci.md) comes
// out of Verify with every claim its trust rule pins as the string a
// rule matches exactly, and with the claims that say which run it was.
func TestWorkloadLandedJob(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	clk := newClock()
	o := options(clk)
	o.MaxAge = 2 * time.Minute
	gha, err := OpenWorkload(WorkloadSettings{Name: "github-actions", Kind: KindGitHubActions, Issuer: iss.URL, CAFile: iss.CAFile}, serverAudience, o)
	if err != nil {
		t.Fatal(err)
	}
	const workflow = "example/app/.github/workflows/aries-landed.yml@refs/heads/main"
	pinned := map[string]string{"repository_owner_id": "111111111", "repository_id": "123456789", "ref": "refs/heads/main",
		"event_name": "push", "workflow_ref": workflow}
	claims := map[string]any{"run_id": "9001", "run_attempt": "2", "actor_id": "222222222", "job_workflow_ref": workflow,
		"ref_protected": "true", "run_number": 17.0}
	for k, v := range pinned {
		claims[k] = v
	}
	c, err := gha.Verify(t.Context(), workloadToken(iss, BoundAudience(serverAudience, jobKey), clk.Now(), claims), jobKey)
	if err != nil {
		t.Fatalf("Verify(the landed job's token) = %v", err)
	}
	flat := FlatClaims(c.All)
	for k, v := range pinned {
		if flat[k] != v {
			t.Errorf("claim %s = %q, want %q", k, flat[k], v)
		}
	}
	if _, ok := flat["run_number"]; ok {
		t.Error("a number is a claim a rule could pin; FlatClaims keeps strings alone")
	}
	for _, k := range gha.Launch() {
		if flat[k] == "" {
			t.Errorf("launch claim %s is missing from %v", k, flat)
		}
	}
}

// TestWorkloadUnreachable: an issuer that cannot be read refuses as
// unavailable, and is not asked again within Refetch.
func TestWorkloadUnreachable(t *testing.T) {
	t.Parallel()
	clk := newClock()
	w, err := OpenWorkload(WorkloadSettings{Name: "gha", Kind: KindGitHubActions, Issuer: "https://127.0.0.1:1"}, serverAudience, options(clk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Verify(t.Context(), "a.b.c", jobKey); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Verify(an issuer down) = %v, want ErrUnavailable", err)
	}
	if _, err := w.Verify(t.Context(), "a.b.c", jobKey); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "ago") {
		t.Errorf("Verify(again at once) = %v, want unavailable without asking again", err)
	}
	if s := w.Status(); s.Discovered || s.Err == "" {
		t.Errorf("Status = %+v, want not discovered, with the error", s)
	}
}

func TestWorkloadKinds(t *testing.T) {
	t.Parallel()
	want := map[string][]string{
		KindGitHubActions: {"repository_owner_id", "repository_id"},
		KindGoogle:        {"sub", "email"},
		KindAzure:         {"tid", "oid"},
		KindGitLab:        {"namespace_id", "project_id"},
	}
	if got := WorkloadKinds(); !slices.Equal(got, []string{KindAzure, KindGitHubActions, KindGitLab, KindGoogle, KindWorkloadOIDC}) {
		t.Errorf("WorkloadKinds = %v", got)
	}
	for kind, k := range workloadKinds {
		if kind == KindWorkloadOIDC {
			if k.required != nil || k.launch != nil || k.bound || !k.configured {
				t.Errorf("oidc's preset = %+v, want nothing fixed", k)
			}
			continue
		}
		if k.configured {
			t.Errorf("%s is configured; a preset fixes its claims", kind)
		}
		if !slices.Equal(k.required, want[kind]) {
			t.Errorf("%s requires %v, want %v", kind, k.required, want[kind])
		}
		// Each preset holds to the rules a configured kind is held to.
		if err := checkClaims(k.required, k.launch); err != nil {
			t.Errorf("%s's preset: %v", kind, err)
		}
		if len(k.launch) == 0 {
			t.Errorf("%s has no launch claims", kind)
		}
	}
}

func TestFlatClaims(t *testing.T) {
	t.Parallel()
	got := FlatClaims(map[string]any{
		"repository_id": "123456789",
		"run_number":    7.0,
		"admin":         true,
		"google":        map[string]any{"compute_engine": map[string]any{"project_id": "example-project", "zone": "us-east1-b"}},
		"kubernetes.io": map[string]any{"namespace": "ci", "serviceaccount": map[string]any{"uid": "0000"}},
		"a.b":           "flat",
		"a":             map[string]any{"b": "nested"},
		"deep":          map[string]any{"one": map[string]any{"two": map[string]any{"three": map[string]any{"four": "too deep"}}}},
		"groups":        []any{"x"},
	})
	want := map[string]string{
		"repository_id":                    "123456789",
		"google.compute_engine.project_id": "example-project",
		"google.compute_engine.zone":       "us-east1-b",
		"kubernetes.io.namespace":          "ci",
		"kubernetes.io.serviceaccount.uid": "0000",
	}
	if !maps.Equal(got, want) {
		t.Errorf("FlatClaims = %v, want %v", got, want)
	}
	many := map[string]any{}
	for i := range 300 {
		many[strings.Repeat("c", 1+i%40)+string(rune('a'+i%26))+strings.Repeat("x", i/26)] = "v"
	}
	if n := len(FlatClaims(many)); n > maxFlatClaims {
		t.Errorf("FlatClaims(300 claims) kept %d, over %d", n, maxFlatClaims)
	}
}

func TestPeekIssuer(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	if got, err := PeekIssuer(iss.Sign(map[string]any{"iss": iss.URL})); err != nil || got != iss.URL {
		t.Errorf("PeekIssuer = %q, %v", got, err)
	}
	for _, raw := range []string{"", "a.b.c", iss.Sign(map[string]any{"sub": "x"})} {
		if _, err := PeekIssuer(raw); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("PeekIssuer(%q) = %v, want ErrInvalidToken", raw, err)
		}
	}
}
