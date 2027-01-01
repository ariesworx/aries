package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/dpop"
	"github.com/ariesworx/aries/internal/keyproof"
	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/telemetry"
	"github.com/ariesworx/aries/internal/wsconn"
)

// HTTPS configures the HTTPS listener (transport.md §4): the transport a
// fresh server serves. Its paths are two, and nothing else is served
// (everything else is 404):
//
//   - GET /.well-known/aries, what a client may know before it signs in:
//     the server's version, the transports on, and how one signs in. No
//     principal and no secret.
//   - GET /v1/connect, a WebSocket (internal/wsconn) that carries the
//     protocol's frames. Before its hello, the connection proves it holds
//     a key the server knows (internal/keyproof); the server then hands
//     it, in this process, to the handler the socket's connections have,
//     with the principal and the key in place of a bridge frame. From the
//     hello on it is served as any connection is: the session, its
//     watchers, the limits per principal and the close when access ends
//     are the same code.
//
// Nothing the request says of where it came from is trusted: not Host,
// not X-Forwarded-*. A key proof names the server's URL as the client
// has it, which must be one of URLs.
type HTTPS struct {
	// Listener accepts the listener's TCP connections. Serve closes it
	// when it returns.
	Listener net.Listener
	// TLS is the listener's TLS: the certificate, from files or ACME,
	// and TLS 1.2 or 1.3 at least. HTTP/2 is offered beside HTTP/1.1, for
	// everything but the WebSocket, which is HTTP/1.1's. Nil serves plain
	// HTTP behind a proxy that terminates TLS, which Trusted must name.
	TLS *tls.Config
	// Trusted are the addresses that may connect when TLS is nil: the
	// proxy's. A connection from any other is closed unanswered. The
	// limits per address then do not apply, since every connection is
	// the proxy's.
	Trusted []netip.Prefix
	// URLs are the server's public URLs, https://HOST[:PORT][/PATH]:
	// what clients have in server.url, and what a key proof must name.
	// At least one. A proxy that serves Aries under a path strips it.
	URLs []string
	// Mode names the TLS mode for the status report and the log: acme,
	// files or proxy. Empty says files with TLS, and proxy without.
	Mode string
	// KeyExchange is https: tls: key_exchange, any or hybrid, for the
	// status report (docs/design/pqc.md §5.3); empty behind a proxy.
	KeyExchange string
	// NotAfter, when set, says when the certificate served ends, for the
	// status report; the zero time when that is not known.
	NotAfter func() time.Time
	// Ping is how often the server pings a WebSocket, so that the proxies
	// on its way keep a connection with nothing to say: 25 seconds by
	// default, under the 60 seconds proxies commonly allow. idle_timeout
	// counts frames, not pings.
	Ping time.Duration
	// Keys finds whose a public key is: the principal, and the key's
	// fingerprint when the control store holds the key, which the
	// connection is then checked against as one from the keys file is.
	// Nil looks where sshd would ([Server.keyOwner]); a test's world sets
	// its own, as its SSH server has.
	Keys func(ssh.PublicKey) (principal, fingerprint string, ok bool)
	// Exporter reads the tls-exporter a key proof on r is bound to, where
	// TLS is set. Nil reads r's own TLS session, as ariesd does; a test's
	// world sets its own, as its front terminates the client's TLS and
	// stands for a network with no one between.
	Exporter func(r *http.Request) ([]byte, error)
	// RefuseKeyProofV1 refuses the key proof of protocol 8's aries
	// (https: refuse_key_proof_v1), whose transcript binds nothing of the
	// TLS session: until it is set, a relay with a certificate the
	// client trusts can still take a v1 proof from a client of protocol
	// 8 (keyproof's doc). This aries never signs one.
	RefuseKeyProofV1 bool
}

// DefaultPing is how often an HTTPS connection is pinged by default.
const DefaultPing = 25 * time.Second

// maxProofMessage bounds a message of the key proof: an offer of
// keyproof.MaxKeys keys of RSA 16384 at most fits.
const maxProofMessage = 64 << 10

// shutdownWait bounds how long the plain requests in flight have when
// the listener stops. A request still reading its headers or its body
// does not have it (web.stop).
const shutdownWait = 5 * time.Second

// check refuses a listener New could not serve safely, and normalizes
// URLs.
func (h *HTTPS) check() error {
	switch {
	case h.Listener == nil:
		return errors.New("the HTTPS listener has no listener")
	case len(h.URLs) == 0:
		return errors.New("the HTTPS listener has no URL; fix: set https: public_urls: to the URLs clients use")
	case h.TLS == nil && len(h.Trusted) == 0:
		return errors.New("an HTTPS listener without TLS, behind a proxy, needs the proxy's addresses; fix: list them under trusted in https: tls: proxy: in ariesd's config")
	}
	for i, u := range h.URLs {
		n, err := keyproof.NormalizeURL(u)
		if err != nil {
			return fmt.Errorf("https: public_urls: %w", err)
		}
		h.URLs[i] = n
	}
	if h.Ping <= 0 {
		h.Ping = DefaultPing
	}
	if h.Mode == "" {
		h.Mode = map[bool]string{true: "files", false: "proxy"}[h.TLS != nil]
	}
	return nil
}

