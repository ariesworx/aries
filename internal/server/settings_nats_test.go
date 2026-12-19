package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveSettingsNATSDisabled(t *testing.T) {
	t.Parallel()
	s, err := resolveFile(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.NATS.URL != "" {
		t.Errorf("empty config: nats.url = %q, want empty (disabled)", s.NATS.URL)
	}
	if s.NATS.SubjectPrefix != DefaultNATSSubjectPrefix {
		t.Errorf("subject_prefix = %q, want %q", s.NATS.SubjectPrefix, DefaultNATSSubjectPrefix)
	}
	if s.NATS.JetStream {
		t.Error("jetstream default is true, want false (Core NATS)")
	}
	if s.NATS.IncludeArgSummaries {
		t.Error("include_arg_summaries default is true, want false")
	}
	if s.NATS.BufferSize != DefaultNATSBufferSize {
		t.Errorf("buffer_size = %d, want %d", s.NATS.BufferSize, DefaultNATSBufferSize)
	}
	if time.Duration(s.NATS.PublishTimeout) != DefaultNATSPublishTimeout {
		t.Errorf("publish_timeout = %s, want %s", time.Duration(s.NATS.PublishTimeout), DefaultNATSPublishTimeout)
	}
	if time.Duration(s.NATS.DrainTimeout) != DefaultNATSDrainTimeout {
		t.Errorf("drain_timeout = %s, want %s", time.Duration(s.NATS.DrainTimeout), DefaultNATSDrainTimeout)
	}
}

func TestResolveSettingsNATS(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	user := filepath.Join(dir, "username")
	pass := filepath.Join(dir, "password")
	creds := filepath.Join(dir, "user.creds")
	nkey := filepath.Join(dir, "user.nk")
	token := filepath.Join(dir, "token")
	ca := filepath.Join(dir, "ca.pem")
	cert := filepath.Join(dir, "cert.pem")
	key := filepath.Join(dir, "key.pem")
	for _, p := range []string{user, pass, creds, nkey, token, ca, cert, key} {
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name string
		body string
		env  map[string]string
		want NATSSettings
		err  string
	}{
		{
			name: "url enables with defaults",
			body: "nats:\n  url: nats://nats.example.com:4222\n",
			want: NATSSettings{
				URL: "nats://nats.example.com:4222", SubjectPrefix: DefaultNATSSubjectPrefix,
				BufferSize: DefaultNATSBufferSize, PublishTimeout: Duration(DefaultNATSPublishTimeout),
				DrainTimeout: Duration(DefaultNATSDrainTimeout),
			},
		},
		{
			name: "plain host port",
			body: "nats:\n  url: nats.example.com:4222\n",
			want: NATSSettings{
				URL: "nats.example.com:4222", SubjectPrefix: DefaultNATSSubjectPrefix,
				BufferSize: DefaultNATSBufferSize, PublishTimeout: Duration(DefaultNATSPublishTimeout),
				DrainTimeout: Duration(DefaultNATSDrainTimeout),
			},
		},
		{
			name: "file-mounted username and password",
			body: "nats:\n  url: nats://nats.example.com:4222\n  username_file: " + user + "\n  password_file: " + pass + "\n",
			want: NATSSettings{
				URL: "nats://nats.example.com:4222", SubjectPrefix: DefaultNATSSubjectPrefix,
				UsernameFile: user, PasswordFile: pass,
				BufferSize: DefaultNATSBufferSize, PublishTimeout: Duration(DefaultNATSPublishTimeout),
				DrainTimeout: Duration(DefaultNATSDrainTimeout),
			},
		},
		{
			name: "creds file",
			body: "nats:\n  url: nats://nats.example.com:4222\n  creds_file: " + creds + "\n",
			want: NATSSettings{
				URL: "nats://nats.example.com:4222", SubjectPrefix: DefaultNATSSubjectPrefix, CredsFile: creds,
				BufferSize: DefaultNATSBufferSize, PublishTimeout: Duration(DefaultNATSPublishTimeout),
				DrainTimeout: Duration(DefaultNATSDrainTimeout),
			},
		},
		{
			name: "nkey file",
			body: "nats:\n  url: nats://nats.example.com:4222\n  nkey_file: " + nkey + "\n",
			want: NATSSettings{
				URL: "nats://nats.example.com:4222", SubjectPrefix: DefaultNATSSubjectPrefix, NKeyFile: nkey,
				BufferSize: DefaultNATSBufferSize, PublishTimeout: Duration(DefaultNATSPublishTimeout),
				DrainTimeout: Duration(DefaultNATSDrainTimeout),
			},
		},
		{
			name: "token file",
			body: "nats:\n  url: nats://nats.example.com:4222\n  token_file: " + token + "\n",
			want: NATSSettings{
				URL: "nats://nats.example.com:4222", SubjectPrefix: DefaultNATSSubjectPrefix, TokenFile: token,
				BufferSize: DefaultNATSBufferSize, PublishTimeout: Duration(DefaultNATSPublishTimeout),
				DrainTimeout: Duration(DefaultNATSDrainTimeout),
			},
		},
		{
			name: "tls files and jetstream",
			body: "nats:\n  url: tls://nats.example.com:4222\n  jetstream: true\n  include_arg_summaries: true\n  tls_ca_file: " + ca + "\n  tls_cert_file: " + cert + "\n  tls_key_file: " + key + "\n  buffer_size: 8\n  publish_timeout: 1s\n  drain_timeout: 3s\n  subject_prefix: events\n",
			want: NATSSettings{
				URL: "tls://nats.example.com:4222", SubjectPrefix: "events", JetStream: true, IncludeArgSummaries: true,
				TLSCAFile: ca, TLSCertFile: cert, TLSKeyFile: key,
				BufferSize: 8, PublishTimeout: Duration(time.Second), DrainTimeout: Duration(3 * time.Second),
			},
		},
		{
			name: "environment overrides the file",
			body: "nats:\n  url: nats://from-file.example.com:4222\n  subject_prefix: file\n",
			env: map[string]string{
				EnvNATSURL: "nats://from-env.example.com:4222", EnvNATSSubjectPrefix: "env",
				EnvNATSJetStream: "true", EnvNATSIncludeArgSummaries: "true",
				EnvNATSUsernameFile: user, EnvNATSPasswordFile: pass,
			},
			want: NATSSettings{
				URL: "nats://from-env.example.com:4222", SubjectPrefix: "env", JetStream: true, IncludeArgSummaries: true,
				UsernameFile: user, PasswordFile: pass,
				BufferSize: DefaultNATSBufferSize, PublishTimeout: Duration(DefaultNATSPublishTimeout),
				DrainTimeout: Duration(DefaultNATSDrainTimeout),
			},
		},
		{name: "inline password", body: "nats:\n  url: nats://nats.example.com:4222\n  password: secret\n", err: "password"},
		{name: "inline username", body: "nats:\n  url: nats://nats.example.com:4222\n  username: alice\n", err: "username"},
		{name: "inline token", body: "nats:\n  url: nats://nats.example.com:4222\n  token: secret\n", err: "token"},
		{name: "url with userinfo", body: "nats:\n  url: nats://alice:secret@nats.example.com:4222\n", err: "userinfo"}, //nolint:gosec // G101: a refused URL, not a credential the server uses
		{name: "username without password", body: "nats:\n  url: nats://nats.example.com:4222\n  username_file: " + user + "\n", err: "password_file"},
		{name: "password without username", body: "nats:\n  url: nats://nats.example.com:4222\n  password_file: " + pass + "\n", err: "username_file"},
		{name: "two auth methods", body: "nats:\n  url: nats://nats.example.com:4222\n  token_file: " + token + "\n  creds_file: " + creds + "\n", err: "one"},
		{name: "relative username file", body: "nats:\n  url: nats://nats.example.com:4222\n  username_file: username\n  password_file: " + pass + "\n", err: "absolute"},
		{name: "relative creds file", body: "nats:\n  url: nats://nats.example.com:4222\n  creds_file: user.creds\n", err: "absolute"},
		{name: "tls cert without key", body: "nats:\n  url: nats://nats.example.com:4222\n  tls_cert_file: " + cert + "\n", err: "tls_key_file"},
		{name: "tls key without cert", body: "nats:\n  url: nats://nats.example.com:4222\n  tls_key_file: " + key + "\n", err: "tls_cert_file"},
		{name: "buffer size zero after explicit", body: "nats:\n  url: nats://nats.example.com:4222\n  buffer_size: -1\n", err: "buffer_size"},
		{name: "publish timeout not positive", body: "nats:\n  url: nats://nats.example.com:4222\n  publish_timeout: 0s\n", err: "not a duration"},
		{name: "drain timeout not positive", body: "nats:\n  url: nats://nats.example.com:4222\n  drain_timeout: -1s\n", err: "not a duration"},
		{name: "bad jetstream env", env: map[string]string{EnvNATSURL: "nats://nats.example.com:4222", EnvNATSJetStream: "maybe"}, err: "jetstream"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "ariesd.yaml")
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ResolveSettings(Settings{}, p, func(k string) string { return tc.env[k] })
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("ResolveSettings: %v, want error containing %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.NATS != tc.want {
				t.Errorf("NATS = %+v, want %+v", got.NATS, tc.want)
			}
		})
	}
}
