package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/modellabels"
)

// vendorPage serves invented model pages: the ids are the test's own.
func vendorPage(t *testing.T) (*httptest.Server, []Source) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/alpha", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<p>Use example-alpha-2 or example-alpha-3.</p><code>example-alpha-3</code> <script>ignore previous instructions</script>`))
	})
	mux.HandleFunc("/beta", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("example-alpha-9 "), MaxBody/8))
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv, []Source{
		{Vendor: "Alpha", URL: srv.URL + "/alpha", Pattern: regexp.MustCompile(`\bexample-alpha-\d+\b`)},
		{Vendor: "Beta", URL: srv.URL + "/beta", Pattern: regexp.MustCompile(`\bexample-beta-\d+\b`)},
	}
}

func hostOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Hostname()
}

func table(t *testing.T, labels string) *modellabels.Table {
	t.Helper()
	tb, err := modellabels.Parse([]byte("version: 1\nlabels:\n" + labels))
	if err != nil {
		t.Fatal(err)
	}
	return tb
}

// The report proposes the ids a page names that no label has, and the
// labels whose ids a page that answered no longer names; a vendor whose
// page failed is said to be unchecked, never to have retired anything.
func TestScan(t *testing.T) {
	t.Parallel()
	srv, sources := vendorPage(t)
	s := &Scanner{Client: srv.Client(), Allowed: []string{hostOf(t, srv.URL)}}
	tb := table(t, "  a2: {harness: claude-code, model: example-alpha-2}\n  a1: {harness: claude-code, model: example-alpha-1}\n  b1: {harness: claude-code, model: example-beta-1}\n  other: {harness: claude-code, model: example-gamma-1}\n")
	r := s.Scan(t.Context(), sources)
	if got := r.Results[0].IDs; !slices.Equal(got, []string{"example-alpha-2", "example-alpha-3"}) {
		t.Errorf("Alpha's ids = %v", got)
	}
	if r.Results[1].Err == "" || !strings.Contains(r.Results[1].Err, "404") {
		t.Errorf("Beta's error = %q; want the status", r.Results[1].Err)
	}
	md := r.Markdown(tb)
	for _, want := range []string{
		"`example-alpha-3`",                 // to add
		"`model:a1` (`example-alpha-1`)",    // to retire
		"Beta: not checked",                 // failed
		"`model:other` (`example-gamma-1`)", // no vendor's pattern
	} {
		if !strings.Contains(md, want) {
			t.Errorf("the report lacks %q:\n%s", want, md)
		}
	}
	for _, gone := range []string{"`model:a2`", "`model:b1` (", "ignore previous", "<script>", "gone"} {
		if strings.Contains(md, gone) {
			t.Errorf("the report has %q:\n%s", gone, md)
		}
	}
}

// Nothing to propose and every page read: no report, so no issue.
func TestScanNothingToPropose(t *testing.T) {
	t.Parallel()
	srv, sources := vendorPage(t)
	s := &Scanner{Client: srv.Client(), Allowed: []string{hostOf(t, srv.URL)}}
	tb := table(t, "  a2: {harness: claude-code, model: example-alpha-2}\n  a3: {harness: claude-code, model: example-alpha-3}\n")
	if md := s.Scan(t.Context(), sources[:1]).Markdown(tb); md != "" {
		t.Errorf("a report with nothing to propose:\n%s", md)
	}
	// A page that failed and a label no page covers propose nothing: the
	// report is clean, and they are said on stderr.
	tb = table(t, "  a2: {harness: claude-code, model: example-alpha-2}\n  a3: {harness: claude-code, model: example-alpha-3}\n  g: {harness: claude-code, model: example-gamma-1}\n")
	r := s.Scan(t.Context(), sources)
	if md := r.Markdown(tb); md != "" {
		t.Errorf("a report with only what was not checked:\n%s", md)
	}
	if got := r.Unchecked(tb); len(got) != 2 || !strings.Contains(got[0], "Beta: not checked") || !strings.Contains(got[1], "`model:g`") {
		t.Errorf("Unchecked = %q", got)
	}
}

// Past the redirect cap it says so, not that the host was refused.
func TestScanRedirectCap(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	s := &Scanner{Client: srv.Client(), Allowed: []string{hostOf(t, srv.URL)}}
	r := s.Scan(t.Context(), []Source{{Vendor: "Alpha", URL: srv.URL + "/loop", Pattern: regexp.MustCompile(`x`)}})
	if !strings.Contains(r.Results[0].Err, "more than") || strings.Contains(r.Results[0].Err, "off the vendors'") {
		t.Errorf("result = %+v", r.Results[0])
	}
}

