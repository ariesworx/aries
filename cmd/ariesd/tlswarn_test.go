package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// ariesd warns at start of a DSN that reaches Postgres over the network
// without sslmode=verify-full, reading the host and sslmode from the DSN
// or else PGHOST and PGSSLMODE as pgx does, and of one that names a
// service, which may name its own host; of no other (docs/design/pqc.md
// §5.2).
func TestWarnUnverifiedTLS(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		dsn   string
		env   map[string]string
		warns bool
	}{
		{"a host, no sslmode", "postgres://aries@db.example.com/aries", nil, true},
		{"sslmode require verifies nothing", "postgres://aries@db.example.com/aries?sslmode=require", nil, true},
		{"the DSN's sslmode wins over PGSSLMODE", "postgres://aries@db.example.com/aries?sslmode=prefer", map[string]string{"PGSSLMODE": "verify-full"}, true},
		{"verify-full", "postgres://aries@db.example.com/aries?sslmode=verify-full", nil, false},
		{"verify-full from PGSSLMODE", "postgres://aries@db.example.com/aries", map[string]string{"PGSSLMODE": "verify-full"}, false},
		{"a unix socket", "postgres://aries@/aries?host=/var/run/postgresql", nil, false},
		{"loopback", "postgres://aries@127.0.0.1/aries", nil, false},
		{"no host, PGHOST over the network", "postgres://aries@/aries", map[string]string{"PGHOST": "db.example.com"}, true},
		{"no host, PGHOST a socket", "postgres://aries@/aries", map[string]string{"PGHOST": "/run/postgresql"}, false},
		{"the DSN's host wins over PGHOST", "postgres://aries@/aries?host=/run/postgresql", map[string]string{"PGHOST": "db.example.com"}, false},
		{"a service in the DSN", "postgres://aries@/aries?service=aries", nil, true},
		{"a service from PGSERVICE", "postgres://aries@/aries", map[string]string{"PGSERVICE": "aries"}, true},
		{"a service with verify-full", "postgres://aries@/aries?service=aries&sslmode=verify-full", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var b bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&b, nil))
			warnUnverifiedTLS(t.Context(), log, tc.dsn, func(k string) string { return tc.env[k] })
			if got := strings.Contains(b.String(), `"event":"database.tls_unverified"`); got != tc.warns {
				t.Errorf("dsn %s, env %v: warned %v, want %v; logged %s", tc.dsn, tc.env, got, tc.warns, b.String())
			}
			if strings.Contains(b.String(), "db.example.com") {
				t.Errorf("the warning names the DSN's host: %s", b.String())
			}
		})
	}
}
