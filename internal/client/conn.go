package client

import (
	"bytes"
	"context"
	"crypto/elliptic"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/ariesworx/aries/internal/pqtls"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext"
)

// Options describe this client to the server.
type Options struct {
	// Version is the client's build version.
	Version string
	// Session is the client session id; empty lets the server assign one.
	Session string
	// Machine is this machine's name.
	Machine string
	// Harness names the agent harness, or is empty (HarnessFromEnv).
	Harness string
	// Trace is the caller's W3C trace context, sent on every request of
	// the connection whose call brings none of its own ([WithTrace]), or
	// the zero value for none (TraceFromEnv).
	Trace proto.TraceContext
	// Getenv reads SSH_AUTH_SOCK, EnvPrivateKey and EnvKeyFile, and over
	// HTTPS the proxy variables (internal/httpproxy). Default os.Getenv.
	Getenv func(string) string
	// LookupEnv reports whether a variable is set, which Getenv cannot:
	// EnvPrivateKey set to empty is not the same as unset. Nil, when
	// Getenv is also nil, is os.LookupEnv. A caller that sets Getenv
	// sets LookupEnv too when the two must agree, as the CLI does with
	// os.Getenv and os.LookupEnv; otherwise a non-empty Getenv result
	// is set and an empty one is not.
	LookupEnv func(string) (string, bool)
	// UserHomeDir finds the home directory, whose .ssh holds the default
	// identities and which "~/" in EnvKeyFile means. Default
	// os.UserHomeDir, which reads HOME, or USERPROFILE on Windows: the
	// process's environment, which no file of a repository sets.
	UserHomeDir func() (string, error)
	// Timeout bounds Dial, from connecting to the server's welcome.
	// Default 15s.
	Timeout time.Duration
	// OnPush receives the events the server pushes (after a watch call),
	// in order, on the connection's reader goroutine. It must return
	// quickly and must not call the Conn: the next response waits for it.
	OnPush func(proto.Push)
	// DataDir is the user's data directory, where `aries login` keeps a
	// sign-in (LoadSignIn). Over HTTPS a live sign-in for the server is
	// presented in place of a key. Empty looks for none.
	DataDir string
	// Now is the time a sign-in's end and a DPoP proof are taken at.
	// Default time.Now.
	Now func() time.Time
	// Warn, when set, is told of what Dial let through and a later
	// release refuses, or a profile that cannot apply: a key exchange
	// with no post-quantum hybrid under server.key_exchange: any, or
	// crypto: profile: cnsa2 over SSH (docs/design/pqc.md §5.3). It is
	// called at most once a Dial; a caller that dials again keeps it to
	// once a process ([OnceWarn]).
	Warn func(Warning)
}

// Warning is what Options.Warn is told: the transport ("https" or
// "ssh"), the key exchange negotiated as crypto/tls or SSH names it, the
// crypto: profile that cannot apply when that is the warning, and the
// line a person reads, which ends with its fix and names the server.
// A log takes the fields and leaves Text, the server's host among it,
// to a person's terminal.
type Warning struct {
	Transport, KeyExchange, Profile string
	// Server is where the config says the server is (a URL's host and
	// port, or SSH's address): what a once-a-day record is keyed by,
	// never for a log.
	Server string
	Text   string
}

// OnceWarn is an Options.Warn that writes to w, after "aries: ", the
// first warning's text it is given, and drops the rest.
func OnceWarn(w io.Writer) func(Warning) {
	var once sync.Once
	return func(wn Warning) { once.Do(func() { _, _ = fmt.Fprintf(w, "aries: %s\n", wn.Text) }) }
}

// warn tells opts.Warn of w, when it is set.
func (opts Options) warn(w Warning) {
	if opts.Warn != nil {
		opts.Warn(w)
	}
}

// Conn is one session with ariesd. Calls are serialized. A reader
// goroutine reads every frame the server sends: responses go to the call
// waiting for them, pushed events to Options.OnPush, and frame types it
// does not know are skipped.
type Conn struct {
	// Welcome is the server's handshake reply.
	Welcome proto.Frame
	// key is the key that signed in (Key), and skipped the default
	// identity files that could not be used (SkippedKeys).
	key     KeyInfo
	skipped []string
	// signIn is the sign-in presented in place of a key, without its
	// key, or nil.
	signIn *SignIn

	ssh   *ssh.Client
	sess  *ssh.Session
	stdin io.WriteCloser
	// overHTTPS says the connection is a WebSocket (https.go), for the
	// words of a failure: there is no sshd and no bridge on its way.
	overHTTPS bool
	// keyExchange is the key exchange the connection negotiated: TLS's
	// group, or SSH's exchange (KeyExchange).
	keyExchange string
	// kexNotice is the key exchange's warning, or "" (kexWarning), which
	// Notices gives prime.
	kexNotice string
	// legacyNotice is what crypto: legacy_signing: allow let this
	// connection take, an Ed25519 or P-256 host key or a P-256 DPoP key,
	// or "" (legacyWarning).
	legacyNotice string
	enc          *proto.Encoder
	dec          *proto.Decoder
	stderr       *capBuffer
	// kill closes the transport, ending the reader and any call.
	kill   func() error
	onPush func(proto.Push)
	// trace goes on every request whose call has none of its own
	// (Options.Trace).
	trace proto.TraceContext

	res     chan *proto.Frame // responses, from the reader to Call
	done    chan struct{}     // closed when the reader stops
	readErr error             // why the reader stopped; set before done closes
	closed  chan struct{}     // closed by Close
	once    sync.Once
	// closeWait bounds the writes that end the session politely (Close).
	closeWait time.Duration

	mu     sync.Mutex // held for each Call, which serializes them; guards nextID and broken
	nextID uint64
	broken error // why the Conn can no longer be used; nil while it can
}

// newConn returns a Conn over enc and dec, before its handshake.
func newConn(enc *proto.Encoder, dec *proto.Decoder, kill func() error, onPush func(proto.Push)) *Conn {
	return &Conn{enc: enc, dec: dec, kill: kill, onPush: onPush, stderr: &capBuffer{max: 4096},
		res: make(chan *proto.Frame, 1), done: make(chan struct{}), closed: make(chan struct{}), closeWait: closeWait}
}

// run starts the reader. Before it, the handshake reads frames itself.
func (c *Conn) run() { go c.read() }

// read delivers frames until the stream ends.
func (c *Conn) read() {
	defer close(c.done)
	for {
		f, err := c.dec.Decode()
		if err != nil {
			c.readErr = err
			return
		}
		switch f.T {
		case proto.FrameRes:
			select {
			case c.res <- f:
			case <-c.closed:
				return
			}
		case proto.FrameEvent:
			if p, err := proto.DecodePush(f); err == nil && c.onPush != nil {
				c.onPush(p)
			}
		}
	}
}

// Done is closed once the connection has ended, by Close or by the
// server or network.
func (c *Conn) Done() <-chan struct{} { return c.done }

// RemoteCommand is what the client asks sshd to run. The key's forced
// command overrides it anyway.
const RemoteCommand = "ariesd stdio"

// keyExchanges are the SSH key exchanges the client offers, best first:
// the ML-KEM hybrid, then the elliptic curves. No finite-field
// Diffie-Hellman group is offered (docs/design/pqc.md §5.1), so an sshd
// that offers only those is refused by [kexRefusedBy].
var keyExchanges = []string{
	ssh.KeyExchangeMLKEM768X25519,
	ssh.KeyExchangeCurve25519,
	ssh.KeyExchangeECDHP384,
	ssh.KeyExchangeECDHP521,
	ssh.KeyExchangeECDHP256,
}

// sshKeyExchanges are the SSH key exchanges the client offers under p:
// the hybrid alone under pqtls.Hybrid, whatever the profile, since
// x/crypto has no ML-KEM-1024 exchange (PQ-0b), and otherwise
// [keyExchanges], the hybrid first, a classical one warned of (PQ-4).
func sshKeyExchanges(p pqtls.Policy) []string {
	if p.IsHybrid() {
		return []string{ssh.KeyExchangeMLKEM768X25519}
	}
	return keyExchanges
}