// web is the listener as Serve runs it: the server, and the WebSockets
// it has taken over from net/http, which net/http no longer tracks.
type web struct {
	s   *Server
	h   *HTTPS
	ctx context.Context

	mu      sync.Mutex
	closing bool
	conns   map[*wsconn.Conn]struct{}
	wg      sync.WaitGroup

	// plain is every connection net/http still serves that is not idle:
	// new (its TLS handshake or its first request's headers) or active
	// (a request in flight), and whether it speaks HTTP/2. streams is
	// every HTTP/2 request whose handler runs. stopping is set when the
	// listener stops.
	plain    map[net.Conn]bool
	streams  map[*http.ResponseController]struct{}
	stopping bool
}

// serveHTTPS serves the HTTPS listener until ctx is done, then stops
// taking connections, ends every read of a request's headers or body
// (web.stop), gives the plain requests in flight shutdownWait to answer,
// closes every WebSocket and waits for its handler. It returns an error
// only when the listener failed.
func (s *Server) serveHTTPS(ctx context.Context) error {
	h := s.cfg.HTTPS
	lim := s.cfg.Limits
	w := &web{s: s, h: h, ctx: ctx, conns: map[*wsconn.Conn]struct{}{},
		plain: map[net.Conn]bool{}, streams: map[*http.ResponseController]struct{}{}}
	l := &limitedListener{Listener: h.Listener, total: lim.HTTPSConns, perAddr: lim.HTTPSConnsPerAddr, prefixV6: lim.HTTPSAddrPrefixV6, trusted: h.Trusted, tel: s.cfg.Telemetry,
		refused: func(addr netip.Addr, reason string) { w.refused(ctx, addr, reason) }, rate: s.newConn}
	srv := &http.Server{
		Handler:           w.handler(),
		ReadHeaderTimeout: time.Duration(lim.HTTPSHeaderTimeout),
		MaxHeaderBytes:    lim.HTTPSHeaderBytes,
		// A connection kept alive has as long for its next request's
		// headers as a new one has: an idle one holds a place in
		// https_conns_per_addr and https_conns_per_server for no traffic.
		IdleTimeout: time.Duration(lim.HTTPSHeaderTimeout),
		// What net/http would print is a scanner's failed handshake or a
		// client's malformed request: noise, with text that is the
		// peer's, so none of it reaches the log.
		ErrorLog:    log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return ctx },
		ConnContext: limitedContext,
		ConnState: func(c net.Conn, st http.ConnState) {
			countTLSFailure(s.cfg.Telemetry, c, st)
			w.connState(c, st)
		},
	}
	if h.TLS != nil {
		srv.TLSConfig = withGroupCount(h.TLS, s.cfg.Telemetry, &s.tlsGroups)
	}
	errc := make(chan error, 1)
	go func() {
		if h.TLS != nil {
			errc <- srv.ServeTLS(l, "", "")
			return
		}
		errc <- srv.Serve(l)
	}()
	s.cfg.Logger.InfoContext(ctx, "HTTPS listener serving", "event", logs.HTTPSListening, "addr", h.Listener.Addr().String(),
		"mode", h.Mode, "urls", strings.Join(h.URLs, " "))
	var failed error
	select {
	case <-ctx.Done():
		w.stop()
		sctx, cancel := context.WithTimeout(context.Background(), shutdownWait)
		_ = srv.Shutdown(sctx)
		cancel()
		_ = srv.Close()
		<-errc
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			failed = fmt.Errorf("the HTTPS listener stopped: %w", err)
			s.cfg.Logger.ErrorContext(ctx, "HTTPS listener stopped", "event", logs.HTTPSStopped, "err", err)
		}
		_ = srv.Close()
	}
	// net/http closes a listener it has started on; one it stopped
	// before it started on is closed here.
	_ = h.Listener.Close()
	w.closeAll()
	return failed
}

// tlsGroups counts TLS handshakes the HTTPS listener completed: those
// that negotiated a post-quantum hybrid, and the classical rest, which a
// hybrid-only listener would refuse (docs/design/pqc.md §5.2).
type tlsGroups struct {
	hybrid, classical atomic.Int64
}

// withGroupCount is cfg, cloned, counting each handshake that reaches
// verification by its group: in tel (HTTPSTLSHandshakes) and in g.
// VerifyConnection runs before the client's Finished, so a handshake
// that fails after it is counted here and in HTTPSTLSFailures too. A
// resumed handshake counts, as it negotiates a key exchange of its own
// in TLS 1.3.
func withGroupCount(cfg *tls.Config, tel *telemetry.Telemetry, g *tlsGroups) *tls.Config {
	out := cfg.Clone()
	next := cfg.VerifyConnection
	out.VerifyConnection = func(cs tls.ConnectionState) error {
		if next != nil {
			if err := next(cs); err != nil {
				return err
			}
		}
		group := telemetry.Group(cs.CurveID.String())
		tel.Count(telemetry.HTTPSTLSHandshakes, group)
		if telemetry.HybridGroup(group) {
			g.hybrid.Add(1)
		} else {
			g.classical.Add(1)
		}
		return nil
	}
	return out
}

// countTLSFailure counts a connection net/http closed before its TLS
// handshake completed: a client that does not trust the certificate, a
// scanner, plain HTTP to the port. Nothing of the peer's is recorded,
// as nothing of it is logged (ErrorLog). A connection net/http hands
// over (a WebSocket) completed its handshake, and is never closed here.
func countTLSFailure(tel *telemetry.Telemetry, c net.Conn, st http.ConnState) {
	if tc, ok := c.(*tls.Conn); ok && st == http.StateClosed && !tc.ConnectionState().HandshakeComplete {
		tel.Count(telemetry.HTTPSTLSFailures)
	}
}

