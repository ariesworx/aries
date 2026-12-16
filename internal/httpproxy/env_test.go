package httpproxy

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestFromEnv(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		env        map[string]string
		host, port string
		want       string // the proxy as it prints, or "" for none
		err        string // a part of the error, or "" for none
	}{
		{"nothing set", nil, "aries.example.com", "443", "", ""},
		{"HTTPS_PROXY", map[string]string{"HTTPS_PROXY": "http://proxy.example.com:3128"}, "aries.example.com", "443", "http://proxy.example.com:3128", ""},
		{"https_proxy", map[string]string{"https_proxy": "http://proxy.example.com:3128"}, "aries.example.com", "443", "http://proxy.example.com:3128", ""},
		{"HTTPS_PROXY first", map[string]string{"HTTPS_PROXY": "http://a.example.com:1", "https_proxy": "http://b.example.com:2"}, "aries.example.com", "443", "http://a.example.com:1", ""},
		{"no scheme is http", map[string]string{"HTTPS_PROXY": "proxy.example.com:3128"}, "aries.example.com", "443", "http://proxy.example.com:3128", ""},
		{"no port is 80", map[string]string{"HTTPS_PROXY": "http://proxy.example.com"}, "aries.example.com", "443", "http://proxy.example.com:80", ""},
		{"credentials left out", map[string]string{"HTTPS_PROXY": "http://alice:pa55w0rd@proxy.example.com:3128"}, "aries.example.com", "443", "http://proxy.example.com:3128", ""}, //nolint:gosec // a planted stand-in, which the test checks is never printed
		{"HTTP_PROXY is not read", map[string]string{"HTTP_PROXY": "http://proxy.example.com:3128"}, "aries.example.com", "443", "", ""},
		{"ALL_PROXY is not read", map[string]string{"ALL_PROXY": "http://proxy.example.com:3128"}, "aries.example.com", "443", "", ""},
		{"loopback name", map[string]string{"HTTPS_PROXY": "http://proxy.example.com:3128"}, "localhost", "443", "", ""},
		{"loopback address", map[string]string{"HTTPS_PROXY": "http://proxy.example.com:3128"}, "127.0.0.1", "8443", "", ""},
		{"loopback v6", map[string]string{"HTTPS_PROXY": "http://proxy.example.com:3128"}, "::1", "8443", "", ""},
		{"NO_PROXY star", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "*"}, "aries.example.com", "443", "", ""},
		{"NO_PROXY host", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "aries.example.com"}, "aries.example.com", "443", "", ""},
		{"NO_PROXY host matches below", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "example.com"}, "aries.example.com", "443", "", ""},
		{"NO_PROXY dot is below only", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": ".aries.example.com"}, "aries.example.com", "443", "http://p.example.com:1", ""},
		{"NO_PROXY dot below", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": ".example.com"}, "aries.example.com", "443", "", ""},
		{"NO_PROXY star dot", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "*.example.com"}, "aries.example.com", "443", "", ""},
		{"NO_PROXY star without a dot is no wildcard", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "*example.com"}, "aries.example.com", "443", "http://p.example.com:1", ""},
		{"NO_PROXY star without a dot, the host itself", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "*example.com"}, "example.com", "443", "http://p.example.com:1", ""},
		{"NO_PROXY port alone is skipped", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": ":443"}, "aries.example.com", "443", "http://p.example.com:1", ""},
		{"NO_PROXY no suffix by halves", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "ample.com"}, "aries.example.com", "443", "http://p.example.com:1", ""},
		{"NO_PROXY case", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "ARIES.Example.COM"}, "aries.example.com", "443", "", ""},
		{"no_proxy", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "no_proxy": "aries.example.com"}, "aries.example.com", "443", "", ""},
		{"NO_PROXY list", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": " other.example.org , aries.example.com,"}, "aries.example.com", "443", "", ""},
		{"NO_PROXY port matches", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "aries.example.com:443"}, "aries.example.com", "443", "", ""},
		{"NO_PROXY port differs", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "aries.example.com:8443"}, "aries.example.com", "443", "http://p.example.com:1", ""},
		{"NO_PROXY address", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "192.0.2.7"}, "192.0.2.7", "443", "", ""},
		{"NO_PROXY CIDR", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "192.0.2.0/24"}, "192.0.2.7", "443", "", ""},
		{"NO_PROXY CIDR misses", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "198.51.100.0/24"}, "192.0.2.7", "443", "http://p.example.com:1", ""},
		{"NO_PROXY CIDR is not for names", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "NO_PROXY": "0.0.0.0/0"}, "aries.example.com", "443", "http://p.example.com:1", ""},
		{"ARIES_PROXY off", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "ARIES_PROXY": "off"}, "aries.example.com", "443", "", ""},
		{"ARIES_PROXY off with a bad proxy", map[string]string{"HTTPS_PROXY": "socks5://p.example.com:1", "ARIES_PROXY": "off"}, "aries.example.com", "443", "", ""},
		{"ARIES_PROXY other", map[string]string{"HTTPS_PROXY": "http://p.example.com:1", "ARIES_PROXY": "on"}, "aries.example.com", "443", "", `ARIES_PROXY takes only off, which reaches the server directly, or nothing; it is "on"`},
		{"ARIES_PROXY OFF", map[string]string{"ARIES_PROXY": "OFF"}, "aries.example.com", "443", "", `it is "OFF"`},
		{"socks5", map[string]string{"HTTPS_PROXY": "socks5://alice:pa55w0rd@p.example.com:1080"}, "aries.example.com", "443", "", `scheme "socks5"`},
		{"https proxy", map[string]string{"HTTPS_PROXY": "https://p.example.com:443"}, "aries.example.com", "443", "", `scheme "https"`},
		{"not a URL", map[string]string{"HTTPS_PROXY": "http://alice:pa55w0rd@p.example.com:port"}, "aries.example.com", "443", "", "HTTPS_PROXY is not a proxy URL"},
		{"a path", map[string]string{"HTTPS_PROXY": "http://p.example.com:3128/x"}, "aries.example.com", "443", "http://p.example.com:3128", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, err := FromEnv(env(tc.env), tc.host, tc.port)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("FromEnv = %v, %v; want an error with %q", p, err, tc.err)
				}
				if strings.Contains(err.Error(), "pa55w0rd") || strings.Contains(err.Error(), "alice") {
					t.Fatalf("the error names the credentials: %v", err)
				}
				off := tc.env["ARIES_PROXY"] != ""
				if errors.Is(err, ErrBadOff) != off {
					t.Fatalf("errors.Is(%v, ErrBadOff) = %v, want %v", err, !off, off)
				}
				fix := EnvFix(err, `"aries.example.com"`)
				if off && fix != "set ARIES_PROXY to off, or unset it" || !off && !strings.Contains(fix, `add "aries.example.com" to NO_PROXY`) {
					t.Fatalf("EnvFix(%v) = %q", err, fix)
				}
				return
			}
			if err != nil {
				t.Fatalf("FromEnv: %v", err)
			}
			got := ""
			if p != nil {
				got = p.String()
			}
			if got != tc.want {
				t.Fatalf("FromEnv = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestString holds a proxy as it prints to the scheme, host and port,
// whatever the userinfo, path or query hold, by every verb.
func TestString(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"http://alice:pa55w0rd@proxy.example.com:3128",
		"http://al%40ice:pa%3Ass%0Aw0rd@proxy.example.com:3128",
		"http://alice:pa:ss:w0rd@proxy.example.com:3128",
		"http://alice@proxy.example.com:3128",
		"http://:pa55w0rd@proxy.example.com:3128",
		"http://alice:pa55w0rd@proxy.example.com:3128/path?q=pa55w0rd#pa55w0rd",
	} {
		p, err := FromEnv(env(map[string]string{"HTTPS_PROXY": raw}), "aries.example.com", "443")
		if err != nil {
			t.Fatalf("FromEnv(%q): %v", raw, err)
		}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
			got := fmt.Sprintf(verb, p)
			if !strings.Contains(got, "http://proxy.example.com:3128") {
				t.Errorf("Sprintf(%s, %q) = %q", verb, raw, got)
			}
			for _, secret := range []string{"alice", "al@ice", "pa55w0rd", "pa:ss", "path"} {
				if strings.Contains(got, secret) {
					t.Errorf("Sprintf(%s, %q) = %q, which names %q", verb, raw, got, secret)
				}
			}
		}
	}
}
