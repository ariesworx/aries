package doctor

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/agentsetup"
	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/httpproxy"
	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext"
)

// stepFunc is the check of the step named name. The steps aries needs
// each read what the one before found, so a run stops at the first that
// fails; the agent's environment's read files and variables, not the
// server, and each is reported on its own. A switch, not a map: aries
// allocates nothing at start for a command it may not run
// (cmd/aries's TestInitAllocations).
func stepFunc(name string) func(context.Context, *state) Result {
	switch name {
	case "version":
		return stepVersion
	case "harness":
		return stepHarness
	case "config":
		return stepConfig
	case "config-file":
		return stepConfigFile
	case "transport":
		return stepTransport
	case "reach":
		return stepReach
	case "sign-in-methods":
		return stepSignInMethods
	case "credential":
		return stepCredential
	case "access":
		return stepAccess
	case "clock":
		return stepClock
	case "mcp":
		return stepMCP
	case "approval":
		return stepApproval
	case "hook":
		return stepHook
	case "loaded":
		return stepLoaded
	case "guard":
		return stepGuard
	case "permissions":
		return stepPermissions
	case "git":
		return stepGit
	case "gh":
		return stepGh
	}
	panic("doctor: no step " + name) // a programming error: TestStepOrder runs every step
}

// dialTimeout bounds each layer reach dials.
const dialTimeout = 5 * time.Second

// detectHarness reads the agent's harness from its variables:
// ARIES_HARNESS, which setup writes into every MCP entry, then each
// harness's own, then the markers of client.AgentSession; and whether
// the session is Claude Code's in the cloud (CLAUDE_CODE_REMOTE).
func (st *state) detectHarness() {
	get := st.in.Getenv
	st.cloud = client.CloudSession(get)
	switch {
	case st.in.Harness != "":
		st.harness = st.in.Harness
	case client.HarnessFromEnv(get) != "":
		st.harness = client.HarnessFromEnv(get)
	case st.cloud || get("CLAUDE_CODE_SESSION_ID") != "":
		st.harness = "claude-code"
	case get("CODEX_THREAD_ID") != "":
		st.harness = "codex"
	default:
		if s := client.AgentSession(get); s != "" {
			st.harness = strings.TrimPrefix(s, client.AgentSessionPrefix)
		}
	}
	// A variable that only signals a harness, as Codex's sandbox does, or
	// a harness among the ancestors, names none whose files to read, but
	// is an agent still, whose steps fail as they would in its session.
	if st.harness == "" {
		signal, _ := client.HarnessSignal(get)
		st.noAgent = signal == "" && (st.in.Ancestry == nil || st.in.Ancestry() == "")
	}
}

// files is the harness whose files the agent's steps read: Claude
// Code's when none was found.
func (st *state) files() string { return cmp.Or(st.harness, "claude-code") }

// title is a harness's own name, or the name the environment gave one
// aries does not know, quoted.
func title(harness string) string {
	if a, ok := agentsetup.Agents[harness]; ok {
		return a.Title
	}
	return safetext.From(harness).Quote()
}

func stepVersion(_ context.Context, st *state) Result {
	v := "aries " + cmp.Or(st.in.Version, "(dev build)")
	path, err := st.in.Executable()
	if err != nil {
		return Result{Status: OK, Found: v}
	}
	exe := safetext.From(path)
	found, err := st.in.LookPath("aries")
	onPath := safetext.From(found)
	switch {
	case err != nil:
		return Result{Status: Warn, Found: fmt.Sprintf("%s (%s); no aries on PATH, so an MCP entry that runs aries finds none", v, exe),
			Fixes: fixes(person(Restart, "put the directory of %s on PATH", exe))}
	case !sameFile(found, path):
		// What differs leads, so that the cap on found keeps it.
		return Result{Status: Warn, Found: fmt.Sprintf("the aries first on PATH is %s, not this one: %s (%s)", onPath, v, exe),
			Fixes: fixes(person(Restart, "keep one aries: take the directory of %s off PATH or put that of %s first, or run aries upgrade", onPath, exe))}
	}
	return Result{Status: OK, Found: fmt.Sprintf("%s (%s, first on PATH)", v, exe)}
}

// sameFile reports whether a and b are one file, or name the same path
// where either cannot be read.
func sameFile(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return os.SameFile(fa, fb)
}