// handler routes the listener's two paths, and answers 404 for every
// other; every response says to use HTTPS only (HSTS), and a request's
// body is bounded.
func (w *web) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/aries", w.wellKnown)
	mux.HandleFunc("GET "+keyproof.ConnectPath, w.connect)
	if w.s.auth != nil {
		w.s.auth.routes(mux)
	}
	mux.HandleFunc("/", func(rw http.ResponseWriter, _ *http.Request) {
		writeRefusal(rw, http.StatusNotFound, proto.Errf(proto.CodeNotFound, "aries connects to "+keyproof.ConnectPath+"; check server.url in .aries.yaml",
			"nothing is served at this path"))
	})
	body := int64(w.s.cfg.Limits.HTTPSBodyBytes)
	bodyTimeout := time.Duration(w.s.cfg.Limits.HTTPSBodyTimeout)
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Strict-Transport-Security", "max-age=31536000")
		rw.Header().Set("X-Content-Type-Options", "nosniff")
		rw.Header().Set("Cache-Control", "no-store")
		if wait, ok := r.Context().Value(newConnWait{}).(time.Duration); ok {
			// A connection past its address's rate, answered: every
			// request on it is refused, and an HTTP/1.1 one is closed.
			// HTTP/2 ignores Connection: close and cannot be hijacked,
			// so an HTTP/2 connection stays open, each request refused,
			// until https_header_timeout idles it out, holding its place
			// in https_conns_per_addr meanwhile. aries's WebSocket is
			// HTTP/1.1 (wsconn), so only another client meets that.
			if r.ProtoMajor == 1 {
				rw.Header().Set("Connection", "close")
			}
			writeRefusal(rw, http.StatusTooManyRequests, proto.Errf(proto.CodeBusy,
				fmt.Sprintf("wait %s and retry; this address opens connections faster than https_new_conns_per_minute allows: run fewer aries commands at once, or ask the server's operator to raise it", wait),
				"too many new connections from this address"))
			return
		}
		r.Body = http.MaxBytesReader(rw, r.Body, body)
		// The headers are in; the body, which net/http reads even when
		// the handler does not (to reuse the connection), has this long.
		// A WebSocket's upgrade clears the deadline (wsconn.Accept).
		// A transport that cannot set one (not the case for net/http's
		// own) is left to the idle and header bounds.
		rc := http.NewResponseController(rw)
		w.bodyDeadline(rc, r.ProtoMajor == 2, bodyTimeout)
		defer w.handled(rc)
		mux.ServeHTTP(rw, r)
	})
}

// WellKnown is what GET /.well-known/aries answers: the server's
// version, the transports on, the ways to sign in ("key", the proof by
// an SSH key, "signin", a sign-in at a provider, and "workload", a
// workload's token exchanged), the providers, the workload providers,
// and the algorithms of the DPoP proofs a sign-in may make, the one
// preferred first. A server older than ES384 sends no dpop_algs, and an
// aries reading none makes a P-256 key (ES256).
type WellKnown struct {
	Version    string         `json:"version"`
	Transports []string       `json:"transports"`
	Auth       []string       `json:"auth"`
	Providers  []WellProvider `json:"providers,omitempty"`
	Workloads  []WellWorkload `json:"workloads,omitempty"`
	DPoPAlgs   []string       `json:"dpop_algs,omitempty"`
}

// WellWorkload is a workload provider a service principal may sign in
// from: its name and kind, the audience a job asks its platform for,
// and whether the audience is bound to the job's key, as
// AUDIENCE/n/THUMBPRINT.
type WellWorkload struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Audience string `json:"audience"`
	Bound    bool   `json:"bound"`
}

// WellProvider is a provider a person may sign in at: its name in the
// server's settings, and its kind.
type WellProvider struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// wellKnown answers GET /.well-known/aries.
func (w *web) wellKnown(rw http.ResponseWriter, _ *http.Request) {
	out := WellKnown{Version: w.s.cfg.Version, Transports: w.s.transports(), Auth: []string{"key"}}
	if a := w.s.auth; a != nil && a.signsInPeople() {
		out.Auth = append(out.Auth, "signin")
		for _, name := range a.names {
			out.Providers = append(out.Providers, WellProvider{Name: name, Kind: a.providers[name].Kind()})
		}
	}
	if a := w.s.auth; a != nil && a.workload != nil {
		out.Auth = append(out.Auth, "workload")
		for _, p := range a.workload.Providers {
			out.Workloads = append(out.Workloads, WellWorkload{Name: p.Name(), Kind: p.Kind(), Audience: p.Audience(), Bound: p.Bound()})
		}
	}
	if w.s.auth != nil {
		out.DPoPAlgs = dpop.Algs(w.s.cfg.LegacySigning)
	}
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(out)
}

// transports names the transports the server serves, HTTPS first.
func (s *Server) transports() []string {
	var out []string
	if s.cfg.HTTPS != nil {
		out = append(out, TransportHTTPS)
	}
	if !s.cfg.NoSSH {
		out = append(out, TransportSSH)
	}
	return out
}

// writeRefusal answers with status and e, as {"error": …} in the form
// the protocol gives a refusal, which aries prints as it prints a
// refused welcome.
func writeRefusal(rw http.ResponseWriter, status int, e *proto.Error) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(struct {
		Error *proto.Error `json:"error"`
	}{e})
}