// sshClassicalFix is what to do about an SSH key exchange that is not
// post-quantum (PQ-4): HTTPS, or an sshd that has the hybrid.
const sshClassicalFix = "connect over HTTPS, the default transport (server.url in " + ConfigFile + "), or have the server's operator update sshd to OpenSSH 9.9 or later, which has mlkem768x25519-sha256"

// kexRefusedBy is the refusal of a server that offered no key exchange
// of those p offers ([sshKeyExchanges]), or nil when err is not that.
// No later attempt gets past it, so it is never [Unreachable] and
// nothing is queued for it. Under pqtls.Hybrid, the fix is HTTPS, a
// newer sshd or the opt-out, never a classical exchange.
func kexRefusedBy(addr string, err error, p pqtls.Policy) error {
	ne, ok := errors.AsType[*ssh.AlgorithmNegotiationError](err)
	if !ok || ne.What != "key exchange" {
		return nil
	}
	if p.IsHybrid() {
		return &setupError{pe: proto.Errf(proto.CodeUnavailable,
			sshClassicalFix+"; or set server.key_exchange: any in "+ConfigFile+" to allow a classical exchange until a release by "+pqtls.Removal+" removes it",
			fmt.Sprintf("%s offers no post-quantum key exchange (it offers %s), and server.key_exchange: hybrid offers %s alone",
				addr, safetext.From(strings.Join(ne.RequestedAlgorithms, ",")).Cut(maxStatus), ssh.KeyExchangeMLKEM768X25519))}
	}
	return &setupError{pe: proto.Errf(proto.CodeUnavailable,
		"ask the server's operator to add curve25519-sha256 to sshd's KexAlgorithms (`KexAlgorithms +curve25519-sha256`), and mlkem768x25519-sha256 where `ssh -Q kex` on that machine lists it (OpenSSH 9.9 and later); `sshd -T | grep kexalgorithms` shows what sshd offers",
		fmt.Sprintf("%s offers no key exchange aries offers (it offers %s): aries offers %s, and no finite-field Diffie-Hellman group",
			addr, safetext.From(strings.Join(ne.RequestedAlgorithms, ",")).Cut(maxStatus), strings.Join(keyExchanges, ",")))}
}

// Dial connects to the server named in cfg, verifies that its host key is
// one of those pinned, authenticates, and completes the version
// handshake, all within opts.Timeout. A refusal comes back as a
// *proto.Error. The caller must Close the Conn.
func Dial(ctx context.Context, cfg *Config, opts Options) (*Conn, error) {
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
		if opts.LookupEnv == nil {
			opts.LookupEnv = os.LookupEnv
		}
	}
	if opts.UserHomeDir == nil {
		opts.UserHomeDir = os.UserHomeDir
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	via, err := cfg.Transport(opts.Getenv)
	if err != nil {
		return nil, err
	}
	var ended *SignIn
	if via == TransportHTTPS && opts.DataDir != "" {
		s, err := LoadSignIn(opts.DataDir, cfg.Server.URL)
		if err != nil {
			return nil, noCredential(err)
		}
		if s != nil && s.Live(opts.Now()) {
			return dialSignedIn(ctx, cfg, opts, s)
		}
		ended = s
	}
	id, err := loadIdentity(cfg, opts.Getenv, opts.LookupEnv, opts.UserHomeDir)
	if err != nil {
		return nil, noCredential(signInHint(err, via, ended))
	}
	defer id.close()
	if via == TransportHTTPS {
		c, err := dialHTTPS(ctx, cfg, opts, id)
		if err != nil {
			return nil, signInHint(err, via, ended)
		}
		c.key, c.skipped = id.used(), id.skipped
		return c, nil
	}

	addr := net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port))
	var hostKeyErr *proto.Error
	// shown: the server showed its host key, so a connection it ends
	// after that was not turned away before the handshake.
	var shown bool
	// legacyType is the host key's type when crypto: legacy_signing:
	// allow let it past, Ed25519 or P-256.
	var legacyType string
	sc := &ssh.ClientConfig{
		Config:            ssh.Config{KeyExchanges: sshKeyExchanges(cfg.SSHKeyExchange())},
		User:              cfg.Server.User,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(id.signers...)},
		HostKeyAlgorithms: hostKeyAlgorithms(),
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			shown = true
			// Which pinned key matched is not kept: any of them is the
			// server, and nothing else depends on which.
			got := ssh.FingerprintSHA256(key)
			if pinned := cfg.Pinned(); !slices.Contains(pinned, got) {
				hostKeyErr = hostKeyMismatch(cfg.Server.Host, key, pinned)
				return hostKeyErr
			}
			// Pinned is not enough for a type refused by default: the
			// fingerprint says nothing of the type (docs/design/pqc.md
			// §5.4, P3 R2).
			if hostKeyErr = legacyHostKey(cfg.Server.Host, key, cfg.AllowLegacySigning()); hostKeyErr != nil {
				return hostKeyErr
			}
			if legacyKey(key.Type()) {
				legacyType = key.Type()
			}
			return nil
		},
		Timeout: opts.Timeout,
	}
	nc, err := dialTransport(ctx, cfg, addr)
	if err != nil {
		return nil, err
	}
	// The server as a message names it.
	far := addr
	if t, ok := nc.(*iapConn); ok {
		far = t.String()
	}
	tr := &transport{Conn: nc}
	// Closing the transport bounds the SSH handshake for both transports;
	// the IAP tunnel's pipes have no portable deadlines.
	stop := context.AfterFunc(ctx, func() { _ = tr.Close() })
	defer stop()
	cc, chans, reqs, err := ssh.NewClientConn(tr, addr, sc)
	if err != nil {
		_ = tr.Close()
		if hostKeyErr != nil {
			return nil, hostKeyErr
		}
		if e := kexRefusedBy(addr, err, cfg.SSHKeyExchange()); e != nil {
			return nil, e
		}
		if e := id.refusedKeys(addr, err); e != nil {
			if cfg.Server.URL != "" {
				// sshd lets no key in when the server has SSH off.
				e = proto.Errf(e.Code, fmt.Sprintf("the server may have SSH off: unset %s to connect to %s; otherwise, %s", EnvTransport, safetext.From(cfg.Server.URL), e.Fix), e.Message)
			}
			return nil, e
		}
		var timeout time.Duration
		if ctx.Err() != nil {
			timeout = opts.Timeout
		}
		if t, ok := nc.(*iapConn); ok {
			return nil, notReached(t.failed(err, timeout))
		}
		if timeout > 0 {
			return nil, proto.Errf(proto.CodeUnavailable, "check server.host and server.port in "+ConfigFile+", and your network",
				fmt.Sprintf("timed out after %s in the ssh handshake with %s", timeout, addr))
		}
		if !shown && isHangUp(err) {
			return nil, hungUp(addr, err)
		}
		return nil, proto.Errf(proto.CodeUnavailable, "check server.host and server.port in "+ConfigFile,
			fmt.Sprintf("ssh handshake with %s failed: %s", addr, errText(err)))
	}
	// The warning is told at the handshake, before the hello, so a
	// session the server then refuses is warned of too.
	var kexNote Warning
	if m, ok := cc.(ssh.AlgorithmsConnMetadata); ok {
		if w, ok := kexWarning(cfg, TransportSSH, far, m.Algorithms().KeyExchange); ok {
			kexNote = w
			opts.warn(w)
		}
	}
	client := ssh.NewClient(cc, chans, reqs)
	c, err := start(ctx, client, tr, far, cfg, opts)
	if err != nil {
		// Why the start failed is the error; what closing says after it
		// is nothing a caller can act on.
		_ = client.Close()
		return nil, err
	}
	c.key, c.skipped = id.used(), id.skipped
	if m, ok := cc.(ssh.AlgorithmsConnMetadata); ok {
		c.keyExchange = m.Algorithms().KeyExchange
	}
	c.kexNotice = kexNote.Text
	if legacyType != "" {
		w := legacyWarning(TransportSSH, far, fmt.Sprintf("the server's host key is %s", legacyType),
			fmt.Sprintf("have the server's admin add a P-384 host key (docs/server.md, Adding a P-384 host key), then pin its fingerprint in server.host_keys"))
		opts.warn(w)
		c.legacyNotice = w.Text
	}
	return c, nil
}

