package client

import (
	"strings"
	"testing"
)

// ServerConfig is the config `aries admin --server` builds in memory
// when no .aries.yaml is at hand: a URL, a project's UUID and maybe a
// CA, held to the rules a file's are.
func TestServerConfig(t *testing.T) {
	t.Parallel()
	const project = "00000000-0000-4000-8000-000000000001"
	ca := caPEM(t)
	tests := []struct {
		name, url, project, ca string
		wantURL                string
		err                    string
	}{
		{name: "a URL and a project", url: "https://aries.example.com", project: project, wantURL: "https://aries.example.com"},
		{name: "a URL normalized", url: "HTTPS://Aries.Example.com:443/", project: project, wantURL: "https://aries.example.com"},
		{name: "a CA", url: "https://aries.example.com", project: project, ca: ca, wantURL: "https://aries.example.com"},
		{name: "no URL", project: project, err: "--server"},
		{name: "a URL not https", url: "http://aries.example.com", project: project, err: "server.url"},
		{name: "no project", url: "https://aries.example.com", err: "--project"},
		{name: "a project by name", url: "https://aries.example.com", project: "acme", err: "--project"},
		{name: "a CA not PEM", url: "https://aries.example.com", project: project, ca: "-----BEGIN CERTIFICATE-----\nnot base64\n-----END CERTIFICATE-----\n", err: "server.ca"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, err := ServerConfig(tc.url, tc.project, tc.ca)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("ServerConfig = %v, want an error naming %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.Server.URL != tc.wantURL || c.Project != tc.project || c.Server.CA != tc.ca {
				t.Errorf("ServerConfig = url %q project %q ca %t, want %q %q %t", c.Server.URL, c.Project, c.Server.CA != "", tc.wantURL, tc.project, tc.ca != "")
			}
			if c.Root != "" || c.Key != "" {
				t.Errorf("ServerConfig has Root %q and Key %q, want neither: no repository holds it", c.Root, c.Key)
			}
			if tc.ca != "" {
				if pool, err := c.Roots(); err != nil || pool == nil {
					t.Errorf("Roots = %v, %v, want the CA added", pool, err)
				}
			}
			// The .aries.yaml printed for a new project names the same
			// server, and parses.
			b, err := c.ForProject(project)
			if err != nil {
				t.Fatal(err)
			}
			back, err := ParseConfig(b)
			if err != nil {
				t.Fatalf("ForProject's file does not parse: %v\n%s", err, b)
			}
			if back.Server.URL != c.Server.URL || back.Server.CA != c.Server.CA {
				t.Errorf("ForProject names %q, want %q", back.Server.URL, c.Server.URL)
			}
		})
	}
}