// connect serves GET /v1/connect: it refuses a browser and an address
// past its failures, upgrades, runs the key proof, and hands the
// connection to the server.
func (w *web) connect(rw http.ResponseWriter, r *http.Request) {
	addr := peerAddr(r.RemoteAddr)
	key := w.s.bucketOf(r.RemoteAddr).String()
	behind := w.h.TLS == nil
	tel := w.s.cfg.Telemetry
	// A page in a person's browser could open this WebSocket; a browser
	// always says the page's origin, and aries never sends one. No
	// cookie or header a browser holds signs in here, so this is
	// defense in depth.
	if r.Header.Get("Origin") != "" {
		tel.Count(telemetry.HTTPSUpgrades, telemetry.UpgradeRefused, telemetry.UpgradeOrigin)
		w.refused(r.Context(), addr, "origin")
		writeRefusal(rw, http.StatusForbidden, proto.Errf(proto.CodeForbidden,
			"connect with aries, which sends no Origin; a browser cannot connect here",
			"a request from a browser's page is not served"))
		return
	}
	if !behind {
		if ok, wait := w.s.authFails.has(key, w.s.now()); !ok {
			tel.Count(telemetry.HTTPSUpgrades, telemetry.UpgradeRefused, telemetry.UpgradeAuthFailures)
			tel.Count(telemetry.LimitRefusals, telemetry.LimitAuthFailures)
			w.refused(r.Context(), addr, "auth_failures")
			writeRefusal(rw, http.StatusTooManyRequests, proto.Errf(proto.CodeBusy,
				fmt.Sprintf("wait %s and retry with a key the server knows; `aries whoami` says which key aries offers", wait),
				"too many refused sign-ins from this address"))
			return
		}
	}
	// A sign-in's token, with its DPoP proof, is checked before the
	// upgrade (transport.md §5.4), and refused with a 401 aries reads as
	// it reads a refused welcome; a connection that brings none proves a
	// key after the upgrade.
	var in *signedIn
	var given *proto.Frame
	if r.Header.Get("Authorization") != "" {
		var perr *proto.Error
		var reason string
		if w.s.auth == nil {
			perr, reason = proto.Errf(proto.CodeAuth, "sign in with a key: unset the sign-in with `aries logout`, or ask the server's operator to set up login:",
				"this server signs no one in at a provider"), telemetry.TokenNoLogin
		} else {
			given, in, perr, reason = w.s.auth.admit(r)
		}
		// Counted before the refusal or the upgrade is answered, as a
		// key proof is.
		if perr != nil {
			tel.Count(telemetry.HTTPSTokens, reason)
			tel.Count(telemetry.HTTPSUpgrades, telemetry.UpgradeRefused, telemetry.UpgradeToken)
			w.refused(r.Context(), addr, reason)
			if !behind && perr.Code == proto.CodeAuth {
				w.s.authFails.take(key, w.s.now())
			}
			rw.Header().Set("WWW-Authenticate", `DPoP algs="`+strings.Join(dpop.Algs(w.s.cfg.LegacySigning), " ")+`", error="invalid_token"`)
			status := http.StatusUnauthorized
			if perr.Code == proto.CodeBusy {
				status = http.StatusServiceUnavailable
			}
			writeRefusal(rw, status, perr)
			return
		}
		tel.Count(telemetry.HTTPSTokens, telemetry.ResultOK)
	}
	lim := w.s.cfg.Limits
	c, err := wsconn.Accept(rw, r, lim.WSMessageBytes)
	if err != nil {
		tel.Count(telemetry.HTTPSUpgrades, telemetry.UpgradeRefused, telemetry.UpgradeBadRequest)
		return // Accept answered 400
	}
	tel.Count(telemetry.HTTPSUpgrades, telemetry.ResultOK, telemetry.ReasonNone)
	if !w.track(c) {
		_ = c.Close()
		return
	}
	defer w.untrack(c)
	var perr *proto.Error
	var reason string
	if in == nil {
		given, perr, reason = w.prove(c, w.exporter(r))
		// Counted before the refusal or the welcome is written, so that a
		// client that has read either finds it counted.
		switch {
		case perr != nil:
			tel.Count(telemetry.HTTPSKeyProofs, reason)
		case given == nil:
			tel.Count(telemetry.HTTPSKeyProofs, telemetry.ResultFailed)
		default:
			tel.Count(telemetry.HTTPSKeyProofs, telemetry.ResultOK)
		}
	}
	if perr != nil {
		w.refused(r.Context(), addr, reason)
		if reason == "unknown_key" || reason == "bad_proof" || reason == "url" {
			if !behind {
				w.s.authFails.take(key, w.s.now())
			}
		}
		b, _ := json.Marshal(&proto.Frame{T: proto.FrameWelcome, Version: w.s.cfg.Version, Min: w.s.cfg.ProtoMin, Max: w.s.cfg.ProtoMax, Err: perr})
		_ = c.Write(append(b, '\n'))
		drain(c)
		_ = c.Close()
		return
	}
	if given == nil {
		_ = c.Close() // the client left, or said nothing in time
		return
	}
	done := make(chan struct{})
	var pings sync.WaitGroup
	pings.Go(func() {
		t := time.NewTicker(w.h.Ping)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if c.Ping() != nil {
					return
				}
			}
		}
	})
	w.s.serveConn(w.ctx, wsconn.Stream(c), given, in)
	drain(c)
	// Closing first ends a ping stuck behind a peer that reads nothing.
	_ = c.Close()
	close(done)
	pings.Wait()
}