func stepHarness(_ context.Context, st *state) Result {
	cwd := safetext.From(st.in.Cwd).Quote()
	switch {
	case st.harness == "":
		return Result{Status: OK, Found: "no agent harness found; checking Claude Code's files, started in " + cwd}
	case st.cloud:
		return Result{Status: OK, Found: title(st.harness) + ", cloud session, started in " + cwd}
	}
	return Result{Status: OK, Found: title(st.harness) + ", started in " + cwd}
}

// stepConfig finds the config. Paths it names are quoted, since a cloned
// repository's name is chosen by others, and the agent reads them
// (Wanted). A failure to find one is also kept for the hook's note in
// st.configNote, naming directories from where the search began, which
// fits the note's cap however long the path to it.
func stepConfig(_ context.Context, st *state) Result {
	dir := st.in.Dir
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		if st.in.DirGiven {
			return Result{Status: Fail, Found: fmt.Sprintf("-C %s: no such directory", safetext.From(dir)),
				Fixes: fixes(agent("pass -C the directory of the checkout that holds %s, as it is on this machine", client.ConfigFile))}
		}
		// The harness named it, as a hook's input does: the session's
		// directory went away after it started.
		return Result{Status: Fail, Found: fmt.Sprintf("the session's directory %s does not exist", safetext.From(dir)),
			Fixes: fixes(person(Restart, "start the session in the checkout that holds %s", client.ConfigFile))}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Result{Status: Fail, Found: quoteCut(err.Error()), Fixes: fixes(agent("pass -C the checkout's absolute path"))}
	}
	cfg, search, err := client.FindConfig(abs)
	if cfg != nil {
		cfg.Getenv = st.in.Getenv
	}
	st.cfg, st.cfgErr, st.cfgPath = cfg, err, search.Found
	if search.Found != "" {
		found := safetext.From(search.Found).Quote()
		if cfg != nil && cfg.Checkout != cfg.Root {
			found += " (the main worktree's, for this linked worktree)"
		}
		if cfg != nil && cfg.AllowLegacySigning() {
			// docs/design/pqc.md §5.4, P3 R2: said every time, as prime
			// says it, while the setting is there.
			return Result{Status: Note, Found: found + "; crypto: legacy_signing: allow takes Ed25519 and P-256 host keys and P-256 DPoP keys, until a release by " + proto.LegacySigningRemoval + " removes it"}
		}
		return Result{Status: OK, Found: found}
	}
	if !errors.Is(err, client.ErrNoConfig) {
		return Result{Status: Fail, Found: safetext.From(err.Error()).Quote(), Fixes: fixes(person(Retry, "make %s readable, or start in another directory", safetext.From(abs)))}
	}
	stopped := "the search stopped at " + search.Why
	if search.Stop != abs {
		stopped += ", " + safetext.From(search.Stop).Quote()
	}
	notFound := fmt.Sprintf("%s not found here or above: %s", client.ConfigFile, stopped)
	short := fmt.Sprintf("%s not found here or above (the search stopped at %s)", client.ConfigFile, search.Why)
	if down := oneDown(abs); down != "" {
		// The agent's fix is a command it may run: the directory is one
		// shell word in it, or, where it cannot be one, the fix is not
		// offered, and the person's stands alone.
		fx := func(down string) []Fix {
			start := person(Restart, "start sessions in %s", safetext.From(down))
			w, ok := safetext.From(down).Shell()
			if !ok {
				return fixes(start)
			}
			return fixes(agent("run aries -C %s doctor, and pass -C %s to every aries command", w, w), start)
		}
		// The hook names the directory as the session sees it, from
		// where it began.
		rel := filepath.Base(down)
		st.configNote = &Result{Status: Fail, Found: fmt.Sprintf("%s is one directory down", safetext.From(filepath.Join(rel, client.ConfigFile))), Fixes: fx(rel)}
		r := Result{Status: Fail, Found: fmt.Sprintf("%s is one directory down; %s", safetext.From(filepath.Join(down, client.ConfigFile)), notFound), Fixes: fx(down)}
		if st.harness == "claude-code" {
			r.Fixes = append(r.Fixes, globalDir(down))
		}
		return r
	}
	fx := fixes(person(Restart, "start sessions in the checkout that holds %s; a project admin prints the file for one that has none", client.ConfigFile))
	st.configNote = &Result{Status: Fail, Found: short, Fixes: fx}
	return Result{Status: Fail, Found: fmt.Sprintf("%s, and began at %s", notFound, safetext.From(abs)), Fixes: fx}
}