// legacyProfile is the Warning.Profile of legacyWarning's warnings,
// which keeps their once-a-day record apart from the key exchange's.
const legacyProfile = "legacy_signing"

// legacyWarning is the warning of what crypto: legacy_signing: allow let
// a connection to far take, what, and the fix that moves off it.
func legacyWarning(transport, far, what, fix string) Warning {
	return Warning{Transport: transport, Server: far, Profile: legacyProfile,
		Text: fmt.Sprintf("%s, Ed25519 or P-256, which aries takes only under crypto: legacy_signing: allow in %s; a release by %s removes the setting; fix: %s",
			what, ConfigFile, proto.LegacySigningRemoval, fix)}
}

// legacyKey reports whether t, an SSH key's type, signs with Ed25519 or
// P-256, which aries refuses by default (docs/design/pqc.md §5.4).
func legacyKey(t string) bool { return t == ssh.KeyAlgoED25519 || t == ssh.KeyAlgoECDSA256 }

// LegacyKeyType reports whether t, an SSH key's type, signs with Ed25519
// or P-256, which a server of P3 R2 or later refuses unless its operator
// sets crypto: legacy_signing: allow: what aries doctor warns of.
func LegacyKeyType(t string) bool { return legacyKey(t) }

// LegacyDPoP reports whether s's DPoP key is P-256 (ES256), which aries
// and a server of P3 R2 or later refuse unless crypto: legacy_signing:
// allow takes it.
func (s *SignIn) LegacyDPoP() bool { return s.Key != nil && s.Key.Curve == elliptic.P256() }

// kexWarning is the warning of a connection to far over transport that
// negotiated kex under cfg's policy, and true, or false when there is
// none (docs/design/pqc.md §5.3): a key exchange that is not
// post-quantum, or crypto: profile: cnsa2 over SSH, which x/crypto
// cannot meet (PQ-0b). An unknown kex warns of nothing.
func kexWarning(cfg *Config, transport, far, kex string) (Warning, bool) {
	w := Warning{Transport: transport, Server: far, KeyExchange: kex}
	switch {
	case kex == "":
		return Warning{}, false
	case transport == TransportHTTPS && !HybridKeyExchange(kex):
		w.Text = fmt.Sprintf("the TLS key exchange with %s is %s, not post-quantum, which aries refuses by default; fix: %s; server.key_exchange: any in %s, which allows it, is removed in a release by %s",
			far, safetext.From(kex), tlsClassicalFix, ConfigFile, pqtls.Removal)
	case transport == TransportSSH && kex != ssh.KeyExchangeMLKEM768X25519:
		w.Text = fmt.Sprintf("the SSH key exchange with %s is %s, not post-quantum, which is refused after %s; fix: %s",
			far, safetext.From(kex), pqtls.Removal, sshClassicalFix)
	case transport == TransportSSH && cfg.KeyExchange().Profile == pqtls.CNSA2:
		w.Profile = pqtls.CNSA2
		w.Text = fmt.Sprintf("crypto: profile: cnsa2 cannot apply over SSH to %s, whose key exchange is %s, not ML-KEM-1024; fix: connect over HTTPS (server.url in %s) to meet CNSA 2.0",
			far, kex, ConfigFile)
	default:
		return Warning{}, false
	}
	return w, true
}

// Key says which key signed this connection in.
func (c *Conn) Key() KeyInfo { return c.key }

// KeyExchange names the key exchange the connection negotiated: over
// HTTPS, TLS's group as crypto/tls names it (X25519MLKEM768), with a
// proxy that ends TLS, the proxy's; over SSH, the exchange
// (mlkem768x25519-sha256). It is empty when it is not known.
func (c *Conn) KeyExchange() string { return c.keyExchange }

// hybridExchanges are the key exchanges that combine ML-KEM with an
// elliptic curve: TLS's groups and SSH's exchange.
var hybridExchanges = []string{
	tls.X25519MLKEM768.String(), tls.SecP256r1MLKEM768.String(), tls.SecP384r1MLKEM1024.String(),
	// ML-KEM-1024 alone, which crypto: profile: cnsa2 allows (pqc.md
	// §5.0, PQ-1): post-quantum, though no hybrid.
	tls.MLKEM1024.String(),
	ssh.KeyExchangeMLKEM768X25519,
}

// HybridKeyExchange reports whether name, as [Conn.KeyExchange] gives
// it, is a post-quantum hybrid (docs/design/pqc.md §5.2).
func HybridKeyExchange(name string) bool { return slices.Contains(hybridExchanges, name) }

// SignIn is the sign-in this connection presented in place of a key,
// without its token or key, or nil when a key signed in.
func (c *Conn) SignIn() *SignIn { return c.signIn }

// SkippedKeys says which default identity files aries found and could not
// use for this connection, and why each.
func (c *Conn) SkippedKeys() []string { return c.skipped }

// dialTransport opens the byte stream SSH runs over: a TCP connection to
// addr, or, when cfg sets server.iap, a Google Cloud IAP tunnel.
func dialTransport(ctx context.Context, cfg *Config, addr string) (net.Conn, error) {
	if cfg.Server.IAP != nil {
		return dialIAP(cfg)
	}
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		// A reset, unlike a refusal, says something answered at addr:
		// it accepted the connection and dropped it at once.
		if isHangUp(err) {
			return nil, hungUp(addr, err)
		}
		return nil, notReached(proto.Errf(proto.CodeUnavailable, "check server.host and server.port in "+ConfigFile+", and your network",
			fmt.Sprintf("cannot reach %s: %s", addr, errText(err))))
	}
	return nc, nil
}

// transport is the connection SSH runs over, wrapped to keep one fault
// of golang.org/x/crypto/ssh from holding a caller forever. That
// package closes the channels it knows of once, when a read fails, and
// a channel opened just after is never closed: its request is written,
// nothing reads the answer, and neither closing the connection nor
// anything else the package offers ends the wait (golang/go#82009). So
// no channel is opened once a read has failed (open), and a read that
// fails while one is being opened is kept from the package until the
// request to open it is written (opened), by when the channel is one of
// those the package closes.
//
// That covers a connection that ends as a transport does: closed, reset
// or cut, by the server, the path or this client's own timeout. A server
// that ends it with an SSH disconnect message fails no read here, and
// could still fall into the fault, in a window of a few instructions;
// openSession stops waiting all the same, and leaves ssh's goroutine.
type transport struct {
	net.Conn

	mu     sync.Mutex
	failed bool          // a read failed, or Close was called: the connection is over
	hold   chan struct{} // non-nil while a failed read must wait; closed to let it return
}

// Read returns a failure only once no channel is being opened.
func (t *transport) Read(p []byte) (int, error) {
	n, err := t.Conn.Read(p)
	if err == nil {
		return n, nil
	}
	t.mu.Lock()
	t.failed = true
	hold := t.hold
	t.mu.Unlock()
	if hold != nil {
		<-hold
	}
	return n, err
}

// Write ends the wait of a failed read: ssh registers a channel before
// it writes the request to open it. Any write ends it, so one that is
// not the request (an answer to a ping from the server, say) may let a
// failed read through early, which openSession's own bound is for too.
func (t *transport) Write(p []byte) (int, error) {
	t.opened()
	return t.Conn.Write(p)
}

// Close closes the connection and lets a failed read return.
func (t *transport) Close() error {
	t.mu.Lock()
	t.failed = true
	t.mu.Unlock()
	t.opened()
	return t.Conn.Close()
}

// open reports whether a channel may be opened: not once a read has
// failed. From here until opened, a read that fails does not return.
func (t *transport) open() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.failed {
		return false
	}
	t.hold = make(chan struct{})
	return true
}

// over reports whether the connection has ended.
func (t *transport) over() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.failed
}

// opened lets a failed read return. It may be called at any time.
func (t *transport) opened() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hold != nil {
		close(t.hold)
		t.hold = nil
	}
}