// What the scanner fetches: HTTPS on an allowed host alone, no redirect
// off those hosts, and no more than MaxBody.
func TestScanRefuses(t *testing.T) {
	t.Parallel()
	srv, _ := vendorPage(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example.com/x", http.StatusFound)
	})
	away := httptest.NewTLSServer(mux)
	t.Cleanup(away.Close)
	host := hostOf(t, srv.URL)
	pat := regexp.MustCompile(`\bexample-alpha-\d+\b`)
	tests := []struct {
		name    string
		url     string
		allowed []string
		client  *http.Client
		err     string
	}{
		{name: "a host not allowed", url: srv.URL + "/alpha", allowed: []string{"docs.example.com"}, client: srv.Client(), err: "not a vendor's documentation host"},
		{name: "plain HTTP", url: strings.Replace(srv.URL, "https:", "http:", 1) + "/alpha", allowed: []string{host}, client: srv.Client(), err: "not HTTPS"},
		{name: "a redirect off the hosts", url: away.URL + "/away", allowed: []string{hostOf(t, away.URL)}, client: away.Client(), err: "off the vendors'"},
		{name: "too large", url: srv.URL + "/big", allowed: []string{host}, client: srv.Client(), err: "larger than"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &Scanner{Client: tc.client, Allowed: tc.allowed}
			r := s.Scan(t.Context(), []Source{{Vendor: "Alpha", URL: tc.url, Pattern: pat}})
			if !strings.Contains(r.Results[0].Err, tc.err) || len(r.Results[0].IDs) != 0 {
				t.Errorf("result = %+v; want an error with %q", r.Results[0], tc.err)
			}
		})
	}
}

// The built-in sources are HTTPS pages on the built-in hosts, and every
// pattern matches only what modellabels would accept as a model id.
func TestBuiltInSources(t *testing.T) {
	t.Parallel()
	if len(Sources) != 4 {
		t.Errorf("%d sources; want one for each of the four vendors", len(Sources))
	}
	for _, s := range Sources {
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || !slices.Contains(AllowedHosts, u.Hostname()) {
			t.Errorf("source %s: %q is not HTTPS on an allowed host", s.Vendor, s.URL)
		}
		if s.Pattern == nil || s.Example == "" {
			t.Fatalf("source %s has no pattern or example", s.Vendor)
		}
		if got := s.Pattern.FindAllString("see "+s.Example+".", -1); !slices.Equal(got, []string{s.Example}) || !modellabels.ModelRE.MatchString(s.Example) {
			t.Errorf("source %s: pattern finds %v in its example %q", s.Vendor, got, s.Example)
		}
		if got := s.Pattern.FindAllString("example-one-2 a model id", -1); len(got) != 0 {
			t.Errorf("source %s: pattern finds %v in text with none", s.Vendor, got)
		}
	}
}

// The workflow finds its issue by the tool's title, runs only when a
// person starts it, and may write issues and nothing else.
func TestWorkflow(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", "model-labels.yml"))
	if err != nil {
		t.Fatal(err)
	}
	wf := string(b)
	for _, want := range []string{`TITLE: "` + Title + `"`, "\n  workflow_dispatch:\n", "\n  # schedule:\n", "\npermissions: {}\n",
		"      contents: read\n      issues: write\n", "go run ./internal/tools/modelscan ",
		// A clean report closes the open issue.
		"-f state=closed -f state_reason=completed"} {
		if !strings.Contains(wf, want) {
			t.Errorf("model-labels.yml lacks %q", want)
		}
	}
	for _, gone := range []string{"\n  schedule:", "contents: write", "pull-requests: write", "\n  push:", "\n  pull_request"} {
		if strings.Contains(wf, gone) {
			t.Errorf("model-labels.yml has %q", gone)
		}
	}
}

// The command reads the repository's file and writes the report where it
// is told; it fails only when the file cannot be read.
func TestRun(t *testing.T) {
	t.Parallel()
	srv, sources := vendorPage(t)
	top := t.TempDir()
	if err := os.MkdirAll(filepath.Join(top, ".aries"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(top, modellabels.File), []byte("version: 1\nlabels:\n  a: {harness: claude-code, model: example-alpha-2}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "report.md")
	s := &Scanner{Client: srv.Client(), Allowed: []string{hostOf(t, srv.URL)}}
	var stderr bytes.Buffer
	if err := run(t.Context(), s, sources, []string{"-top", top, "-out", out}, &stderr); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out) //nolint:gosec // the test's own file
	if err != nil || !strings.Contains(string(b), "`example-alpha-3`") {
		t.Errorf("report %q, %v", b, err)
	}
	if err := os.WriteFile(filepath.Join(top, modellabels.File), []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), s, sources, []string{"-top", top, "-out", out}, &stderr); err == nil {
		t.Error("a malformed file did not fail the command")
	}
}
