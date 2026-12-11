package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/keyproof"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/wsconn"
)

// The rate of new connections from one address (L-5, S4; rule 18): an
// address's bucket of https_new_conns_per_minute holds
// https_new_conn_burst connections. Past it a connection is refused busy,
// 429, saying how long to wait, newConnAnswerBurst times; past those it
// is closed unanswered, before its TLS handshake, until the buckets
// refill. Behind a proxy it does not apply.
func TestHTTPSNewConnRate(t *testing.T) {
	t.Parallel()
	// A rate so low that nothing refills while the test runs.
	const rate = 0.001
	for _, tc := range []struct {
		name     string
		burst    int
		behind   bool
		served   int // connections served
		answered int // then refused busy
	}{
		{name: "a burst of 1", burst: 1, served: 1, answered: newConnAnswerBurst},
		{name: "a burst of 3", burst: 3, served: 3, answered: newConnAnswerBurst},
		{name: "behind a proxy", burst: 1, behind: true, served: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tel, m := measured(t, false)
			cfg := Config{Telemetry: tel, Limits: Limits{HTTPSNewConnRate: rate, HTTPSNewConnBurst: tc.burst},
				AuthorizedKeys: handFile(t, bridgeLine(t, "alice", "alice"))}
			var edit func(*HTTPS)
			if tc.behind {
				edit = func(h *HTTPS) {
					h.TLS, h.Trusted, h.URLs = nil, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, []string{"https://aries.example.com"}
				}
			}
			u, pool := listenHTTPS(t, &cfg, edit)
			s, _ := newServerConfig(t, cfg, nil)
			serving(t, s)
			dial := func() (*http.Response, error) {
				if tc.behind {
					c, resp, err := wsconn.Dial(t.Context(), "ws://"+cfg.HTTPS.Listener.Addr().String()+keyproof.ConnectPath, nil, nil, 0)
					if err == nil {
						_ = c.Close()
					}
					return resp, err
				}
				c, resp, err := wsDial(t, u, pool, nil)
				if err == nil {
					_ = c.Close()
				}
				return resp, err
			}
			for i := range tc.served {
				if _, err := dial(); err != nil {
					t.Fatalf("connection %d of %d, within a burst of %d: %v", i+1, tc.served, tc.burst, err)
				}
			}
			if tc.behind {
				return
			}
			for i := range tc.answered {
				resp, err := dial()
				if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
					t.Fatalf("connection %d past a burst of %d = %v, %v; want 429", i+1, tc.burst, resp, err)
				}
				var body struct{ Error proto.Error }
				if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Error.Code != proto.CodeBusy ||
					!strings.Contains(body.Error.Fix, "wait") || !strings.Contains(body.Error.Fix, "https_new_conns_per_minute") {
					t.Errorf("the refusal past the rate: %+v, %v; want busy, with a fix to wait that names https_new_conns_per_minute", body, err)
				}
				if !resp.Close {
					t.Error("the refusal past the rate keeps its connection open; want Connection: close")
				}
			}
			// Past the answers, a connection is closed before its handshake.
			c, err := net.Dial("tcp", cfg.HTTPS.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			_ = c.SetReadDeadline(time.Now().Add(patience))
			if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil {
				t.Fatalf("a connection past the rate and its answers was answered (%d bytes, %v), want it closed", n, err)
			}
			checkSoon(t, m, []want{
				{"aries.limit.refusals", []string{"limit", "https_new_conns_per_minute"}, float64(tc.answered + 1)},
				{"aries.https.connections.refused", []string{"reason", "limit"}, 1},
			})
		})
	}
}
