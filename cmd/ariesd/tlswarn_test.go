package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// ariesd warns at start of a DSN that reaches Postgres over the network
// without sslmode=verify-full, in it or in PGSSLMODE, and of no other
// (docs/design/pqc.md §5.2).
func TestWarnUnverifiedTLS(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		dsn, pgsslmode string
		warns          bool
	}{
		{"postgres://aries@db.example.com/aries", "", true},
		{"postgres://aries@db.example.com/aries?sslmode=require", "", true},
		{"postgres://aries@db.example.com/aries?sslmode=prefer", "verify-full", true},
		{"postgres://aries@db.example.com/aries?sslmode=verify-full", "", false},
		{"postgres://aries@db.example.com/aries", "verify-full", false},
		{"postgres://aries@/aries?host=/var/run/postgresql", "", false},
		{"postgres://aries@127.0.0.1/aries", "", false},
	} {
		var b bytes.Buffer
		log := slog.New(slog.NewJSONHandler(&b, nil))
		warnUnverifiedTLS(t.Context(), log, tc.dsn, func(k string) string {
			if k == "PGSSLMODE" {
				return tc.pgsslmode
			}
			return ""
		})
		if got := strings.Contains(b.String(), `"event":"database.tls_unverified"`); got != tc.warns {
			t.Errorf("dsn %s, PGSSLMODE %q: warned %v, want %v; logged %s", tc.dsn, tc.pgsslmode, got, tc.warns, b.String())
		}
		if strings.Contains(b.String(), "db.example.com") {
			t.Errorf("the warning names the DSN's host: %s", b.String())
		}
	}
}