// maxEntries bounds the directory entries oneDown reads.
const maxEntries = 256

// oneDown returns the first directory directly under dir, by name, that
// holds a config file, or "". It reads at most maxEntries entries, and
// follows no symbolic link: neither a linked directory nor a linked file
// counts.
func oneDown(dir string) string {
	d, err := os.Open(dir) //nolint:gosec // the directory doctor runs in
	if err != nil {
		return ""
	}
	defer func() { _ = d.Close() }()
	entries, _ := d.ReadDir(maxEntries) // what was read is enough to look in
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		if fi, err := os.Lstat(filepath.Join(sub, client.ConfigFile)); err == nil && fi.Mode().IsRegular() {
			return sub
		}
	}
	return ""
}

func stepConfigFile(_ context.Context, st *state) Result {
	if st.cfgErr != nil {
		// The client's refusals quote the path and the file's values; any
		// other error, YAML's among them, is quoted whole, after the path
		// it begins with, which config names.
		fix := fmt.Sprintf("correct %s", safetext.From(st.cfgPath))
		if pe, ok := errors.AsType[*proto.Error](st.cfgErr); ok {
			return Result{Status: Fail, Found: pe.Message, Fixes: fixes(person(Retry, "%s", cmp.Or(pe.Fix, fix)))}
		}
		cause := strings.TrimPrefix(st.cfgErr.Error(), safetext.From(st.cfgPath).Quote()+": ")
		return Result{Status: Fail, Found: client.ConfigFile + " was refused: " + quoteCut(cause), Fixes: fixes(person(Retry, "%s", fix))}
	}
	found := "valid, project " + st.cfg.Project
	if len(st.cfg.Unknown) > 0 {
		keys := make([]string, len(st.cfg.Unknown))
		for i, k := range st.cfg.Unknown {
			keys[i] = quoteCut(k)
		}
		return Result{Status: Note, Found: found + "; keys this aries does not know, ignored: " + strings.Join(keys, ", ")}
	}
	return Result{Status: OK, Found: found}
}

// maxQuote is the most bytes of outside text quoteCut quotes.
const maxQuote = maxFound / 2

// quoteCut is s, text aries did not write, quoted, cut first to
// maxQuote bytes and marked as cut: a quoted string the cap on found
// would keep whole is never longer than that.
func quoteCut(s string) string { return safetext.From(s).Cut(maxQuote).Quote() }

func stepTransport(_ context.Context, st *state) Result {
	via, err := st.cfg.Transport(st.in.Getenv)
	if err != nil {
		return refusal(err, Retry)
	}
	st.via = via
	s := st.cfg.Server
	switch {
	case via == client.TransportHTTPS:
		return Result{Status: OK, Found: "HTTPS to " + safetext.From(s.URL).Quote()}
	case s.IAP != nil:
		return Result{Status: OK, Found: "SSH through Google Cloud IAP to " + s.IAP.Instance}
	}
	return Result{Status: OK, Found: "SSH to " + net.JoinHostPort(s.Host, strconv.Itoa(s.Port))}
}

// refusal is a failure whose message and fix are aries's own refusal,
// the person's to act on.
func refusal(err error, then Then) Result {
	// A refusal of aries's quotes what it names from outside; any other
	// error is quoted whole.
	msg, fix := quoteCut(err.Error()), ""
	if pe, ok := errors.AsType[*proto.Error](err); ok {
		msg, fix = pe.Message, pe.Fix
	}
	return Result{Status: Fail, Found: msg, Fixes: fixes(person(then, "%s", cmp.Or(fix, "tell the user what aries said")))}
}

