package e2e

import (
	"testing"

	"github.com/ariesworx/aries/internal/client"
)

// Each transport negotiates the post-quantum hybrid by Go's and
// x/crypto's defaults, and the client says so (docs/design/pqc.md §5.2):
// X25519MLKEM768 over HTTPS, mlkem768x25519-sha256 over SSH.
func TestHybridKeyExchange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		opts daemonOpts
		want string
	}{
		{"https", daemonOpts{https: true}, "X25519MLKEM768"},
		{"ssh", daemonOpts{ssh: true}, "mlkem768x25519-sha256"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, tc.opts)
			u := w.newUser("alice", "")
			c, err := client.DialRepo(t.Context(), u.repo, client.Options{Version: "v0.2.0", Session: client.CLISession,
				Machine: "laptop-test", Getenv: func(k string) string { return u.env[k] }})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			if got := c.KeyExchange(); got != tc.want || !client.HybridKeyExchange(got) {
				t.Errorf("KeyExchange() = %q, want the hybrid %q", got, tc.want)
			}
		})
	}
}