// start opens the SSH session that runs the bridge and completes the
// handshake on it, within ctx: when ctx ends it closes client, which
// ends whichever step was waiting for the server, which a message names
// as far. On success the Conn's reader is running; on failure the
// caller closes client.
//
// The hello speaks proto.Proto, the one version this build speaks: a
// server that accepts another refuses it with code version, which is
// returned as it is.
func start(ctx context.Context, client *ssh.Client, nc *transport, far string, cfg *Config, opts Options) (*Conn, error) {
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	sess, err := openSession(ctx, client, nc)
	if err != nil {
		if ctx.Err() != nil {
			return nil, gaveUp(ctx, far, "open an ssh session", opts.Timeout, "")
		}
		// errClosedEarly is aries's own words; any other error's are
		// quoted.
		what := errText(err).Quote()
		if errors.Is(err, errClosedEarly) {
			what = err.Error()
		}
		return nil, proto.Errf(proto.CodeUnavailable, "retry; if it persists, ask the server admin", "open ssh session: "+what)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("ssh stdin: %w", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("ssh stdout: %w", err)
	}
	c := newConn(proto.NewEncoder(stdin), proto.NewDecoder(stdout), client.Close, opts.OnPush)
	c.ssh, c.sess, c.stdin, c.trace = client, sess, stdin, opts.Trace
	sess.Stderr = c.stderr
	if err := sess.Start(RemoteCommand); err != nil {
		if ctx.Err() != nil {
			return nil, gaveUp(ctx, far, "start ariesd", opts.Timeout, c.stderr.String())
		}
		return nil, proto.Errf(proto.CodeUnavailable, "check that this key's authorized_keys line forces `ariesd stdio --principal NAME`",
			fmt.Sprintf("the server would not start ariesd: %s", errText(err)))
	}
	if err := c.enc.Encode(&proto.Frame{T: proto.FrameHello, Version: opts.Version, Proto: proto.Proto,
		Project: cfg.Project, Session: opts.Session, Machine: opts.Machine, Harness: opts.Harness}); err != nil {
		// The bridge may have refused and closed before reading the hello;
		// its refusal is still waiting to be read.
		if w, rerr := c.next(); rerr == nil && w.T == proto.FrameWelcome && w.Err != nil {
			_ = sess.Close()
			return nil, &refusal{pe: w.Err, principal: w.Principal}
		}
		if ctx.Err() != nil {
			return nil, gaveUp(ctx, far, "answer the hello", opts.Timeout, c.stderr.String())
		}
		return nil, c.lost(err)
	}
	w, err := c.next()
	if err != nil {
		if ctx.Err() != nil {
			return nil, gaveUp(ctx, far, "answer the hello", opts.Timeout, c.stderr.String())
		}
		return nil, c.lost(err)
	}
	if w.T != proto.FrameWelcome {
		return nil, proto.Errf(proto.CodeVersion, "upgrade aries to match the server",
			fmt.Sprintf("expected a welcome from the server, got a %s frame", safetext.From(string(w.T)).Cut(maxStatus)))
	}
	if w.Err != nil {
		_ = sess.Close()
		return nil, &refusal{pe: w.Err, principal: w.Principal}
	}
	if e := proto.CheckProto(proto.Proto, w.Min, w.Max, w.Version); e != nil {
		// The server's range and version, which only the server's or this
		// client's upgrade mends: its refusal, though aries words it.
		return nil, &refusal{pe: e}
	}
	c.Welcome = *w
	c.run()
	return c, nil
}

// errClosedEarly is a connection that ended between the server's
// accepting the key and the opening of the session.
var errClosedEarly = errors.New("the server closed the connection once it had accepted the key")

// openSession opens the session channel, and stops waiting for it when
// ctx ends. ssh cannot be told to give up on an open, so the open runs
// on a goroutine of its own, which ends when the server answers or the
// connection closes, as it does when ctx ends (start). Only the fault
// that transport describes, where transport does not reach it, leaves
// that goroutine behind: it holds memory, and no connection.
func openSession(ctx context.Context, client *ssh.Client, nc *transport) (*ssh.Session, error) {
	if !nc.open() {
		return nil, errClosedEarly
	}
	type opened struct {
		sess *ssh.Session
		err  error
	}
	done := make(chan opened, 1)
	go func() {
		sess, err := client.NewSession()
		nc.opened()
		done <- opened{sess, err}
	}()
	select {
	case o := <-done:
		// ssh reports an open that the end of the connection cut short as
		// an unexpected packet, which names nothing.
		if _, refused := errors.AsType[*ssh.OpenChannelError](o.err); o.err != nil && !refused && nc.over() {
			return nil, errClosedEarly
		}
		return o.sess, o.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// gaveUp is the refusal of a Dial whose ctx ended after the server had
// accepted the key, while the client waited for far to do step. said is
// what the server had printed on stderr.
func gaveUp(ctx context.Context, far, step string, timeout time.Duration, said string) *proto.Error {
	msg := fmt.Sprintf("timed out after %s waiting for %s to %s", timeout, far, step)
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		msg = fmt.Sprintf("stopped waiting for %s to %s: %v", far, step, ctx.Err())
	}
	return proto.Errf(proto.CodeUnavailable,
		"retry; if it persists, ask the server admin to check sshd and ariesd on the server, where `ariesd status` reports on the daemon",
		msg+quoteStderr(said, "server"))
}

// next reads, during the handshake, the next frame the client
// understands, skipping event frames and frame types added by newer
// servers.
func (c *Conn) next() (*proto.Frame, error) {
	for {
		f, err := c.dec.Decode()
		if err != nil {
			return nil, err
		}
		switch f.T {
		case proto.FrameWelcome, proto.FrameRes:
			return f, nil
		}
	}
}

// lost explains a connection that ended unexpectedly, quoting what the
// server printed on stderr.
func (c *Conn) lost(err error) *proto.Error {
	msg := "the server closed the connection"
	if !errors.Is(err, io.EOF) {
		msg = fmt.Sprintf("connection to the server failed: %s", errText(err))
	}
	msg += quoteStderr(c.stderr.String(), "server")
	fix := "retry; if it persists, check that this key's authorized_keys line forces `ariesd stdio --principal NAME` and that ariesd is running"
	if c.overHTTPS {
		fix = "retry; if it persists, ask the server's operator to check ariesd, and any proxy in front of it"
	}
	return proto.Errf(proto.CodeUnavailable, fix, msg)
}

// Session is the session id the server recorded for this connection.
func (c *Conn) Session() string { return c.Welcome.Session }

// Principal is who the server says this key belongs to. It is empty with a
// server older than the welcome's principal field.
func (c *Conn) Principal() string { return c.Welcome.Principal }

// Err reports why the connection can no longer be used, or nil while it
// can. A refused request does not break the connection; a lost one does,
// even while no call is running.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken == nil {
		select {
		case <-c.done:
			c.broken = c.lost(c.readErr)
		default:
		}
	}
	return c.broken
}

// Notices returns the one-line version notices for an agent or person:
// this client older than the server. The welcome's latest, the release
// an operator typed in by hand, is no longer read (decision 88).
//
// It also says, every time, the connection's key exchange warning, if
// it has one: prime says it whenever the warning holds, whatever was
// shown on stderr (docs/design/pqc.md §5.3, the maintainer's option C).
func (c *Conn) Notices(clientVersion string) []string {
	var out []string
	if n := proto.OlderClientWarning(clientVersion, c.Welcome.Version); n != "" {
		out = append(out, n)
	}
	if c.kexNotice != "" {
		out = append(out, c.kexNotice)
	}
	if c.legacyNotice != "" {
		out = append(out, c.legacyNotice)
	}
	return out
}

// Warning returns a one-line notice for the person when this client is
// older than the server, or "".
func (c *Conn) Warning(clientVersion string) string {
	return proto.OlderClientWarning(clientVersion, c.Welcome.Version)
}

// requestTimeout is how long Call waits for the answer to a request:
// the server's own request timeout, a minute, after which it answers
// with a refusal of its own, and 15 seconds for that answer to cross the
// network. The server's timeout is not a setting, so a working server,
// however slow, answers first.
const requestTimeout = 75 * time.Second