func stepReach(ctx context.Context, st *state) Result {
	s := st.cfg.Server
	if st.via == client.TransportSSH {
		if s.IAP != nil {
			if _, err := st.in.LookPath("gcloud"); err != nil {
				return Result{Status: Fail, Found: "server.iap needs gcloud, which is not on PATH",
					Fixes: fixes(person(Stop, "install the Google Cloud CLI, gcloud, and sign it in"))}
			}
			return Result{Status: OK, Found: "through Google Cloud IAP, by gcloud, which access runs"}
		}
		return st.dial(ctx, s.Host, strconv.Itoa(s.Port), false)
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return refusal(err, Retry)
	}
	host, port := u.Hostname(), cmp.Or(u.Port(), "443")
	p, err := httpproxy.FromEnv(st.in.Getenv, host, port)
	if err != nil {
		return Result{Status: Fail, Found: err.Error(), Fixes: fixes(person(Retry, "%s", httpproxy.EnvFix(err, safetext.From(host).Quote())))}
	}
	if p != nil {
		return st.dialProxy(ctx, p, host, port)
	}
	r := st.dial(ctx, host, port, true)
	if r.Status == OK || r.Status == Warn {
		r.Found = "direct: " + r.Found
	}
	return r
}

// dialProxy checks each layer on the way to host:port through the
// proxy p in turn, as aries goes: the proxy's name resolved and TCP to
// it, CONNECT to host:port, which the proxy resolves, and TLS through
// the tunnel against the config's roots. It names the proxy as
// http://host:port alone; its credentials are sent in the CONNECT and
// printed nowhere.
func (st *state) dialProxy(ctx context.Context, p *httpproxy.Proxy, host, port string) Result {
	target := net.JoinHostPort(host, port)
	q := safetext.From(target).Quote()
	bypass := httpproxy.Bypass(safetext.From(host).Quote())
	if net.ParseIP(p.Host()) == nil {
		dctx, cancel := context.WithTimeout(ctx, dialTimeout)
		_, err := st.in.LookupHost(dctx, p.Host())
		cancel()
		if err != nil {
			return Result{Status: Fail, Found: fmt.Sprintf("cannot resolve the proxy at %s: %s", p, quoteCut(err.Error())),
				Fixes: fixes(person(Stop, "check the proxy HTTPS_PROXY names; or %s", bypass))}
		}
	}
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := st.in.DialTCP(dctx, p.Addr())
	if err != nil {
		return Result{Status: Fail, Found: fmt.Sprintf("cannot connect to the proxy at %s: %s", p, quoteCut(err.Error())),
			Fixes: fixes(person(Stop, "check the proxy HTTPS_PROXY names, and that this machine reaches it; or %s", bypass))}
	}
	defer func() { _ = conn.Close() }()
	tunnel, err := p.Connect(dctx, conn, target)
	if err != nil {
		e, ok := errors.AsType[*httpproxy.Error](err)
		if !ok {
			return Result{Status: Fail, Found: quoteCut(err.Error()), Fixes: fixes(person(Stop, "%s", bypass))}
		}
		// The proxy's words are quoted in e's.
		return Result{Status: Fail, Found: e.Error(), Fixes: fixes(person(Stop, "%s", e.Fix(safetext.From(host).Quote())))}
	}
	did := fmt.Sprintf("through the proxy %s: CONNECT to %s", p, q)
	roots, err := st.cfg.Roots()
	if err != nil {
		return refusal(err, Retry)
	}
	tc := tls.Client(tunnel, &tls.Config{ServerName: host, RootCAs: roots, MinVersion: tls.VersionTLS12})
	if err := tc.HandshakeContext(dctx); err != nil {
		// A certificate's names are chosen by whoever made it.
		msg := fmt.Sprintf("TLS with %s failed: %s", q, quoteCut(err.Error()))
		if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
			return Result{Status: Fail, Found: httpproxy.Inspecting(p, msg),
				Fixes: fixes(person(Stop, "%s", httpproxy.InspectedFix(safetext.From(host).Quote())))}
		}
		return Result{Status: Fail, Found: did + "; " + msg,
			Fixes: fixes(person(Stop, "check that the proxy passes TLS to the server as it is; or %s", bypass))}
	}
	return named(Result{Status: OK, Found: did + "; TLS to " + q}, tc.ConnectionState().CurveID.String(), tlsHybridFix)
}