// inspectedFix is the fix of a proof refused for its TLS session: the
// client's key is right, but it signed for another TLS session than the
// server's end of this one, which is what something that terminates
// TLS between them makes it do.
const inspectedFix = "something between you and the server terminates TLS, such as a proxy that inspects TLS: connect where nothing inspects it, or have the server's name exempted from inspection, or use SSH where the server has it (ARIES_TRANSPORT=ssh); if nothing should stand between, do not connect"

// exporter is the tls-exporter of r's TLS session where ariesd
// terminates TLS, and nil where it does not or the session exports none.
func (w *web) exporter(r *http.Request) []byte {
	if w.h.TLS == nil {
		return nil
	}
	read := w.h.Exporter
	if read == nil {
		read = func(r *http.Request) ([]byte, error) { return keyproof.Exporter(r.TLS) }
	}
	b, err := read(r)
	if err != nil {
		return nil
	}
	return b
}

// prove runs the key proof on c within upgrade_timeout, bound to the
// TLS session's exporter where ariesd terminates TLS (keyproof's doc).
// It returns the bridge frame the proof makes, or a refusal with a word
// for why, or neither when the client left or said nothing in time.
func (w *web) prove(c *wsconn.Conn, exporter []byte) (*proto.Frame, *proto.Error, string) {
	_ = c.SetDeadline(time.Now().Add(time.Duration(w.s.cfg.Limits.UpgradeTimeout)))
	// A peer that has proved nothing is held to the proof's own bound,
	// not ws_message_bytes: it cannot make the server read, or hold, a
	// message of megabytes. A larger one closes the connection (1009).
	c.SetMax(maxProofMessage)
	m, err := c.Read()
	if err != nil {
		return nil, nil, ""
	}
	offer, err := keyproof.ParseOffer(m)
	if err != nil {
		return nil, proto.Errf(proto.CodeInvalid, proto.FixUpgrade+" aries to match the server: over HTTPS it proves its key before the hello",
			fmt.Sprintf("expected the key proof: %v", err)), "invalid"
	}
	if !slices.Contains(w.h.URLs, offer.URL) {
		return nil, proto.Errf(proto.CodeAuth, fmt.Sprintf("set server.url in .aries.yaml to %s", w.h.URLs[0]),
			fmt.Sprintf("this server is not %s, so a key proof for it is refused", offer.URL)), "url"
	}
	key, principal, fingerprint := -1, "", ""
	// A key of a type the server does not take (keys: accept:, or a
	// security key past SecurityKeysEnd), the store's or the
	// hand-maintained file's, is passed over, as the keys file leaves the
	// store's out, and told so once proved, as an ended key is, should no
	// other key be taken.
	var refusedType *proto.Error
	refusedAt, now := -1, w.s.storeNow()
	for i, k := range offer.Keys {
		if p, fp, ok := w.s.keyOwner(k); ok {
			if perr := w.s.keyTypeRefusal(k.Type(), now); perr != nil {
				if refusedAt < 0 {
					refusedAt, refusedType = i, perr
				}
				continue
			}
			key, principal, fingerprint = i, p, fp
			break
		}
	}
	// A disabled principal's key is known, and refused as theirs once
	// proved: not as an unknown key, which the address is charged for.
	disabled := false
	for i := 0; key < 0 && i < len(offer.Keys); i++ {
		if p, ok := w.s.disabledOwner(offer.Keys[i]); ok {
			key, principal, disabled = i, p, true
		}
	}
	// A key past its end proves nothing (decision 89), and is told so
	// once proved, as a disabled principal's is: its public key is no
	// secret, and an unproved offer learns neither whose it was nor when
	// it ended.
	var ended *proto.Error
	for i := 0; key < 0 && i < len(offer.Keys); i++ {
		if perr := w.s.endedKey(offer.Keys[i]); perr != nil {
			key, ended = i, perr
		}
	}
	if key >= 0 {
		refusedType = nil
	} else if refusedAt >= 0 {
		key = refusedAt
	}
	if key < 0 {
		return nil, proto.Errf(proto.CodeAuth,
			"send your public key to the aries admin, who adds it with `aries admin key add NAME FILE.pub`; `aries whoami` lists the keys aries offers",
			fmt.Sprintf("the server knows none of the keys offered (%d)", len(offer.Keys))), "unknown_key"
	}
	// Where ariesd terminates TLS, the proof is bound to the session's
	// exporter, which the client reads from its end. Should the session
	// export none (TLS 1.2 without the extended master secret, which no
	// Go client leaves out), the challenge still asks for it and no v2
	// proof verifies: asking for none would let a relay ask the same.
	bind := keyproof.BindNone
	if w.h.TLS != nil {
		bind = keyproof.BindTLSExporter
	}
	nonce := keyproof.NewNonce()
	if err := c.Write(keyproof.NewChallenge(key, nonce, bind)); err != nil {
		return nil, nil, ""
	}
	if m, err = c.Read(); err != nil {
		return nil, nil, ""
	}
	proof, err := keyproof.ParseProof(m)
	if err != nil {
		return nil, proto.Errf(proto.CodeInvalid, proto.FixUpgrade+" aries to match the server", fmt.Sprintf("expected the key proof: %v", err)), "invalid"
	}
	if perr, reason := w.verify(offer, key, nonce, bind, exporter, proof); perr != nil {
		return nil, perr, reason
	}
	if disabled {
		return nil, disabledErr(principal), telemetry.ProofDisabled
	}
	if ended != nil {
		return nil, ended, telemetry.ProofKeyEnded
	}
	if refusedType != nil {
		return nil, refusedType, telemetry.ProofKeyType
	}
	_ = c.SetDeadline(time.Time{})
	c.SetMax(w.s.cfg.Limits.WSMessageBytes)
	// A write that waits this long on a client that reads nothing ends
	// the connection, rather than holding it and its slot for ever.
	c.SetWriteTimeout(time.Duration(w.s.cfg.Limits.WSWriteTimeout))
	return &proto.Frame{T: proto.FrameBridge, Principal: principal, Key: fingerprint}, nil, ""
}

