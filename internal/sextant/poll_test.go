package sextant

import (
	"testing"

	"github.com/ariesworx/aries/internal/client"
)

// TestPollerGetenvDropsThePrivateKey holds that an ambient
// ARIES_PRIVATE_KEY does not reach the client Sextant dials. Set, it
// would be offered ahead of Sextant's own key file, or the two together
// would be refused.
func TestPollerGetenvDropsThePrivateKey(t *testing.T) {
	t.Parallel()
	const ambient = "ambient-private-key-text"
	p := NewPoller(&Config{Key: "/etc/sextant/id_ed25519"}, nil, PollerEnv{
		Getenv: func(k string) string {
			switch k {
			case client.EnvPrivateKey:
				return ambient
			case "SSH_AUTH_SOCK":
				return "/tmp/agent.sock"
			case client.EnvKeyFile:
				return "/tmp/someone-else"
			default:
				return "kept-" + k
			}
		},
	})
	if got := p.getenv(client.EnvPrivateKey); got != "" {
		t.Errorf("getenv(%s) = %q, want empty so Sextant does not offer an ambient key", client.EnvPrivateKey, got)
	}
	if got := p.getenv(client.EnvKeyFile); got != "/etc/sextant/id_ed25519" {
		t.Errorf("getenv(%s) = %q, want Sextant's configured key file", client.EnvKeyFile, got)
	}
	if got := p.getenv("SSH_AUTH_SOCK"); got != "" {
		t.Errorf("getenv(SSH_AUTH_SOCK) = %q, want empty", got)
	}
	if got := p.getenv("ARIES_TRANSPORT"); got != "kept-ARIES_TRANSPORT" {
		t.Errorf("getenv(ARIES_TRANSPORT) = %q, want the process environment", got)
	}
}