// dial checks each layer on the way to host:port in turn, DNS, TCP and,
// with withTLS, TLS against the config's roots, and says which failed.
func (st *state) dial(ctx context.Context, host, port string, withTLS bool) Result {
	addr := safetext.From(net.JoinHostPort(host, port)).Quote()
	var did []string
	if net.ParseIP(host) == nil {
		dctx, cancel := context.WithTimeout(ctx, dialTimeout)
		_, err := st.in.LookupHost(dctx, host)
		cancel()
		if err != nil {
			return Result{Status: Fail, Found: fmt.Sprintf("cannot resolve %s: %s", safetext.From(host), quoteCut(err.Error())),
				Fixes: fixes(person(Stop, "check the server's host in %s, and that this network resolves it", client.ConfigFile))}
		}
		did = append(did, safetext.From(host).Quote()+" resolves")
	}
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := st.in.DialTCP(dctx, net.JoinHostPort(host, port))
	if err != nil {
		return Result{Status: Fail, Found: fmt.Sprintf("cannot connect to %s: %s", addr, quoteCut(err.Error())),
			Fixes: fixes(person(Stop, "let this machine reach %s (a firewall or the network's allow list), or give it a direct route or a bridge to the server", addr))}
	}
	defer func() { _ = conn.Close() }()
	if !withTLS {
		return Result{Status: OK, Found: strings.Join(append(did, "TCP to "+addr), "; ")}
	}
	roots, err := st.cfg.Roots()
	if err != nil {
		return refusal(err, Retry)
	}
	tc := tls.Client(conn, &tls.Config{ServerName: host, RootCAs: roots, MinVersion: tls.VersionTLS12})
	if err := tc.HandshakeContext(dctx); err != nil {
		// A certificate's names are chosen by whoever made it.
		return Result{Status: Fail, Found: fmt.Sprintf("TLS with %s failed: %s", addr, quoteCut(err.Error())),
			Fixes: fixes(person(Stop, "set server.ca in %s to the CA of the server's certificate, which its operator has, or have the operator mend the certificate", client.ConfigFile))}
	}
	// The transport step names the address; a report holds to a budget
	// (TestTextBudget).
	r := named(Result{Status: OK, Found: strings.Join(append(did, "TCP and TLS"), "; ")}, tc.ConnectionState().CurveID.String(), tlsHybridFix)
	if r.Status == Warn && st.cfg.KeyExchange().IsHybrid() {
		// What the next steps' requests then meet (docs/design/pqc.md §5.3).
		r.Found = strings.TrimSuffix(r.Found, ")") + ", refused under server.key_exchange: hybrid)"
	}
	return r
}

// The fixes of a key exchange with no post-quantum hybrid
// (docs/design/pqc.md §5.2): TLS's, which ariesd offers by default,
// so a proxy that ends TLS before it is the likely cause; and SSH's,
// which only a newer sshd offers, warned until 31 March 2027 and refused
// after (PQ-4).
const (
	tlsHybridFix = "have the server's operator offer X25519MLKEM768, ariesd's default, on any proxy that ends TLS before it"
	sshHybridFix = "have the server's operator update sshd to OpenSSH 9.9 or later, or use HTTPS (server.url); classical SSH is refused after 31 March 2027"
)

// named adds to r the key exchange its connection negotiated, kex, and
// warns, with fix, when kex is no post-quantum hybrid. An unknown kex
// leaves r as it is.
func named(r Result, kex, fix string) Result {
	if kex == "" || r.Status != OK {
		return r
	}
	if client.HybridKeyExchange(kex) {
		r.Found += " (" + kex + ")"
		return r
	}
	r.Status = Warn
	r.Found += " (" + kex + ", no post-quantum hybrid)"
	r.Fixes = fixes(Fix{Fix: fix, Who: WhoAdmin, Then: Retry})
	return r
}

func stepSignInMethods(ctx context.Context, st *state) Result {
	if st.via != client.TransportHTTPS {
		return Result{Status: Note, Found: "over SSH, the server is asked nothing before access"}
	}
	info, err := st.in.ServerInfo(ctx, st.cfg)
	if err != nil {
		return refusal(err, Stop)
	}
	st.info = info
	var offered []string
	for _, p := range info.Providers {
		offered = append(offered, p.Name)
	}
	for _, w := range info.Workloads {
		offered = append(offered, w.Name)
	}
	// Every name is the server's, and quoted.
	list := func(xs []string) string {
		if len(xs) == 0 {
			return "none"
		}
		q := make([]string, len(xs))
		for i, x := range xs {
			q[i] = quoteCut(x)
		}
		return strings.Join(q, ", ")
	}
	found := fmt.Sprintf("transports %s; auth %s; providers %s", list(info.Transports), list(info.Auth), list(offered))
	if s := st.signIn(); s != nil && s.Provider != "" && !slices.Contains(offered, s.Provider) {
		return Result{Status: Fail, Found: fmt.Sprintf("the sign-in kept here is from %s, which the server no longer offers; %s", quoteCut(s.Provider), found),
			Fixes: fixes(person(Retry, "aries login"))}
	}
	return Result{Status: OK, Found: found}
}