// waitedOn are the ops the server may answer later than its request
// timeout, which Call waits on for as long as its context allows: the
// writes to the control store. After the write the server reads the
// control store's log for the audit stream, with a request timeout of
// its own and behind a lock the reaper takes too; and an archive also
// opens the project's store to end its claims, with another. Only `aries
// admin` sends them, for a person who can interrupt it. internal/server
// holds this list to its own (controlWrites).
var waitedOn = map[string]bool{
	proto.OpProjectAdd: true, proto.OpProjectArchive: true, proto.OpProjectActivate: true,
	proto.OpPrincipalAdd: true, proto.OpPrincipalDisable: true, proto.OpPrincipalEnable: true,
	proto.OpMemberSet: true, proto.OpMemberRemove: true,
	proto.OpKeyAdd: true, proto.OpKeyRemove: true,
	proto.OpPrincipalSet: true, proto.OpInviteAdd: true, proto.OpInviteRemove: true, proto.OpIdentityRemove: true,
	proto.OpSignInEnd: true,
	proto.OpTrustAdd:  true, proto.OpTrustSet: true, proto.OpTrustRemove: true,
	proto.OpMemoryGrant: true, proto.OpMemoryRevoke: true,
	proto.OpOrgAdminGrant: true, proto.OpOrgAdminRevoke: true,
	proto.OpCoordinatorGrant: true, proto.OpCoordinatorRevoke: true,
}

// RequestTimeout is how long [Conn.Call] waits for the server to answer
// a request for op, from sending it, before it closes the connection; or
// zero for an op it waits on for as long as its context allows, since
// the server may take longer over it.
func RequestTimeout(op string) time.Duration {
	if waitedOn[op] {
		return 0
	}
	return requestTimeout
}

// Call sends one request and decodes its result into result (which may be
// nil). A server refusal is returned as a *proto.Error and leaves the
// Conn usable. Calls are serialized. Cancelling ctx closes the connection,
// and so does a request the server has not answered within
// RequestTimeout, which fails unavailable. A cancelled, unanswered or
// lost connection, or an error frame that answers no request (as when
// the server closes an idle connection), breaks the Conn: later calls
// fail at once, and Err says why.
func (c *Conn) Call(ctx context.Context, op string, args, result any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken != nil {
		return c.broken
	}
	c.nextID++
	id := c.nextID
	f, err := proto.Request(id, op, args)
	if err != nil {
		return err
	}
	// The call's own trace context, when its caller gave one, and the
	// connection's otherwise.
	tc := c.trace
	if own, ok := TraceFrom(ctx); ok {
		tc = own
	}
	f.Traceparent, f.Tracestate = tc.Traceparent(), tc.State
	stop := context.AfterFunc(ctx, func() { _ = c.kill() })
	defer stop()
	// A stream with a request left unanswered cannot be used again, so
	// the deadline closes it, which ends the write or the wait below.
	wait := RequestTimeout(op)
	var late atomic.Bool
	if wait > 0 {
		t := time.AfterFunc(wait, func() { late.Store(true); _ = c.kill() })
		defer t.Stop()
	}
	ended := func(err error) error {
		switch {
		case ctx.Err() != nil:
			c.broken = fmt.Errorf("%s: %w", op, ctx.Err())
		case late.Load():
			check := "sshd and ariesd"
			if c.overHTTPS {
				check = "ariesd, and any proxy in front of it,"
			}
			c.broken = proto.Errf(proto.CodeUnavailable,
				"retry, which connects again; if it persists, ask the server admin to check "+check+" on the server, where `ariesd status` reports on the daemon",
				fmt.Sprintf("the server did not answer %s within %s, so aries closed the connection", op, wait)+quoteStderr(c.stderr.String(), "server"))
		default:
			c.broken = c.lost(err)
		}
		return c.broken
	}
	if err := c.enc.Encode(f); err != nil {
		return ended(err)
	}
	for {
		var r *proto.Frame
		select {
		case r = <-c.res:
		case <-c.done:
			// The reader may have queued this call's answer just before
			// the stream ended.
			select {
			case r = <-c.res:
			default:
				return ended(c.readErr)
			}
		}
		if r.ID != id && r.ID != 0 {
			continue // an answer to an earlier, abandoned call
		}
		if r.Err != nil {
			if r.ID == 0 {
				c.broken = r.Err
			}
			return r.Err
		}
		if result == nil {
			return nil
		}
		if err := json.Unmarshal(r.OK, result); err != nil {
			return fmt.Errorf("decode %s result: %w", op, err)
		}
		return nil
	}
}

// closeWait is how long Close waits for the writes that end the session
// before it closes the connection under them. They are two small
// packets, which wait only on a server that reads nothing.
const closeWait = time.Second

// Close ends the session and closes the connection, which ends a call in
// progress and the reader. It returns within about closeWait however the
// server behaves, and may be called more than once.
func (c *Conn) Close() error {
	c.once.Do(func() { close(c.closed) })
	t := time.AfterFunc(c.closeWait, func() { _ = c.kill() })
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.sess != nil {
		_ = c.sess.Close()
	}
	t.Stop()
	if err := c.kill(); err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}

// KeyInfo says which key signed a connection in: its SHA-256
// fingerprint, whether a key file signed ("file"), ssh-agent did
// ("agent") or the key EnvPrivateKey holds did ("env"), the file that
// named the key, when one did, and what chose it: EnvPrivateKey,
// EnvKeyFile, key: in the config file, "default identity" for a file of
// ~/.ssh with one of ssh's default names, or "ssh-agent". It holds
// nothing of a key beyond its fingerprint.
type KeyInfo struct {
	Fingerprint string `json:"fingerprint"`
	Source      string `json:"source"`
	Path        string `json:"path,omitempty"`
	By          string `json:"chosen_by,omitempty"`
	// Type is the key's SSH type (ecdsa-sha2-nistp384, ssh-ed25519):
	// what aries doctor warns of when a server refuses it by default
	// (docs/design/pqc.md §5.4).
	Type string `json:"type,omitempty"`
}

// Configured reports whether the key is the one EnvPrivateKey holds, or
// EnvKeyFile or key: in the config file names, and so was the only key
// offered, rather than one found among the default identities and
// ssh-agent's keys.
func (k KeyInfo) Configured() bool { return k.By != "" && k.By != byDefault && k.By != byAgent }

// Origin says where the key came from, as output names it: EnvPrivateKey,
// a file quoted (it is text from outside aries), or else ssh-agent.
func (k KeyInfo) Origin() string {
	if k.By == EnvPrivateKey {
		return EnvPrivateKey
	}
	if k.Path != "" {
		return safetext.From(k.Path).Quote()
	}
	return byAgent
}

// anotherKey is the fix for a key that cannot be used: another key, put
// where this one came from. A key variable is the person's to change.
func (k KeyInfo) anotherKey() string {
	if k.By == EnvPrivateKey {
		return fmt.Sprintf("the person sets %s to another key, or unsets it", EnvPrivateKey)
	}
	return fmt.Sprintf("name another key with %s", EnvKeyFile)
}

// Ways a key is chosen when none is configured (KeyInfo.By).
const (
	byDefault = "default identity"
	byAgent   = "ssh-agent"
)

// maxOffered is the most keys aries offers a server when none is
// configured. sshd counts every key it refuses and hangs up at
// MaxAuthTries, six by default, so five leaves the server able to
// answer; a refusal then says which keys were left out.
const maxOffered = 5

// defaultIdentities are the files of ~/.ssh that aries tries when no key
// is configured, in the order of ssh_config(5)'s default for
// IdentityFile. The _sk names are keys held on a hardware token: their
// files hold a handle, not a key aries can sign with, so they are used
// only through ssh-agent. A certificate beside a key (NAME-cert.pub) is
// not read: certificates are not supported yet (design §17), and
// nothing here stands in their way.
var defaultIdentities = []string{"id_rsa", "id_ecdsa", "id_ecdsa_sk", "id_ed25519", "id_ed25519_sk"}

// identity is the keys a connection offers the server, in order, and
// which of them signed.
type identity struct {
	signers []ssh.Signer
	keys    []KeyInfo // what each signer is, by index
	// from names what configured the one key (EnvKeyFile, or key: in the
	// config file), and is empty when none is configured.
	from string
	// skipped says, for each default identity file that could not be
	// used, which file and why; left holds the keys found and not
	// offered, past maxOffered.
	skipped []string
	left    []KeyInfo
	// notRead says the variable aries never reads (EnvNotRead) is set.
	notRead bool
	// signed is the index of the signer that last signed, or -1. The
	// server asks for a signature only from a key it accepts.
	signed atomic.Int32
	// closeAgent closes the agent connection, if one is open.
	closeAgent func()
}

