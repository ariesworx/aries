package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/eventbus/cesink"
)

// The events: settings (docs/design/event-export.md §3.3): off without
// a URL, defaults and caps with a ceiling each, the environment over the
// file, and every refusal with a fix (ar-bjikocpd's item 2).
func TestResolveSettingsEvents(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const url = "events:\n  url: https://example.com/api/events\n"
	for _, tc := range []struct {
		name  string
		body  string
		env   map[string]string
		check func(t *testing.T, e EventsSettings)
		err   string
	}{
		{name: "off", check: func(t *testing.T, e EventsSettings) {
			if e.URL != "" {
				t.Errorf("events = %+v, want no URL", e)
			}
		}},
		{name: "defaults", body: url, check: func(t *testing.T, e EventsSettings) {
			if e.Source != cesink.DefaultSource || e.Mode != cesink.ModeBatched || !slices.Equal(e.Kinds, cesink.Classes()) ||
				e.Buffer != 4096 || e.BatchEvents != 100 || e.BatchBytes != 1_000_000 || e.Rate != 1000 ||
				e.Flush() != time.Second || e.PostTimeout() != 10*time.Second ||
				e.Drain() != 5*time.Second || e.RetriesOrDefault() != 3 {
				t.Errorf("events = %+v, want event-export.md §3.3's defaults", e)
			}
		}},
		{name: "all set", body: url + "  source: aries/ariesd/one\n  mode: structured\n  header: aeg-sas-key\n" +
			"  header_file: /etc/aries/events/key\n  ca_file: /etc/aries/events/ca.pem\n  kinds: [requests, log]\n" +
			"  buffer: 65536\n  batch_events: 1000\n  batch_bytes: 4096\n  rate: 100000\n  flush_interval: 250ms\n" +
			"  timeout: 30s\n  retries: 0\n  drain_timeout: 1s\n",
			check: func(t *testing.T, e EventsSettings) {
				if e.Source != "aries/ariesd/one" || e.Mode != cesink.ModeStructured || e.Header != "aeg-sas-key" ||
					e.HeaderFile != "/etc/aries/events/key" || e.CAFile != "/etc/aries/events/ca.pem" ||
					!slices.Equal(e.Kinds, []string{"requests", "log"}) || e.Buffer != 65536 || e.BatchEvents != 1000 ||
					e.BatchBytes != 4096 || e.Rate != 100000 || e.Flush() != 250*time.Millisecond ||
					e.PostTimeout() != 30*time.Second || e.RetriesOrDefault() != 0 || e.Drain() != time.Second {
					t.Errorf("events = %+v", e)
				}
			}},
		{name: "loopback http", body: "events:\n  url: http://127.0.0.1:8080/in\n"},
		{name: "the environment over the file", body: url + "  buffer: 10\n", env: map[string]string{
			EnvEventsURL: "http://[::1]:9000/", EnvEventsBuffer: "20", EnvEventsKinds: "usage, log", EnvEventsTimeout: "3s",
			EnvEventsRetries: "5", EnvEventsHeader: "Authorization", EnvEventsHeaderFile: "/etc/aries/events/token",
		}, check: func(t *testing.T, e EventsSettings) {
			if e.URL != "http://[::1]:9000/" || e.Buffer != 20 || !slices.Equal(e.Kinds, []string{"usage", "log"}) ||
				e.PostTimeout() != 3*time.Second || e.RetriesOrDefault() != 5 || e.Header != "Authorization" {
				t.Errorf("events = %+v", e)
			}
		}},
		{name: "the environment alone turns it on", env: map[string]string{EnvEventsURL: "https://example.com/"},
			check: func(t *testing.T, e EventsSettings) {
				if e.URL != "https://example.com/" || e.Buffer != cesink.DefaultBuffer {
					t.Errorf("events = %+v", e)
				}
			}},

		{name: "an inline secret", body: url + "  header_value: secret\n", err: "header_value"},
		{name: "a token key", body: url + "  token: secret\n", err: "token"},
		{name: "userinfo", body: "events:\n  url: https://alice:hunter2@example.com/\n", err: "holds userinfo"}, //nolint:gosec // G101: an invented credential, which must be refused
		{name: "plain http", body: "events:\n  url: http://example.com/\n", err: "literal loopback IP; fix:"},
		{name: "localhost", body: "events:\n  url: http://localhost:8080/\n", err: "literal loopback IP; fix:"},
		{name: "another scheme", body: "events:\n  url: nats://example.com:4222\n", err: "not https; fix:"},
		{name: "files without a url", body: "events:\n  header: Authorization\n  header_file: /etc/aries/events/key\n",
			err: "url is not; fix:"},
		{name: "header without a file", body: url + "  header: Authorization\n", err: "go together; fix:"},
		{name: "file without a header", body: url + "  header_file: /etc/aries/events/key\n", err: "go together; fix:"},
		{name: "Host", body: url + "  header: Host\n  header_file: /etc/aries/events/key\n", err: "sets itself, or a hop-by-hop header; fix:"},
		{name: "a header that is no token", body: url + "  header: \"X Key\"\n  header_file: /etc/aries/events/key\n",
			err: "not an HTTP header name; fix:"},
		{name: "a relative header file", body: url + "  header: Authorization\n  header_file: key\n", err: "absolute path; fix:"},
		{name: "a relative CA file", body: url + "  ca_file: ca.pem\n", err: "absolute path; fix:"},
		{name: "binary mode", body: url + "  mode: binary\n", err: "not batched or structured; fix:"},
		{name: "an unknown kind", body: url + "  kinds: [requests, guard]\n", err: "\"guard\", which is not a kind of event; fix:"},
		{name: "no kinds", body: url + "  kinds: []\n", err: "kinds is empty; fix:"},
		{name: "buffer past its ceiling", body: url + "  buffer: 65537\n", err: "buffer is 65537; it must be from 1 to 65536; fix:"},
		{name: "a negative buffer", body: url + "  buffer: -1\n", err: "buffer is -1"},
		{name: "batch_events past its ceiling", body: url + "  batch_events: 1001\n", err: "batch_events is 1001"},
		{name: "batch_bytes below its floor", body: url + "  batch_bytes: 100\n", err: "batch_bytes is 100; it must be from 4096"},
		{name: "batch_bytes past Event Grid's", body: url + "  batch_bytes: 1000001\n", err: "batch_bytes is 1000001"},
		{name: "rate past its ceiling", body: url + "  rate: 100001\n", err: "rate is 100001"},
		{name: "retries past its ceiling", body: url + "  retries: 11\n", err: "retries is 11; it must be from 0 to 10; fix:"},
		{name: "a negative timeout", body: url + "  timeout: -1s\n", err: "not a duration"},
		// Zero is refused, never taken as the default.
		{name: "a zero timeout", body: url + "  timeout: 0s\n", err: "not a duration"},
		{name: "a zero flush interval", body: url + "  flush_interval: 0s\n", err: "not a duration"},
		{name: "a zero drain from the environment", body: url, env: map[string]string{EnvEventsDrain: "0s"}, err: "drain_timeout: ARIESD_EVENTS_DRAIN_TIMEOUT is not a duration; fix:"},
		{name: "timeout past its ceiling", body: url + "  timeout: 6m\n", err: "timeout is 6m0s; it must be more than zero and at most 5m0s; fix:"},
		{name: "flush_interval past its ceiling", body: url + "  flush_interval: 2m\n", err: "flush_interval is 2m0s; it must be more than zero and at most 1m0s"},
		{name: "drain_timeout past its ceiling", body: url + "  drain_timeout: 1d\n", err: "drain_timeout is 24h0m0s; it must be more than zero and at most 1m0s"},
		{name: "a cap out of range with no url", body: "events:\n  buffer: 999999\n", err: "buffer is 999999"},
		{name: "a drain past its ceiling with no url", body: "events:\n  drain_timeout: 1h\n", err: "drain_timeout is 1h0m0s"},
		{name: "an empty-looking source", body: url + "  source: \" \"\n", err: "source holds a space or a control character; fix:"},
		{name: "a source with a space", body: url + "  source: aries ariesd\n", err: "source holds a space"},
		{name: "a source that is no URI-reference", body: url + "  source: \"%zz\"\n", err: "source is not a URI-reference; fix:"},
		{name: "a hop-by-hop header", body: url + "  header: Connection\n  header_file: /etc/aries/events/key\n", err: "hop-by-hop header; fix:"},
		{name: "the User-Agent", body: url + "  header: user-agent\n  header_file: /etc/aries/events/key\n", err: "sets itself"},
		{name: "a buffer from the environment that is no number", body: url, env: map[string]string{EnvEventsBuffer: "lots"},
			err: "not a whole number; fix:"},
		{name: "a timeout from the environment that is no duration", body: url, env: map[string]string{EnvEventsDrain: "soon"},
			err: "not a duration; fix:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-")+".yaml")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := ResolveSettings(Settings{}, path, func(k string) string { return tc.env[k] })
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("ResolveSettings(%q, %v) = %v, want an error containing %q", tc.body, tc.env, err, tc.err)
				}
				if strings.Contains(err.Error(), "hunter2") {
					t.Errorf("the refusal quotes the URL's password: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveSettings(%q, %v) = %v", tc.body, tc.env, err)
			}
			if tc.check != nil {
				tc.check(t, s.Events)
			}
		})
	}
}
