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

// An address past its rate is served again once its bucket refills, by
// the server's clock; and Prune lets go of the buckets that are full.
func TestHTTPSNewConnRateRefills(t *testing.T) {
	t.Parallel()
	// One connection a minute, two at once.
	cfg := Config{Limits: Limits{HTTPSNewConnRate: 1, HTTPSNewConnBurst: 2, HTTPSRateAddrs: 5}, AuthorizedKeys: handFile(t, bridgeLine(t, "alice", "alice"))}
	u, pool := listenHTTPS(t, &cfg, nil)
	s, _ := newServerConfig(t, cfg, nil)
	if s.newConns.max != 5 || s.newConnAnswers.max != 5 {
		t.Fatalf("https_rate_addrs_per_server of 5 caps the buckets at %d and the answers at %d, want 5", s.newConns.max, s.newConnAnswers.max)
	}
	clk := newClock()
	s.now = clk.now
	serving(t, s)
	dial := func() (int, error) {
		c, resp, err := wsDial(t, u, pool, nil)
		if err == nil {
			_ = c.Close()
			return http.StatusSwitchingProtocols, nil
		}
		if resp == nil {
			return 0, err
		}
		return resp.StatusCode, err
	}
	for i := range 2 {
		if code, err := dial(); err != nil {
			t.Fatalf("connection %d of a burst of 2 = %d, %v", i+1, code, err)
		}
	}
	if code, _ := dial(); code != http.StatusTooManyRequests {
		t.Fatalf("a third connection at once = %d, want 429", code)
	}
	clk.advance(61 * time.Second)
	if code, err := dial(); err != nil {
		t.Fatalf("a connection a minute later = %d, %v; want it served", code, err)
	}
	if n := s.newConns.keys(); n != 1 {
		t.Fatalf("the buckets of new connections hold %d addresses, want 1", n)
	}
	clk.advance(3 * time.Minute) // full again
	s.Prune(t.Context())
	if n, a := s.newConns.keys(), s.newConnAnswers.keys(); n != 0 || a != 0 {
		t.Errorf("after Prune with every bucket full, %d addresses' new connections and %d's answers are held, want none", n, a)
	}
}

// New gives both maps of the rate, the new connections' and their
// answers', the cap https_rate_addrs_per_server sets, or its default.
func TestNewCapsTheRateAddrs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  int
		want int
	}{
		{name: "default", set: 0, want: 65536},
		{name: "set", set: 5, want: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, err := New(Config{Store: &fakeStore{}, Project: project, Version: "v0.2.0", ReapInterval: -1, PeerCheck: anyPeer,
				Limits: Limits{HTTPSRateAddrs: tc.set}})
			if err != nil {
				t.Fatal(err)
			}
			if s.newConns.max != tc.want || s.newConnAnswers.max != tc.want {
				t.Errorf("https_rate_addrs_per_server of %d caps the buckets at %d and the answers at %d, want %d",
					tc.set, s.newConns.max, s.newConnAnswers.max, tc.want)
			}
		})
	}
}

// keys is how many keys b holds, read under its lock.
func (b *buckets) keys() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.m)
}

// A new address while the buckets of new connections are at their cap
// is closed unanswered, as addrs_full, and takes none of the answers,
// each of which costs a handshake; an address they hold is still
// refused busy past its rate.
func TestNewConnAtTheCap(t *testing.T) {
	t.Parallel()
	clk := newClock()
	s := &Server{now: clk.now,
		newConns:       buckets{rate: 0.001, burst: 1, max: 2},
		newConnAnswers: buckets{rate: newConnAnswerRate / 60, burst: newConnAnswerBurst, max: 2}}
	a := netip.MustParseAddr
	for _, tc := range []struct {
		addr   string
		reason string
		refuse bool
	}{
		{"192.0.2.1", "", false},
		{"192.0.2.2", "", false},
		{"192.0.2.3", "addrs_full", false}, // a third address at the cap of 2
		{"192.0.2.1", "", true},            // held, past its rate: answered
	} {
		reason, refuse, _ := s.newConn(a(tc.addr))
		if reason != tc.reason || refuse != tc.refuse {
			t.Errorf("newConn(%s) = %q, refuse %v; want %q, refuse %v", tc.addr, reason, refuse, tc.reason, tc.refuse)
		}
	}
	if n := s.newConnAnswers.keys(); n != 1 {
		t.Errorf("the answers hold %d addresses, want 1: the one refused at the cap takes none", n)
	}
}

// A connection the rate refuses gives back the slot enter counted for
// it, whatever the reason.
func TestListenerGivesBackARateRefusal(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"new_conns", "addrs_full"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			l := &limitedListener{total: 1, perAddr: 1, prefixV6: 64,
				rate: func(netip.Addr) (string, bool, time.Duration) { return reason, false, 0 }}
			addr := netip.MustParseAddr("192.0.2.1")
			for i := range 2 {
				if got, _, _ := l.enter(addr); got != reason {
					t.Fatalf("enter %d = %q, want %q", i+1, got, reason)
				}
			}
			if l.n != 0 || len(l.by) != 0 {
				t.Errorf("after two connections refused %s, the listener counts %d, %v; want none", reason, l.n, l.by)
			}
		})
	}
}

// buckets.max caps the keys a bucket map holds (rule 18): a new key past
// it is refused unless full buckets can be let go of, which take tries
// at most once a second.
func TestBucketsMax(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		after time.Duration // since the held keys were last used
		ok    bool
	}{
		{name: "the held keys still in use", after: 100 * time.Millisecond, ok: false},
		{name: "the held keys full again", after: 2 * time.Second, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// A token a second, a burst of 2: one used is back in a second.
			b := &buckets{rate: 1, burst: 2, max: 2}
			for _, k := range []string{"a", "b"} {
				if ok, _ := b.take(k, start); !ok {
					t.Fatalf("key %s, under the cap, refused", k)
				}
			}
			ok, wait, full := b.takeKey("c", start.Add(tc.after))
			if ok != tc.ok {
				t.Fatalf("a third key at the cap of 2, %v later = %v, want %v", tc.after, ok, tc.ok)
			}
			if !ok && (wait != keyFullWait || !full) {
				t.Errorf("a key refused at the cap waits %v, full %v; want %v, full", wait, full, keyFullWait)
			}
			if len(b.m) > b.max {
				t.Errorf("the map holds %d keys, past its cap of %d", len(b.m), b.max)
			}
		})
	}
	t.Run("one scan a second", func(t *testing.T) {
		t.Parallel()
		b := &buckets{rate: 1, burst: 2, max: 1}
		if ok, _ := b.take("a", start); !ok {
			t.Fatal("the first key refused")
		}
		// Refused at the cap: "a" is not full yet, and the scan is spent.
		if ok, _ := b.take("b", start.Add(500*time.Millisecond)); ok {
			t.Fatal("a second key at a cap of 1 was taken while the first was in use")
		}
		// "a" is full now, but the next scan is not due until a second
		// after the last.
		if ok, _ := b.take("c", start.Add(1200*time.Millisecond)); ok {
			t.Error("a key was taken by a second scan within a second of the first")
		}
		if ok, _ := b.take("d", start.Add(1600*time.Millisecond)); !ok {
			t.Error("a key a second after the last scan, the held key full, was refused")
		}
	})
}