// verify checks proof, by the offer's key at index key, of nonce,
// against the binding the challenge asked for and the server's exporter
// of the session (nil where it has none). A v1 proof binds nothing, and
// is taken from protocol 8's aries until refuse_key_proof_v1; a v2
// proof must be bound where bind asks, and unbound where it does not.
// A v2 proof that verifies only unbound, where the server asked for a
// binding, was made by a client whose challenge someone changed: both
// that and a proof of another session are refused with inspectedFix.
func (w *web) verify(offer keyproof.Offer, key int, nonce []byte, bind string, exporter []byte, proof keyproof.Proof) (*proto.Error, string) {
	pub := offer.Keys[key]
	badKey := proto.Errf(proto.CodeAuth, "check that the key file aries reads is the private half of the key it offers; `aries whoami` names it",
		"the key proof does not verify")
	if proof.V == 1 {
		if w.h.RefuseKeyProofV1 {
			return proto.Errf(proto.CodeVersion, "upgrade this client: run `aries upgrade`, or install the latest release (docs/install.md), then restart any agent that runs `aries mcp`",
				"this server takes only a key proof bound to the TLS session, which aries signs from protocol 9 on"), telemetry.ProofInvalid
		}
		if keyproof.Verify(pub, offer.URL, nonce, proof.Sig) != nil {
			return badKey, telemetry.ProofBadProof
		}
		return nil, ""
	}
	if bind == keyproof.BindNone {
		if keyproof.VerifyV2(pub, offer.URL, nonce, nil, proof.Sig) != nil {
			return badKey, telemetry.ProofBadProof
		}
		return nil, ""
	}
	if exporter != nil && keyproof.VerifyV2(pub, offer.URL, nonce, exporter, proof.Sig) == nil {
		return nil, ""
	}
	switch {
	case keyproof.VerifyV2(pub, offer.URL, nonce, nil, proof.Sig) == nil:
		return proto.Errf(proto.CodeAuth, inspectedFix,
			"the key proof is bound to no TLS session: someone between you and the server changed the server's challenge"), telemetry.ProofBadProof
	case exporter == nil:
		return proto.Errf(proto.CodeAuth, "connect with TLS 1.3, or TLS 1.2 with the extended master secret, as aries does; "+inspectedFix,
			"this TLS session exports no channel binding, so no key proof can be bound to it"), telemetry.ProofBadProof
	}
	return proto.Errf(proto.CodeAuth, "check that the key file aries reads is the private half of the key it offers (`aries whoami` names it); if it is, "+inspectedFix,
		"the key proof does not verify for this TLS session"), telemetry.ProofBadProof
}

// keyOwner finds whose pub is as sshd would take it (decision 26): by
// the control store's key, unless the hand-maintained authorized_keys
// file gives the key to another principal; else by a line of that file
// that forces the bridge. The fingerprint is returned only for the
// store's key, which the handshake checks and whose removal closes the
// connection, as for a line of the keys file. A reserved principal, or
// a name no principal may have, is no one's.
func (s *Server) keyOwner(pub ssh.PublicKey) (principal, fingerprint string, ok bool) {
	if s.cfg.HTTPS != nil && s.cfg.HTTPS.Keys != nil {
		return s.cfg.HTTPS.Keys(pub)
	}
	valid := func(p string) bool { return PrincipalPattern.MatchString(p) && !store.Reserved(p) }
	fp := ssh.FingerprintSHA256(pub)
	if s.cfg.Control != nil {
		owner, byHand := s.handOwner(fp)
		if p, key, ok := s.cfg.Control.AuthorizedKey(fp); ok && (!byHand || owner == p) && valid(p) {
			if stored, err := publicKey(key); err == nil && bytes.Equal(stored.Marshal(), pub.Marshal()) {
				return p, fp, true
			}
		}
	}
	if p, ok := s.handBridgeOwner(fp); ok && valid(p) {
		return p, "", true
	}
	return "", "", false
}

// disabledOwner finds the disabled principal whose key of the control
// store pub is, as keyOwner finds an active one: unless the
// hand-maintained authorized_keys file gives the key to another
// principal. It asks the control store whether or not HTTPS.Keys is
// set: sshd, which that mirrors, has no line for such a key at all.
func (s *Server) disabledOwner(pub ssh.PublicKey) (principal string, ok bool) {
	if s.cfg.Control == nil {
		return "", false
	}
	fp := ssh.FingerprintSHA256(pub)
	p, key, ok := s.cfg.Control.DisabledKey(fp)
	if !ok {
		return "", false
	}
	if owner, byHand := s.handOwner(fp); byHand && owner != p {
		return "", false
	}
	if stored, err := publicKey(key); err != nil || !bytes.Equal(stored.Marshal(), pub.Marshal()) {
		return "", false
	}
	return p, true
}

// refused logs a connection refused before its hello, sampled per
// address and reason (behind a proxy every peer is the proxy, and one
// kind of refusal must not hide another), and counts it.
func (w *web) refused(ctx context.Context, addr netip.Addr, reason string) {
	w.s.refusals.line(ctx, w.s.cfg.Logger, "https:"+reason+"/"+addr.String(), w.s.now(), slog.LevelInfo, logs.HTTPSRefused,
		"HTTPS connection refused", "reason", reason, "addr", addr.String())
}