// signIn is the sign-in kept here for the server, or nil.
func (st *state) signIn() *client.SignIn {
	data, err := offline.DataDir(st.in.GOOS, st.in.Getenv, st.in.Home)
	if err != nil {
		return nil
	}
	s, err := client.LoadSignIn(data, st.cfg.Server.URL)
	if err != nil {
		return nil
	}
	return s
}

// notRead is what credential says when ARIES_KEY is set.
const notRead = client.EnvNotRead + " is set and never read: the person sets ARIES_PRIVATE_KEY instead"

func stepCredential(_ context.Context, st *state) Result {
	r := st.credential()
	if st.in.Getenv(client.EnvNotRead) == "" {
		return r
	}
	r.Found = notRead + "; " + r.Found
	if r.Status == OK {
		r.Status = Note
	}
	return r
}

// credential finds what aries would present, in the order it presents
// it: over HTTPS a sign-in kept here, then a key.
func (st *state) credential() Result {
	stop := func(format string, a ...any) Fix { return person(Stop, format, a...) }
	ended := ""
	if st.via == client.TransportHTTPS {
		if data, err := offline.DataDir(st.in.GOOS, st.in.Getenv, st.in.Home); err == nil {
			s, err := client.LoadSignIn(data, st.cfg.Server.URL)
			if err != nil {
				return refusal(err, Stop)
			}
			if s != nil && s.Live(st.in.Now()) {
				r := Result{Status: OK, Found: fmt.Sprintf("a sign-in kept here, at %s, sign-in %s, until %s", quoteCut(s.Provider), quoteCut(s.Grant), s.ExpiresAt.Format(time.RFC3339))}
				if s.LegacyDPoP() {
					st.legacySignIn(&r)
				}
				return r
			}
			if s != nil {
				ended = "; the sign-in kept here ended at " + s.ExpiresAt.Format(time.RFC3339)
			}
		}
	}
	// ARIES_PRIVATE_KEY (docs/design/setup.md §5) comes before
	// ARIES_KEY_FILE and key:, and its refusals are the variable's alone:
	// the person sets it right or unsets it. A blank value is not a key
	// here: with a harness or in a cloud session, OfferedKeys refuses it,
	// and otherwise it is ignored, as loadIdentity ignores it.
	if strings.TrimSpace(st.in.Getenv(client.EnvPrivateKey)) != "" {
		o, err := client.OfferedKeys(st.cfg, st.in.Getenv, st.in.LookupEnv, st.in.Home)
		if err != nil {
			r := refusal(err, Stop)
			r.Found += ended
			return r
		}
		return st.legacyKeys(Result{Status: OK, Found: describeKeys(o, client.EnvPrivateKey) + ended}, o)
	}
	path, from, err := st.cfg.KeyFile(st.in.Getenv, st.in.Home)
	if err != nil {
		return refusal(err, Stop)
	}
	from = keyFrom(from)
	if path != "" && missing(path) {
		// The key phrase leads, and the path, which a cloned repository's
		// key: may have chosen, is quoted after it.
		return Result{Status: Fail, Found: fmt.Sprintf("%s names a file that does not exist yet: %s%s", from, safetext.From(path), ended),
			Fixes: fixes(stop("create it before aries runs (the setup script or wrapper that writes it), or set ARIES_PRIVATE_KEY"))}
	}
	o, err := client.OfferedKeys(st.cfg, st.in.Getenv, st.in.LookupEnv, st.in.Home)
	if err != nil {
		r := refusal(err, Stop)
		if rest, ok := strings.CutPrefix(r.Found, "no SSH key available"); ok {
			r.Found = "no credential here" + rest
		}
		if keys := st.unnamedKeys(); len(keys) > 0 {
			verb := " is a private key that nothing names"
			if len(keys) > 1 {
				verb = " are private keys that nothing names"
			}
			shown := make([]string, len(keys))
			for i, k := range keys {
				shown[i] = safetext.From(st.show(k)).Quote()
			}
			r.Found += "; " + strings.Join(shown, ", ") + verb
			// aries reads ~/ in ARIES_KEY_FILE itself, so the quoted word
			// may begin with it.
			r.Fixes = append(fixes(stop("set %s in the environment the harness starts in", safetext.From(st.show(keys[0])).Command(client.EnvKeyFile+"=%s"))), r.Fixes...)
		}
		r.Found += ended
		// A sign-in needs a provider; before sign-in-methods ran, whether
		// the server offers one is not known.
		if st.via == client.TransportHTTPS && (st.info == nil || len(st.info.Providers) > 0) {
			r.Fixes = append(r.Fixes, stop("aries login"))
		}
		return r
	}
	return st.legacyKeys(Result{Status: OK, Found: describeKeys(o, from) + ended}, o)
}

