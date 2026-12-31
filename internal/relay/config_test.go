package relay

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	projectA = "6f1c2b3a-4d5e-4f60-8a7b-9c0d1e2f3a4b"
	projectB = "0a1b2c3d-4e5f-4a6b-8c7d-8e9f0a1b2c3d"
)

// base is a config with only what it must have.
const base = "server:\n  url: https://aries.example.com\nkey: id_ed25519\ndata_dir: /var/lib/aries-relay\nprojects:\n  - " + projectA + "\n"

// A config with only what it must have takes the defaults, and names
// each project's server as .aries.yaml would.
func TestParseDefaults(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg, err := Parse([]byte(base), dir)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.PollInterval != DefaultPollInterval || cfg.Source != DefaultSource || cfg.Adapter != AdapterStdout || cfg.Listen != DefaultListen {
		t.Errorf("poll_interval %s, source %q, adapter %q, listen %q; want the defaults", cfg.PollInterval, cfg.Source, cfg.Adapter, cfg.Listen)
	}
	want := Limits{Projects: DefaultProjects, Page: DefaultPage, PagesPerSecond: DefaultPagesPerSecond,
		RequestTimeout: DefaultRequestTimeout, PublishTimeout: DefaultPublishTimeout}
	if cfg.Limits != want {
		t.Errorf("limits %+v, want %+v", cfg.Limits, want)
	}
	r := cfg.Receiver
	if r.Listen != Off || r.Header != "Authorization" || r.Buffer != 4096 || r.BatchEvents != 100 || r.BatchBytes != 1_000_000 || r.Rate != 1000 {
		t.Errorf("receiver %+v, want the sink's defaults, off", r)
	}
	if want := filepath.Join(dir, "id_ed25519"); cfg.KeyFile() != want {
		t.Errorf("KeyFile() = %q, want %q", cfg.KeyFile(), want)
	}
	cc, err := cfg.Client(projectA)
	if err != nil {
		t.Fatalf("Client: %v", err)
	}
	if cc.Project != projectA || cc.Server.URL != "https://aries.example.com" || cc.Root != dir {
		t.Errorf("Client(%s) = project %q, url %q, root %q", projectA, cc.Project, cc.Server.URL, cc.Root)
	}
	if _, err := cfg.Client(projectB); err == nil {
		t.Errorf("Client(%s), not in the config, = nil error", projectB)
	}
}