// track adds c to the WebSockets the listener holds, unless it is
// stopping.
func (w *web) track(c *wsconn.Conn) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closing {
		return false
	}
	w.conns[c] = struct{}{}
	w.wg.Add(1)
	return true
}

// untrack removes c once its handler is done.
func (w *web) untrack(c *wsconn.Conn) {
	w.mu.Lock()
	delete(w.conns, c)
	w.mu.Unlock()
	w.wg.Done()
}

// connState keeps plain: the connections stop must reach. One that
// speaks HTTP/2 is known once it is active, its handshake done.
func (w *web) connState(c net.Conn, st http.ConnState) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch st {
	case http.StateNew:
		w.plain[c] = false
	case http.StateActive:
		tc, ok := c.(*tls.Conn)
		h2 := ok && tc.ConnectionState().NegotiatedProtocol == "h2"
		w.plain[c] = h2
		if w.stopping && !h2 {
			_ = c.SetReadDeadline(time.Now())
		}
		return
	default:
		delete(w.plain, c)
		return
	}
	if w.stopping {
		_ = c.SetReadDeadline(time.Now())
	}
}

// bodyDeadline gives a request's body timeout from now, or none once
// the listener stops, under the lock stop holds, so that the deadline
// set last is the right one. An HTTP/2 request is kept in streams until
// handled.
func (w *web) bodyDeadline(rc *http.ResponseController, h2 bool, timeout time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := time.Now()
	if !w.stopping {
		d = d.Add(timeout)
	}
	_ = rc.SetReadDeadline(d)
	if h2 {
		w.streams[rc] = struct{}{}
	}
}

// handled forgets a request whose handler returns: its controller may
// not be used after.
func (w *web) handled(rc *http.ResponseController) {
	w.mu.Lock()
	delete(w.streams, rc)
	w.mu.Unlock()
}

// stop ends, at once, every read of a request's headers or body on the
// listener, and of any that begins later. Such a request has proved
// nothing, and one held open (headers in, the body slow or never sent)
// would hold every stop or restart of ariesd for shutdownWait. A
// handler whose request is in still runs and answers under
// shutdownWait: a read deadline does not touch its writes, and what it
// would lose, the context net/http cancels when the peer is gone, is
// ctx, already done. An HTTP/1.1 connection carries one request at a
// time, and is reached as a whole; an HTTP/2 one carries many, so each
// of its requests is reached alone (net/http answers an HTTP/2 request
// without its body once its handler returns), and its other streams
// keep their answers.
func (w *web) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopping = true
	now := time.Now()
	for c, h2 := range w.plain {
		if !h2 {
			_ = c.SetReadDeadline(now)
		}
	}
	for rc := range w.streams {
		_ = rc.SetReadDeadline(now)
	}
}

// closeAll closes every WebSocket and waits for their handlers. track
// takes none after it.
func (w *web) closeAll() {
	w.mu.Lock()
	w.closing = true
	for c := range w.conns {
		_ = c.Close()
	}
	w.mu.Unlock()
	w.wg.Wait()
}

// peerAddr is the address of a request's peer, without its port.
func peerAddr(remote string) netip.Addr {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}

// addrBucket is the address a client's limits per address are kept
// under: an IPv4 address alone, and an IPv6 address by its first
// prefix bits (64 when prefix is 0), since a client has a whole
// network of them. The zone is dropped.
func addrBucket(a netip.Addr, prefix int) netip.Addr {
	if !a.IsValid() || a.Is4() {
		return a
	}
	p, err := a.WithZone("").Prefix(cmp.Or(prefix, DefaultLimits.HTTPSAddrPrefixV6))
	if err != nil {
		return a
	}
	return p.Addr()
}

// bucketOf is addrBucket of the peer remote names ("host:port").
func (s *Server) bucketOf(remote string) netip.Addr {
	return addrBucket(peerAddr(remote), s.cfg.Limits.HTTPSAddrPrefixV6)
}

// The refusals past Limits.HTTPSNewConnRate that are answered, busy,
// from one address: a minute's rate and a burst. Each costs a TLS
// handshake, which the rate is there to spare, so they are few: enough
// that a person behind a busy address reads why, not so many that a
// flood is answered. The rest are closed unanswered.
const newConnAnswerRate float64 = 6

const newConnAnswerBurst = 3

// newConn takes one of the new connections of key, an address's bucket
// (addrBucket). Past Limits.HTTPSNewConnRate, refuse says the connection
// is to be refused busy, its address waiting wait, while the address has
// answers left (newConnAnswerRate); with none, reason is "new_conns", to
// close it unanswered. A new address while the buckets hold as many as
// they may (buckets.max) is closed unanswered too, as "addrs_full", and
// takes nothing from the answers: an answer costs the handshake the cap
// is there to spare.
func (s *Server) newConn(key netip.Addr) (reason string, refuse bool, wait time.Duration) {
	now := s.now()
	ok, wait, full := s.newConns.takeKey(key.String(), now)
	switch {
	case ok:
		return "", false, 0
	case full:
		return "addrs_full", false, 0
	}
	if answer, _, _ := s.newConnAnswers.takeKey(key.String(), now); !answer {
		return "new_conns", false, 0
	}
	return "", true, wait
}

// newConnWait is the context key of a connection past its address's rate
// that is answered: its value is how long the address must wait.
type newConnWait struct{}