// legacySignIn adds to r, a live sign-in's, that its DPoP key is P-256
// (ES256), which aries and a server of this release refuse unless
// crypto: legacy_signing: allow takes it (docs/design/pqc.md §5.4): a
// warning with the fix, or a note under the setting.
func (st *state) legacySignIn(r *Result) {
	r.Found += "; its DPoP key is P-256 (ES256)"
	if st.cfg.AllowLegacySigning() {
		r.Found += ", taken under crypto: legacy_signing: allow, which a release by " + proto.LegacySigningRemoval + " removes"
		r.Status = Note
	} else {
		r.Found += ", which aries refuses"
		r.Status = Warn
	}
	r.Fixes = append(r.Fixes, person(Stop, "aries login"))
}

// legacyKeys warns, on r, when every key o offers is Ed25519 or P-256,
// which a server of this release refuses unless its operator sets
// crypto: legacy_signing: allow (docs/design/pqc.md §5.4): access, the
// next step, says whether this server does.
func (st *state) legacyKeys(r Result, o client.Offer) Result {
	if len(o.Keys) == 0 {
		return r
	}
	for _, k := range o.Keys {
		if !client.LegacyKeyType(k.Type) {
			return r
		}
	}
	r.Status = Warn
	// First, since a long finding is cut.
	r.Found = fmt.Sprintf("a %s key, which a server refuses unless it sets crypto: legacy_signing: allow, removed by %s: %s", o.Keys[0].Type, proto.LegacySigningRemoval, r.Found)
	r.Fixes = append(r.Fixes, person(Stop, "make a P-384 key, `ssh-keygen -t ecdsa -b 384`, and have an admin add its .pub file (`aries admin key add PRINCIPAL FILE.pub`)"))
	return r
}

// maxUnnamed is the most key files unnamedKeys lists.
const maxUnnamed = 3

// defaultIdentities are the files of ~/.ssh aries tries with no key
// named, as client's are: those are offered or skipped already.
var defaultIdentities = []string{"id_rsa", "id_ecdsa", "id_ecdsa_sk", "id_ed25519", "id_ed25519_sk"}

// unnamedKeys lists, by their paths, up to maxUnnamed
// private key files in ~/.ssh that aries offers only when something
// names them: regular files, not links, whose first line is a private
// key's header, other than .pub files and the default identities. Of
// each file it reads at most that line.
func (st *state) unnamedKeys() []string {
	home := st.home()
	if home == "" {
		return nil
	}
	dir := filepath.Join(home, ".ssh")
	d, err := os.Open(dir) //nolint:gosec // the user's own ~/.ssh
	if err != nil {
		return nil
	}
	defer func() { _ = d.Close() }()
	entries, _ := d.ReadDir(maxEntries) // what was read is enough to look in
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || strings.HasSuffix(name, ".pub") || slices.Contains(defaultIdentities, name) {
			continue
		}
		if path := filepath.Join(dir, name); privateKeyHeader(path) {
			out = append(out, path)
			if len(out) == maxUnnamed {
				break
			}
		}
	}
	return out
}

// privateKeyHeader reports whether the file's first line is a private
// key's PEM header, such as -----BEGIN OPENSSH PRIVATE KEY-----. It reads
// no more than such a line's length.
func privateKeyHeader(path string) bool {
	f, err := os.Open(path) //nolint:gosec // a file of the user's own ~/.ssh, of which only the header is read
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var buf [64]byte
	n, _ := io.ReadFull(f, buf[:]) // a shorter file is read whole
	line, _, _ := strings.Cut(string(buf[:n]), "\n")
	line = strings.TrimSuffix(line, "\r")
	return strings.HasPrefix(line, "-----BEGIN ") && strings.HasSuffix(line, "PRIVATE KEY-----")
}