// secretFile writes a credential, mode 0600, and returns its path.
func secretFile(t *testing.T, value string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "header")
	if err := os.WriteFile(path, []byte(value), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseFull(t *testing.T) {
	t.Parallel()
	header := secretFile(t, "Bearer s3cret\n", 0o600)
	cfg, err := Parse([]byte(`server:
  url: https://aries.example.com
workload:
  kind: google
  provider: google-prod
data_dir: /var/lib/aries-relay
projects: [`+projectA+`, `+projectB+`]
poll_interval: 5s
source: aries/aries-relay/eu
listen: off
receiver:
  listen: 127.0.0.1:9468
  header: aeg-sas-key
  header_file: `+header+`
  buffer: 10
  batch_events: 5
  batch_bytes: 4096
  rate: 7
limits:
  projects: 2
  page: 50
  pages_per_second: 3
  request_timeout: 10s
  publish_timeout: 2s
`), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.PollInterval != 5*time.Second || cfg.Source != "aries/aries-relay/eu" || cfg.Listen != Off || len(cfg.Projects) != 2 {
		t.Errorf("Parse = %+v", cfg)
	}
	if cfg.header != "Bearer s3cret" {
		t.Errorf("the receiver's credential = %q, want the file's line without its newline", cfg.header)
	}
	if cfg.Receiver.Rate != 7 || cfg.Limits.Page != 50 || cfg.Limits.PublishTimeout != 2*time.Second {
		t.Errorf("receiver %+v, limits %+v", cfg.Receiver, cfg.Limits)
	}
}

// Every refusal names its fix.
func TestParseRefuses(t *testing.T) {
	t.Parallel()
	header := secretFile(t, "s3cret\n", 0o600)
	open := secretFile(t, "s3cret\n", 0o644)
	twoLines := secretFile(t, "s3cret\nmore\n", 0o600)
	tests := []struct {
		name, yaml, want string
	}{
		{"unknown key", base + "intervall: 5s\n", "field intervall not found"},
		{"no server", "key: k\ndata_dir: /d\nprojects: [" + projectA + "]\n", "server: is not set"},
		{"no projects", "server:\n  url: https://aries.example.com\nkey: k\ndata_dir: /d\n", "lists no project"},
		{"no data_dir", "server:\n  url: https://aries.example.com\nkey: k\nprojects: [" + projectA + "]\n", "data_dir: is not set"},
		{"relative data_dir", strings.Replace(base, "/var/lib/aries-relay", "state", 1), "not an absolute path"},
		{"unknown adapter", base + "adapter: kafka\n", `adapter: "kafka" is not one of stdout`},
		{"poll too short", base + "poll_interval: 4s\n", "poll_interval: 4s is not from 5s to 10m0s"},
		{"poll too long", base + "poll_interval: 11m\n", "poll_interval: 11m0s is not from 5s to 10m0s"},
		{"page too big", base + "limits:\n  page: 1001\n", "limits.page: 1001 is not from 1 to 1000"},
		{"pages too fast", base + "limits:\n  pages_per_second: 101\n", "limits.pages_per_second"},
		{"publish timeout", base + "limits:\n  publish_timeout: 2m\n", "limits.publish_timeout"},
		{"request timeout", base + "limits:\n  request_timeout: 100ms\n", "limits.request_timeout"},
		{"too many projects", base + "  - " + projectB + "\nlimits:\n  projects: 1\n", "more than limits.projects (1)"},
		{"project twice", base + "  - " + projectA + "\n", "listed twice"},
		{"project not a uuid", strings.Replace(base, projectA, "ar-xyz", 1), "lowercase UUID"},
		{"source with a space", base + "source: a b\n", "source: holds a space"},
		{"metrics not loopback", base + "listen: 192.0.2.1:9467\n", "not a loopback address"},
		{"no sign-in", "server:\n  url: https://aries.example.com\ndata_dir: /d\nprojects: [" + projectA + "]\n", "neither key: nor workload:"},
		{"both sign-ins", base + "workload:\n  kind: google\n", "both key: and workload:"},
		{"a job's token", strings.Replace(base, "key: id_ed25519\n", "workload:\n  kind: gitlab\n", 1), "signs in once"},
		{"workload over ssh", "server:\n  host: aries.example.com\n  host_key: SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\nworkload:\n  kind: google\ndata_dir: /d\nprojects: [" + projectA + "]\n", "names no url"},
		{"receiver files while off", base + "receiver:\n  header_file: " + header + "\n", "receiver.listen is off"},
		{"receiver a name", base + "receiver:\n  listen: localhost:9468\n  header_file: " + header + "\n", "names a host"},
		{"receiver no port", base + "receiver:\n  listen: 127.0.0.1\n", "is not IP:PORT"},
		{"receiver open without tls", base + "receiver:\n  listen: 0.0.0.0:9468\n  header_file: " + header + "\n", "has no TLS"},
		{"receiver half tls", base + "receiver:\n  listen: 0.0.0.0:9468\n  tls_cert: /c\n  header_file: " + header + "\n", "one of tls_cert and tls_key"},
		{"receiver key_exchange unknown", base + "receiver:\n  listen: 0.0.0.0:9468\n  tls_cert: /c\n  tls_key: /k\n  key_exchange: pq\n  header_file: " + header + "\n", `receiver.key_exchange: "pq"`},
		{"receiver key_exchange without TLS", base + "receiver:\n  listen: 127.0.0.1:9468\n  key_exchange: hybrid\n  header_file: " + header + "\n", "key_exchange is set and the receiver has no TLS"},
		{"receiver key_exchange while off", base + "receiver:\n  key_exchange: hybrid\n", "receiver.listen is off"},
		{"receiver relative tls", base + "receiver:\n  listen: 0.0.0.0:9468\n  tls_cert: c\n  tls_key: /k\n  header_file: " + header + "\n", "tls_cert is not an absolute path"},
		{"receiver no header file", base + "receiver:\n  listen: 127.0.0.1:9468\n", "header_file is not set"},
		{"receiver bad header", base + "receiver:\n  listen: 127.0.0.1:9468\n  header: Host\n  header_file: " + header + "\n", "receiver.header"},
		{"receiver two lines", base + "receiver:\n  listen: 127.0.0.1:9468\n  header_file: " + twoLines + "\n", "control character"},
		{"receiver missing file", base + "receiver:\n  listen: 127.0.0.1:9468\n  header_file: /nonexistent/header\n", "cannot be read"},
		{"receiver batch bytes", base + "receiver:\n  batch_bytes: 100\n", "receiver.batch_bytes: 100 is not from 4096"},
		{"receiver buffer", base + "receiver:\n  buffer: 65537\n", "receiver.buffer"},
		{"receiver rate", base + "receiver:\n  rate: -1\n", "receiver.rate"},
		{"receiver buffer under a batch", base + "receiver:\n  buffer: 99\n", "receiver.buffer: 99 is less than receiver.batch_events (100)"},
	}
	if runtime.GOOS != "windows" {
		tests = append(tests, struct{ name, yaml, want string }{"receiver header readable", base + "receiver:\n  listen: 127.0.0.1:9468\n  header_file: " + open + "\n", "which others can read"})
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse([]byte(tc.yaml), t.TempDir())
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "fix: ") {
				t.Errorf("Parse = %v, want a refusal containing %q, with a fix", err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), "s3cret") {
				t.Errorf("Parse = %v, which quotes the credential", err)
			}
		})
	}
}

// A config file others may write is refused before it is read.
func TestLoadRefusesWritable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("modes are not checked on Windows")
	}
	path := filepath.Join(t.TempDir(), "relay.yaml")
	if err := os.WriteFile(path, []byte(base), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("Load(0600) = %v", err)
	}
	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // a file others may write, which Load refuses
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "chmod go-w") {
		t.Errorf("Load(0666) = %v, want a refusal with chmod go-w", err)
	}
}