// close ends the agent connection. The caller calls it once the SSH
// handshake is done.
func (id *identity) close() {
	if id.closeAgent != nil {
		id.closeAgent()
	}
}

// used returns the key that signed, or the zero KeyInfo when none did.
func (id *identity) used() KeyInfo {
	if i := int(id.signed.Load()); i >= 0 && i < len(id.keys) {
		return id.keys[i]
	}
	return KeyInfo{}
}

// add appends a key to offer.
func (id *identity) add(s ssh.Signer, source, path, by string) {
	i := int32(len(id.signers)) //nolint:gosec // a handful of keys
	id.signers = append(id.signers, noteSigner(s, func() { id.signed.Store(i) }))
	id.keys = append(id.keys, KeyInfo{Fingerprint: ssh.FingerprintSHA256(s.PublicKey()), Source: source, Path: path, By: by, Type: s.PublicKey().Type()})
}

// has reports whether pub is among the keys to offer.
func (id *identity) has(pub ssh.PublicKey) bool {
	return slices.ContainsFunc(id.signers, func(s ssh.Signer) bool { return bytes.Equal(s.PublicKey().Marshal(), pub.Marshal()) })
}

// offered lists the keys offered, each with where it came from.
func (id *identity) offered() string {
	var out []string
	for _, k := range id.keys {
		out = append(out, k.Fingerprint+" ("+k.Origin()+")")
	}
	return strings.Join(out, ", ")
}

// noting is a signer that calls note before it signs. The three forms
// keep what the wrapped signer can do: ssh picks the signature algorithm
// by which of these interfaces a signer has.
type (
	noting struct {
		ssh.Signer
		note func()
	}
	notingAlgorithm struct {
		ssh.AlgorithmSigner
		note func()
	}
	notingMulti struct {
		ssh.MultiAlgorithmSigner
		note func()
	}
)

func (n noting) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	n.note()
	return n.Signer.Sign(rand, data)
}

func (n notingAlgorithm) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	n.note()
	return n.AlgorithmSigner.Sign(rand, data)
}

func (n notingAlgorithm) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	n.note()
	return n.AlgorithmSigner.SignWithAlgorithm(rand, data, algorithm)
}

func (n notingMulti) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	n.note()
	return n.MultiAlgorithmSigner.Sign(rand, data)
}

func (n notingMulti) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	n.note()
	return n.MultiAlgorithmSigner.SignWithAlgorithm(rand, data, algorithm)
}

// noteSigner wraps s so that note runs whenever it signs.
func noteSigner(s ssh.Signer, note func()) ssh.Signer {
	switch s := s.(type) {
	case ssh.MultiAlgorithmSigner:
		return notingMulti{s, note}
	case ssh.AlgorithmSigner:
		return notingAlgorithm{s, note}
	}
	return noting{s, note}
}

// loadIdentity decides which keys to offer (design §14, decision 35).
//
// A configured key (Config.KeyFile) is the only key offered, as with
// OpenSSH's IdentitiesOnly: whatever ssh-agent holds, the server is
// shown that key and no other, so a process given a narrow principal's
// key cannot sign in as whoever's agent socket it inherited. The file
// signs when it is a private key aries can read. ssh-agent signs for that
// one key, found by its public half, when the file is
// passphrase-protected, when it is the public key (a .pub file), and
// when the private key is missing and its .pub is there, which is how
// OpenSSH treats an IdentityFile whose key is in the agent.
//
// With no key configured, aries does as ssh does: the default identity
// files of ~/.ssh (defaultIdentities), in order, then the keys
// ssh-agent holds that are not among them, each key once, and
// maxOffered at most. A default file that needs a passphrase, or a
// hardware token, is used through the agent when the agent holds its
// key, and is otherwise skipped, with the reason kept for whoami and
// for a refusal. Nothing is exclusive here, so the first key the server
// knows decides who the connection is: which is why whoami and prime
// say which key that was.
//
// The key EnvPrivateKey holds comes before both (docs/design/setup.md
// §5): it is then the only key offered, as EnvKeyFile's is, and the two
// set together are refused. A value that is empty or only whitespace is
// not a key. With a harness running, or in a cloud session, it is
// refused, so a session that meant to sign in with the variable does
// not fall through to the default identities and ssh-agent. With
// neither, it is ignored, as if the variable were unset. Unset is not
// the same as set-and-empty: lookup says which, and a harness that
// signs in with a key file or with ssh-agent is unchanged.
//
// home finds the home directory. EnvNotRead is never read: only
// whether it is set is noted, for a refusal.
func loadIdentity(cfg *Config, getenv func(string) string, lookup func(string) (string, bool), home func() (string, error)) (*identity, error) {
	id := &identity{notRead: getenv(EnvNotRead) != ""}
	id.signed.Store(-1)
	v, set := readPrivateKey(getenv, lookup)
	if set && strings.TrimSpace(v) == "" {
		if privateKeyRequired(getenv) {
			return nil, id.noted(blankPrivateKey(v))
		}
		set = false
	}
	if set {
		if getenv(EnvKeyFile) != "" {
			return nil, proto.Errf(proto.CodeInvalid,
				fmt.Sprintf("the person unsets one of %s and %s", EnvPrivateKey, EnvKeyFile),
				fmt.Sprintf("%s and %s are both set, and each gives the one key aries offers", EnvPrivateKey, EnvKeyFile))
		}
		signer, perr := parsePrivateKeyVar(v)
		if perr != nil {
			return nil, id.noted(perr)
		}
		id.from = EnvPrivateKey
		id.add(signer, "env", "", EnvPrivateKey)
		return id, nil
	}
	path, from, err := cfg.KeyFile(getenv, home)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return id.unconfigured(getenv, home)
	}
	id.from = from
	signer, pub, why, perr := readKeyFile(path, from)
	if perr != nil {
		return nil, id.noted(perr)
	}
	if signer != nil {
		id.add(signer, "file", path, from)
		return id, nil
	}
	// Only the key's public half is to hand: the agent signs, with that
	// key alone.
	missing := id.noted(proto.Errf(proto.CodeAuth, "add it to ssh-agent: "+safetext.From(strings.TrimSuffix(path, ".pub")).Command("ssh-add %s"),
		fmt.Sprintf("key file %s %s, and ssh-agent does not hold it (%s)", safetext.From(path), why, ssh.FingerprintSHA256(pub))))
	for _, s := range id.agentSigners(getenv) {
		if bytes.Equal(s.PublicKey().Marshal(), pub.Marshal()) {
			id.add(s, "agent", path, from)
			return id, nil
		}
	}
	id.close()
	return nil, missing
}