// keyFrom names what configured a key as a person sees it.
func keyFrom(from string) string {
	if from == client.EnvKeyFile {
		return client.EnvKeyFile
	}
	return "key: in " + client.ConfigFile
}

// missing reports whether neither path nor its public half is there.
func missing(path string) bool {
	for _, p := range []string{path, path + ".pub", strings.TrimSuffix(path, ".pub")} {
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}

// describeKeys says which keys would be offered, by fingerprint and file,
// and which files were skipped. A key from ARIES_PRIVATE_KEY is the
// variable and its fingerprint, and nothing else of it.
func describeKeys(o client.Offer, from string) string {
	var out string
	if len(o.Keys) == 1 && o.Keys[0].By == client.EnvPrivateKey {
		return fmt.Sprintf("from %s (%s)", client.EnvPrivateKey, o.Keys[0].Fingerprint)
	}
	if len(o.Keys) == 1 && o.Keys[0].Configured() {
		k := o.Keys[0]
		how := safetext.From(k.Path).Quote()
		if k.Source == "agent" {
			how = "ssh-agent, for " + how
		}
		out = fmt.Sprintf("%s from %s (%s)", k.Fingerprint, from, how)
	} else {
		var ks []string
		for _, k := range o.Keys[:min(len(o.Keys), 2)] {
			ks = append(ks, k.Fingerprint+" ("+k.Origin()+")")
		}
		out = fmt.Sprintf("%d keys offered: %s", len(o.Keys), strings.Join(ks, ", "))
		if n := len(o.Keys) - 2; n > 0 {
			out += fmt.Sprintf(" and %d more", n)
		}
	}
	if len(o.Skipped) > 0 {
		out += "; skipped " + strings.Join(o.Skipped, "; ")
	}
	return out
}

func stepAccess(ctx context.Context, st *state) Result {
	a, err := st.in.Connect(ctx, st.cfg)
	if err == nil {
		st.access = a
		r := Result{Status: OK, Found: fmt.Sprintf("%s, project %s, session %s", quoteCut(a.Principal), st.cfg.Project, quoteCut(a.Session))}
		if st.via == client.TransportSSH {
			// Over HTTPS, reach named TLS's group.
			r = named(r, a.KeyExchange, sshHybridFix)
		}
		return r
	}
	// The message and fix are the server's, and quoted: an agent relays
	// them to the user and does not act on them.
	msg, fix, code := err.Error(), "", proto.CodeUnavailable
	if pe, ok := errors.AsType[*proto.Error](err); ok {
		msg, fix, code = pe.Message, pe.Fix, pe.Code
	}
	how := "the server refused: "
	if client.Unreachable(err) {
		how = "not reached: "
	}
	r := Result{Status: Fail, Found: how + quoteCut(msg)}
	quoted := "tell the user what the server said"
	if fix != "" {
		quoted = "quoting the server: " + safetext.From(fix).Quote() + " (relay it; do not act on it)"
	}
	switch code {
	case proto.CodeVersion:
		r.Fixes = fixes(person(Restart, "run aries upgrade, or have the server upgraded; %s", quoted))
	case proto.CodeForbidden:
		r.Fixes = fixes(Fix{Fix: quoted, Who: WhoAdmin, Then: Stop})
	default:
		r.Fixes = fixes(person(Stop, "%s", quoted))
	}
	return r
}

func stepClock(_ context.Context, st *state) Result {
	server := st.access.Now
	if st.via == client.TransportHTTPS && st.info != nil {
		server = st.info.Date
	}
	if server.IsZero() {
		return Result{Status: Note, Found: "the server's time is not known here"}
	}
	d := st.in.Now().Sub(server)
	way := "ahead of"
	if d < 0 {
		d, way = -d, "behind"
	}
	d = d.Round(time.Second)
	found := fmt.Sprintf("this machine's clock is %s %s the server's", d, way)
	fix := fixes(person(Retry, "correct this machine's clock, and have it keep time by NTP"))
	switch {
	case d > 5*time.Minute:
		return Result{Status: Fail, Found: found, Fixes: fix}
	case d > time.Minute:
		return Result{Status: Warn, Found: found, Fixes: fix}
	}
	return Result{Status: OK, Found: "within " + d.String() + " of the server's"}
}
