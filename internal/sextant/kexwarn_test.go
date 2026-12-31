package sextant

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/client"
)

// warnKex logs one line for each project, whatever it is told after,
// with a fixed message and the warning's fields, never its text, which
// names the server's host (rule 2).
func TestWarnKex(t *testing.T) {
	t.Parallel()
	classical := client.Warning{Transport: "ssh", KeyExchange: "curve25519-sha256", Server: "aries.example.com:22",
		Text: "the SSH key exchange with aries.example.com:22 is curve25519-sha256"}
	cnsa := client.Warning{Transport: "ssh", KeyExchange: "mlkem768x25519-sha256", Profile: "cnsa2", Server: "aries.example.com:22",
		Text: "crypto: profile: cnsa2 cannot apply over SSH to aries.example.com:22"}
	for _, tc := range []struct {
		name   string
		first  client.Warning
		want   []string
		absent string
	}{
		{"classical", classical, []string{`transport=ssh`, `key_exchange=curve25519-sha256`, "no post-quantum key exchange"}, "profile="},
		{"cnsa2", cnsa, []string{`transport=ssh`, `key_exchange=mlkem768x25519-sha256`, `profile=cnsa2`, "cannot apply over SSH"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var b bytes.Buffer
			p := &Poller{log: slog.New(slog.NewTextHandler(&b, nil))}
			for _, project := range []string{"p1", "p2"} {
				p.warnKex(project, tc.first)
				p.warnKex(project, classical)
				p.warnKex(project, cnsa)
			}
			lines := strings.Split(strings.TrimSpace(b.String()), "\n")
			if len(lines) != 2 {
				t.Fatalf("logged %d lines; want one for each project:\n%s", len(lines), b.String())
			}
			for i, line := range lines {
				for _, s := range append([]string{"event=" + EventKeyExchangeClassical, "project=p" + string(rune('1'+i)), "level=WARN"}, tc.want...) {
					if !strings.Contains(line, s) {
						t.Errorf("line %q lacks %s", line, s)
					}
				}
				if tc.absent != "" && strings.Contains(line, tc.absent) {
					t.Errorf("line %q has %s", line, tc.absent)
				}
			}
			if strings.Contains(b.String(), "example.com") {
				t.Errorf("the log names the server's host:\n%s", b.String())
			}
		})
	}
}