// readPrivateKey returns EnvPrivateKey's value and whether the variable
// is set. lookup, when set, is the authority for that one variable, so
// a caller can say empty from absent: os.LookupEnv for the process, or
// a test's map. Without it, getenv can say only that a non-empty value
// is set.
func readPrivateKey(getenv func(string) string, lookup func(string) (string, bool)) (string, bool) {
	if lookup != nil {
		return lookup(EnvPrivateKey)
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	v := getenv(EnvPrivateKey)
	return v, strings.TrimSpace(v) != ""
}

// CloudSession reports whether the harness says this session runs in an
// ephemeral cloud container: Claude Code's CLAUDE_CODE_REMOTE=true. It
// is the one place aries reads that: doctor, the key's refusal and the
// outbox's warning that a container's queued writes die with it.
func CloudSession(getenv func(string) string) bool {
	return getenv != nil && getenv("CLAUDE_CODE_REMOTE") == "true"
}

// privateKeyRequired reports whether a blank EnvPrivateKey is refused
// rather than ignored. A harness is ARIES_HARNESS, or one HarnessFromEnv
// detects from a session id, CLAUDECODE=1 or an agent marker. A cloud
// session ([CloudSession]) names no harness of its own; a Cursor or Grok
// cloud session is already a detected harness.
func privateKeyRequired(getenv func(string) string) bool {
	if HarnessFromEnv(getenv) != "" {
		return true
	}
	return CloudSession(getenv)
}

// blankPrivateKey is the refusal of EnvPrivateKey set to nothing a key
// could be. It names the variable and never the value.
func blankPrivateKey(v string) *proto.Error {
	why := "empty"
	if v != "" {
		why = "holds only whitespace"
	}
	return proto.Errf(proto.CodeInvalid,
		fmt.Sprintf("the person sets %s to an unencrypted OpenSSH private key, as its text or the base64 of the whole text on one line, or unsets it", EnvPrivateKey),
		fmt.Sprintf("%s is set but %s", EnvPrivateKey, why))
}

// parsePrivateKeyVar reads EnvPrivateKey's value v: a private key's PEM
// text, its newlines there or written as the two characters \n, or the
// base64 of that whole text, which a settings page that drops newlines
// keeps. A refusal names the variable and never what it
// holds, nor the parser's error, which might quote it.
func parsePrivateKeyVar(v string) (ssh.Signer, *proto.Error) {
	const fix = "the person sets %s to an unencrypted OpenSSH private key, as its text or the base64 of the whole text on one line, or unsets it"
	text := []byte(strings.TrimSpace(v))
	if !bytes.HasPrefix(text, []byte("-----BEGIN ")) {
		compact := strings.Join(strings.Fields(string(text)), "")
		b, err := base64.StdEncoding.DecodeString(compact)
		if err != nil {
			b, err = base64.RawStdEncoding.DecodeString(compact)
		}
		if b = bytes.TrimSpace(b); err != nil || !bytes.HasPrefix(b, []byte("-----BEGIN ")) {
			return nil, proto.Errf(proto.CodeInvalid, fmt.Sprintf(fix, EnvPrivateKey),
				fmt.Sprintf("%s holds neither a private key's text nor the base64 of one", EnvPrivateKey))
		}
		text = b
	}
	// A settings page or a JSON value may turn each newline into the two
	// characters \n; a PEM's text holds no backslash of its own.
	text = bytes.ReplaceAll(bytes.ReplaceAll(text, []byte(`\r\n`), []byte("\n")), []byte(`\n`), []byte("\n"))
	s, err := ssh.ParsePrivateKey(text)
	if _, locked := errors.AsType[*ssh.PassphraseMissingError](err); locked {
		return nil, proto.Errf(proto.CodeInvalid,
			fmt.Sprintf("the person sets %s to a key with no passphrase, such as an agent principal's own key, or unsets it and uses ssh-agent", EnvPrivateKey),
			fmt.Sprintf("%s holds a passphrase-protected key, which aries cannot use from a variable", EnvPrivateKey))
	}
	if err != nil {
		return nil, proto.Errf(proto.CodeInvalid, fmt.Sprintf(fix, EnvPrivateKey),
			fmt.Sprintf("%s holds a PEM block that is not a private key aries can read", EnvPrivateKey))
	}
	return s, nil
}

// agentSigners returns the keys ssh-agent holds, in its order, and
// keeps the connection for signing; none when there is no agent, or it
// cannot list.
func (id *identity) agentSigners(getenv func(string) string) []ssh.Signer {
	ac, err := dialAgent(getenv)
	if err != nil {
		return nil
	}
	id.closeAgent = func() { _ = ac.Close() }
	ss, _ := agent.NewClient(ac).Signers() // an agent that cannot list holds nothing to sign with
	return ss
}

// noted adds to a refusal that EnvNotRead is set, when it is: someone
// who set it meant aries to use a key, and should learn that it did not.
// The variable's value is never read, so it cannot be repeated.
func (id *identity) noted(e *proto.Error) *proto.Error {
	if !id.notRead {
		return e
	}
	return proto.Errf(e.Code, e.Fix, fmt.Sprintf("%s; %s is set, and aries does not read it: %s holds a key's text, and %s names a key file, by its path",
		e.Message, EnvNotRead, EnvPrivateKey, EnvKeyFile))
}

// unconfigured gathers the keys to offer when none is configured.
func (id *identity) unconfigured(getenv func(string) string, home func() (string, error)) (*identity, error) {
	held := id.agentSigners(getenv)
	inAgent := func(pub ssh.PublicKey) ssh.Signer {
		for _, s := range held {
			if bytes.Equal(s.PublicKey().Marshal(), pub.Marshal()) {
				return s
			}
		}
		return nil
	}
	// No home directory: there are no default identities to try.
	if dir, err := home(); err == nil && dir != "" {
		for _, name := range defaultIdentities {
			path := filepath.Join(dir, ".ssh", name)
			signer, pub, why := readDefaultIdentity(path)
			switch {
			case signer != nil:
				if !id.has(signer.PublicKey()) {
					id.add(signer, "file", path, byDefault)
				}
			case pub != nil && inAgent(pub) != nil:
				if !id.has(pub) {
					id.add(inAgent(pub), "agent", path, byDefault)
				}
			case pub != nil:
				id.skipped = append(id.skipped, fmt.Sprintf("%s: %s, and ssh-agent does not hold %s", safetext.From(path), why, map[bool]string{true: "it", false: "its key"}[strings.HasSuffix(name, "_sk")]))
			case why != "":
				id.skipped = append(id.skipped, safetext.From(path).Quote()+": "+why)
			}
		}
	}
	for _, s := range held {
		if !id.has(s.PublicKey()) {
			id.add(s, "agent", "", byAgent)
		}
	}
	if len(id.signers) == 0 {
		id.close()
		msg := "no SSH key available"
		if len(id.skipped) > 0 {
			msg += "; skipped " + strings.Join(id.skipped, "; ")
		}
		return nil, id.noted(proto.Errf(proto.CodeAuth,
			fmt.Sprintf("name your key file with %s in your environment, keep it under a default name such as ~/.ssh/id_ed25519, or start ssh-agent and `ssh-add` it", EnvKeyFile),
			msg))
	}
	if len(id.signers) > maxOffered {
		id.left = id.keys[maxOffered:]
		id.signers, id.keys = id.signers[:maxOffered], id.keys[:maxOffered]
	}
	return id, nil
}

// readDefaultIdentity reads one default identity file. It returns a
// signer when the file is a private key that needs no passphrase; the
// key's public half and why the file cannot sign, when ssh-agent may
// hold the key; why alone, when the file is there and of no use; and
// nothing when there is no such file, which is the usual case and is not
// reported. It never repeats what a file holds.
func readDefaultIdentity(path string) (signer ssh.Signer, pub ssh.PublicKey, why string) {
	b, err := os.ReadFile(path) //nolint:gosec // a default identity of the user's own ~/.ssh
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, ""
	case err != nil:
		cause := err
		if pe, ok := errors.AsType[*fs.PathError](err); ok {
			cause = pe.Err
		}
		return nil, nil, fmt.Sprintf("it cannot be read (%v)", cause)
	}
	beside := func() ssh.PublicKey {
		pb, err := os.ReadFile(path + ".pub") //nolint:gosec // beside a default identity
		if err != nil {
			return nil
		}
		k, _, _, _, _ := ssh.ParseAuthorizedKey(pb)
		return k
	}
	if strings.HasSuffix(path, "_sk") {
		const hardware = "it is a hardware-backed key, which aries uses only through ssh-agent"
		if pub = beside(); pub == nil {
			return nil, nil, hardware + ", and it has no .pub beside it to ask ssh-agent by"
		}
		return nil, pub, hardware
	}
	s, err := ssh.ParsePrivateKey(b)
	if pm, locked := errors.AsType[*ssh.PassphraseMissingError](err); locked {
		if pub = pm.PublicKey; pub == nil {
			pub = beside()
		}
		if pub == nil {
			return nil, nil, "it is passphrase-protected, and has no .pub beside it to ask ssh-agent by"
		}
		return nil, pub, "it is passphrase-protected"
	}
	if err != nil {
		return nil, nil, "it is not a private key aries can read"
	}
	if mode, open := openToOthers(path); open {
		return nil, nil, fmt.Sprintf("it can be read by other users (mode %04o), so it is not used; fix: %s", mode, safetext.From(path).Command("chmod 600 %s"))
	}
	return s, nil, ""
}