// limitedContext is the HTTPS server's ConnContext: it marks a
// connection the listener let in only to refuse.
func limitedContext(ctx context.Context, c net.Conn) context.Context {
	if tc, ok := c.(*tls.Conn); ok {
		c = tc.NetConn()
	}
	if lc, ok := c.(*limitedConn); ok && lc.refuse {
		return context.WithValue(ctx, newConnWait{}, lc.wait)
	}
	return ctx
}

// limitedListener is the HTTPS listener's own: it closes, unanswered, a
// connection past the total or its address's share, and, behind a
// proxy, one from an address it does not trust. Past its address's rate
// of new connections (rate), a connection is let in only to be refused
// busy, or closed unanswered when the address has had its answers. tel
// counts the connections it holds, and those it refuses.
type limitedListener struct {
	net.Listener
	total, perAddr int
	prefixV6       int // Limits.HTTPSAddrPrefixV6
	trusted        []netip.Prefix
	refused        func(addr netip.Addr, reason string)
	rate           func(key netip.Addr) (reason string, refuse bool, wait time.Duration) // Server.newConn
	tel            *telemetry.Telemetry

	mu sync.Mutex
	n  int
	by map[netip.Addr]int
}

func (l *limitedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		addr := peerAddr(c.RemoteAddr().String())
		reason, refuse, wait := l.enter(addr)
		if reason != "" {
			_ = c.Close()
			l.count(reason)
			l.refused(addr, reason)
			continue
		}
		if refuse {
			l.tel.Count(telemetry.LimitRefusals, telemetry.LimitHTTPSNewConns)
			l.refused(addr, "new_conns")
		}
		l.tel.Record(telemetry.HTTPSConnections, 1)
		return &limitedConn{Conn: c, l: l, addr: addr, refuse: refuse, wait: wait}, nil
	}
}

// count counts a connection enter refused for reason, and the limit it
// was past by name.
func (l *limitedListener) count(reason string) {
	switch reason {
	case "untrusted":
		l.tel.Count(telemetry.HTTPSConnectionsRefused, telemetry.ListenerUntrusted)
		return
	case "addrs_full":
		l.tel.Count(telemetry.HTTPSConnectionsRefused, telemetry.ListenerAddrsFull)
		return
	case "conns":
		l.tel.Count(telemetry.LimitRefusals, telemetry.LimitHTTPSConns)
	case "conns_per_addr":
		l.tel.Count(telemetry.LimitRefusals, telemetry.LimitHTTPSConnsPerAddr)
	case "new_conns":
		l.tel.Count(telemetry.LimitRefusals, telemetry.LimitHTTPSNewConns)
	}
	l.tel.Count(telemetry.HTTPSConnectionsRefused, telemetry.ListenerLimit)
}

// enter counts a connection from addr, or says why it is closed
// unanswered. refuse says it is counted only to be refused busy, its
// address past its rate, which it must wait wait for.
func (l *limitedListener) enter(addr netip.Addr) (reason string, refuse bool, wait time.Duration) {
	proxied := len(l.trusted) > 0
	if proxied && !slices.ContainsFunc(l.trusted, func(p netip.Prefix) bool { return p.Contains(addr) }) {
		return "untrusted", false, 0
	}
	key := addrBucket(addr, l.prefixV6)
	l.mu.Lock()
	switch {
	case l.n >= l.total:
		l.mu.Unlock()
		return "conns", false, 0
	case !proxied && l.by[key] >= l.perAddr:
		l.mu.Unlock()
		return "conns_per_addr", false, 0
	}
	if l.by == nil {
		l.by = map[netip.Addr]int{}
	}
	l.n++
	l.by[key]++
	l.mu.Unlock()
	// The rate is taken with the slot held, and outside l.mu: a bucket
	// map at its cap may scan its keys (buckets.max), which must not
	// hold up the connections that close meanwhile. A connection the
	// counts refuse takes nothing from the rate; one the rate refuses
	// gives its slot back.
	if !proxied && l.rate != nil {
		if reason, refuse, wait = l.rate(key); reason != "" {
			l.uncount(key)
			return reason, false, 0
		}
	}
	return "", refuse, wait
}

// leave uncounts a connection enter counted.
func (l *limitedListener) leave(addr netip.Addr) {
	l.tel.Record(telemetry.HTTPSConnections, -1)
	l.uncount(addrBucket(addr, l.prefixV6))
}

// uncount gives back the slot of a connection from the address key.
func (l *limitedListener) uncount(key netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n--
	if l.by[key]--; l.by[key] <= 0 {
		delete(l.by, key)
	}
}

// limitedConn is a connection limitedListener counted, until it closes.
type limitedConn struct {
	net.Conn
	l    *limitedListener
	addr netip.Addr
	once sync.Once
	// refuse marks a connection past its address's rate, let in to be
	// refused busy; wait is how long the address must wait.
	refuse bool
	wait   time.Duration
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.l.leave(c.addr) })
	return err
}

// drainTime bounds how long drain reads what a peer sent before a close.
const drainTime = time.Second

// drain reads and drops what the peer has sent and the server has not
// read, for at most drainTime, before c is closed. A refusal is often
// written before the client's next message is read (the handshake
// refuses a disabled principal before it reads the hello), and a socket
// closed with unread data sends a reset, which can discard the refusal
// before the client reads it. Read, the close is an orderly one.
func drain(c *wsconn.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(drainTime))
	for {
		if _, err := c.Read(); err != nil {
			return
		}
	}
}