// openToOthers reports whether group or others may read or write the
// private key file at path, and its mode. OpenSSH refuses such a key,
// and aries signs with none. Modes are not checked on Windows.
func openToOthers(path string) (fs.FileMode, bool) {
	if runtime.GOOS == "windows" {
		return 0, false
	}
	fi, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return fi.Mode().Perm(), fi.Mode().Perm()&0o077 != 0
}

// readKeyFile reads the configured key file. It returns a signer when
// the file is a private key that needs no passphrase; otherwise the
// key's public half and why the file itself cannot sign; or a refusal.
// from is what named the file. It never repeats what the file holds.
func readKeyFile(path, from string) (signer ssh.Signer, pub ssh.PublicKey, why string, refusal *proto.Error) {
	unreadable := func(err error) *proto.Error {
		// The cause alone: the path is named already.
		cause := err
		if pe, ok := errors.AsType[*fs.PathError](err); ok {
			cause = pe.Err
		}
		return proto.Errf(proto.CodeAuth,
			fmt.Sprintf("fix key: in %s, or set %s to your key file, or remove both to use ssh-agent", ConfigFile, EnvKeyFile),
			fmt.Sprintf("cannot read key file %s, which %s names: %s", safetext.From(path), from, safetext.From(cause.Error())))
	}
	b, err := os.ReadFile(path) //nolint:gosec // the configured key file
	if errors.Is(err, fs.ErrNotExist) {
		// As OpenSSH does for an IdentityFile whose key is in the agent.
		pb, perr := os.ReadFile(path + ".pub") //nolint:gosec // beside the configured key file
		if perr != nil {
			return nil, nil, "", unreadable(err)
		}
		if k, _, _, _, kerr := ssh.ParseAuthorizedKey(pb); kerr == nil {
			return nil, k, "is not there, only " + safetext.From(filepath.Base(path)+".pub").Quote() + ", the public half", nil
		}
		return nil, nil, "", unreadable(err)
	}
	if err != nil {
		return nil, nil, "", unreadable(err)
	}
	if k, _, _, _, kerr := ssh.ParseAuthorizedKey(b); kerr == nil {
		return nil, k, "holds only the public half", nil
	}
	s, err := ssh.ParsePrivateKey(b)
	if pm, locked := errors.AsType[*ssh.PassphraseMissingError](err); locked {
		// An OpenSSH key file carries its public half unencrypted; an
		// older format needs the .pub beside it.
		pub := pm.PublicKey
		if pub == nil {
			if pb, perr := os.ReadFile(path + ".pub"); perr == nil { //nolint:gosec // beside the configured key file
				pub, _, _, _, _ = ssh.ParseAuthorizedKey(pb)
			}
		}
		if pub == nil {
			return nil, nil, "", proto.Errf(proto.CodeAuth,
				fmt.Sprintf("put its public key beside it as %s and add the key to ssh-agent: %s", safetext.From(path+".pub"), safetext.From(path).Command("ssh-add %s")),
				fmt.Sprintf("key file %s is passphrase-protected, and its public half is not known, so ssh-agent cannot be asked for it", safetext.From(path)))
		}
		return nil, pub, "is passphrase-protected", nil
	}
	if err != nil {
		return nil, nil, "", proto.Errf(proto.CodeAuth,
			fmt.Sprintf("point %s at an OpenSSH private key or its .pub file, or remove it to use ssh-agent", from),
			fmt.Sprintf("cannot parse key file %s: %s", safetext.From(path), safetext.From(err.Error())))
	}
	if mode, open := openToOthers(path); open {
		return nil, nil, "", proto.Errf(proto.CodeAuth, safetext.From(path).Command("chmod 600 %s"),
			fmt.Sprintf("key file %s, which %s names, can be read by other users (mode %04o), so aries does not sign with it, as ssh does not", safetext.From(path), from, mode))
	}
	return s, nil, "", nil
}

// refusedKeys words the server's refusal of every key offered, or of so
// many that it hung up, and returns nil when err is neither. ssh reports
// both only as text: it has no error value to match with errors.Is. The
// refusal lists the keys offered, by fingerprint and where each came
// from, says which were left out or skipped, and names EnvKeyFile.
func (id *identity) refusedKeys(addr string, err error) *proto.Error {
	text := strings.ToLower(err.Error())
	hungUp := strings.Contains(text, "too many authentication failures")
	if !hungUp && !strings.Contains(text, "unable to authenticate") {
		return nil
	}
	return id.noneAccepted(addr, hungUp)
}

// noneAccepted is the refusal of every key offered to addr, or of so
// many that it hung up: the keys, by fingerprint and where each came
// from, which were left out or skipped, and EnvKeyFile.
func (id *identity) noneAccepted(addr string, hungUp bool) *proto.Error {
	if id.from == EnvPrivateKey {
		return id.noted(proto.Errf(proto.CodeAuth,
			fmt.Sprintf("the person sends the key's public half to the aries admin, who adds it with `aries admin key add NAME FILE.pub`; while %s is set, aries offers no other key", EnvPrivateKey),
			fmt.Sprintf("%s accepted no key: aries offered %s, the one key %s holds", addr, id.keys[0].Fingerprint, EnvPrivateKey)))
	}
	if id.from != "" {
		return id.noted(proto.Errf(proto.CodeAuth,
			fmt.Sprintf("send your public key, the .pub of that file, to the aries admin, who adds it with `aries admin key add NAME FILE.pub`; while %s names a key, aries offers no other, so unset it to offer your default identities and ssh-agent's keys instead", id.from),
			fmt.Sprintf("%s accepted no key: aries offered %s, the one key %s names (%s)", addr, id.keys[0].Fingerprint, id.from, safetext.From(id.keys[0].Path))))
	}
	msg := fmt.Sprintf("%s accepted none of the %d keys aries offered: %s", addr, len(id.keys), id.offered())
	if len(id.keys) == 1 {
		msg = fmt.Sprintf("%s accepted no key: aries offered the one key it found, %s", addr, id.offered())
	}
	if hungUp {
		// A server whose MaxAuthTries is below sshd's default.
		msg = fmt.Sprintf("%s closed the connection after too many refused keys: aries had %d to offer (%s), more than this server tries", addr, len(id.keys), id.offered())
	}
	if n := len(id.left); n > 0 {
		msg += fmt.Sprintf("; %d more keys that ssh-agent holds were not offered, since sshd hangs up after a few refused keys", n)
	}
	if len(id.skipped) > 0 {
		msg += "; skipped " + strings.Join(id.skipped, "; ")
	}
	fix := fmt.Sprintf("send your public key (`ssh-add -L` lists ssh-agent's) to the aries admin, who adds it with `aries admin key add NAME FILE.pub`, or name your key file with %s; once a key is accepted, `aries whoami` says which key and principal you are", EnvKeyFile)
	if len(id.left) > 0 || hungUp {
		fix = fmt.Sprintf("name your key, so that aries offers it alone: set %s in your environment to its file, the private key or its .pub; `ssh-add -L` lists what ssh-agent holds", EnvKeyFile)
	}
	return id.noted(proto.Errf(proto.CodeAuth, fix, msg))
}

// quoteStderr is " (who said: "…")" quoting what a program printed on
// stderr, its lines joined by " | " and quoted on one line; or "" when it
// printed nothing.
func quoteStderr(stderr, who string) string {
	s := strings.TrimSpace(stderr)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return " (" + who + " said: " + safetext.From(strings.Join(lines, " | ")).Quote() + ")"
}

// errText is err's text, which may carry what a server, a proxy, a
// certificate or the network said, quoted and cut to maxStatus bytes.
func errText(err error) safetext.Outside {
	if err == nil {
		return safetext.From("")
	}
	return safetext.From(err.Error()).Cut(maxStatus)
}

// capBuffer keeps the first max bytes written to it, or with tail the
// last max.
type capBuffer struct {
	mu   sync.Mutex
	max  int
	tail bool
	b    []byte
}

func (b *capBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	switch {
	case b.tail:
		p = p[max(0, len(p)-b.max):]
		b.b = append(b.b, p...)
		b.b = b.b[max(0, len(b.b)-b.max):]
	case len(b.b) < b.max:
		b.b = append(b.b, p[:min(b.max-len(b.b), len(p))]...)
	}
	return n, nil
}

func (b *capBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.b)
}
