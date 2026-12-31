package relay

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/eventbus/cesink"
	"github.com/ariesworx/aries/internal/lazyregexp"
	"github.com/ariesworx/aries/internal/pqtls"
	"github.com/ariesworx/aries/internal/telemetry"
	"go.yaml.in/yaml/v3"
)

// Defaults and bounds of the config (docs/relay.md has the table). The
// receiver's caps mirror the sink's (internal/eventbus/cesink).
const (
	DefaultPollInterval = 30 * time.Second
	MinPollInterval     = 5 * time.Second
	MaxPollInterval     = 10 * time.Minute

	DefaultSource  = "aries/aries-relay"
	DefaultAdapter = AdapterStdout
	DefaultListen  = "127.0.0.1:9467"

	DefaultProjects = 50
	MaxProjects     = 500

	// DefaultPage is a page's events: the most `events` returns.
	DefaultPage = 1000
	MaxPage     = 1000

	DefaultPagesPerSecond = 10
	MaxPagesPerSecond     = 100

	DefaultRequestTimeout = 30 * time.Second
	MinRequestTimeout     = time.Second
	MaxRequestTimeout     = 2 * time.Minute

	DefaultPublishTimeout = 10 * time.Second
	MinPublishTimeout     = time.Second
	MaxPublishTimeout     = time.Minute

	DefaultReceiverHeader = "Authorization"
	DefaultBuffer         = cesink.DefaultBuffer
	MaxBuffer             = cesink.MaxBuffer
	DefaultBatchEvents    = cesink.DefaultBatchEvents
	MaxBatchEvents        = cesink.MaxBatchEvents
	DefaultBatchBytes     = cesink.DefaultBatchBytes
	MinBatchBytes         = cesink.MinBatchBytes
	MaxBatchBytes         = cesink.MaxBatchBytes
	DefaultRate           = cesink.DefaultRate
	MaxRate               = cesink.MaxRate

	// maxSource is the longest CloudEvents source taken, as the sink's.
	maxSource = 256
	// maxSecretFile is the most of a header file read: a line.
	maxSecretFile = 8 << 10
)

// The adapters: stdout, and NATS, core or JetStream (nats:).
const (
	AdapterStdout = "stdout"
	AdapterNATS   = "nats"
)

// adapters are the values adapter: takes.
var adapters = []string{AdapterStdout, AdapterNATS}

// Off is the value of a listen: that serves nothing.
const Off = "off"

// DefaultConfig is the config file read when -config names none.
const DefaultConfig = "/etc/aries-relay/relay.yaml"

// Config is relay.yaml.
type Config struct {
	// Server names the server as .aries.yaml's server: does: url (and
	// ca) for HTTPS, or host, port, user and host_key(s) for SSH.
	Server yaml.Node `yaml:"server"`
	// Key is the key file the relay signs in with, absolute or relative
	// to the config's directory; the only key it offers.
	Key string `yaml:"key"`
	// Workload signs the relay in as a service principal with its
	// platform's token, in place of a key.
	Workload *Workload `yaml:"workload"`
	// DataDir holds the cursors, and a workload's sign-in: a directory
	// that is the relay's user's alone.
	DataDir string `yaml:"data_dir"`
	// Projects are the ids of the projects whose logs the relay reads.
	Projects []string `yaml:"projects"`
	// PollInterval is how often each log is read whatever rings.
	PollInterval time.Duration `yaml:"poll_interval"`
	// Source is the CloudEvents source of the log's events.
	Source string `yaml:"source"`
	// Adapter is where the events go.
	Adapter string `yaml:"adapter"`
	// NATS is the NATS adapter's settings, set with adapter: nats alone.
	NATS *NATSConfig `yaml:"nats"`
	// Listen is the loopback address of /metrics, /healthz and /readyz;
	// "off" serves none.
	Listen   string         `yaml:"listen"`
	Receiver ReceiverConfig `yaml:"receiver"`
	Limits   Limits         `yaml:"limits"`

	// dir is the config's directory; clients are the projects' configs.
	dir     string
	clients map[string]*client.Config
	// header is the receiver's credential, read from its header_file.
	header string
}

// Workload is a service principal's sign-in (docs/ci.md, transport.md
// §7): its platform and the server's provider for it.
type Workload struct {
	Kind     string `yaml:"kind"`
	Provider string `yaml:"provider"`
}

// ReceiverConfig is receiver:, the receiver of the sink's POSTs
// (event-export.md §4.2).
type ReceiverConfig struct {
	// Listen is HOST:PORT, HOST a literal IP: a loopback one, or any
	// with TLSCert and TLSKey. Off (the default) serves no receiver.
	Listen  string `yaml:"listen"`
	TLSCert string `yaml:"tls_cert"`
	TLSKey  string `yaml:"tls_key"`
	// Header names the header that carries the credential, as the
	// sink's events.header does; HeaderFile holds its value.
	Header     string `yaml:"header"`
	HeaderFile string `yaml:"header_file"`
	// Buffer caps the events in flight across POSTs; BatchEvents and
	// BatchBytes one POST; Rate the events a second taken.
	Buffer      int `yaml:"buffer"`
	BatchEvents int `yaml:"batch_events"`
	BatchBytes  int `yaml:"batch_bytes"`
	Rate        int `yaml:"rate"`
	// KeyExchange is pqtls.Hybrid, the default with TLSCert, which
	// refuses a sink that offers no post-quantum hybrid and implies TLS
	// 1.3, or pqtls.Any, the opt-out that warns, until a release by
	// pqtls.Removal removes it (docs/design/pqc.md §5.3). Setting it
	// needs TLSCert.
	KeyExchange string `yaml:"key_exchange"`
}

// Limits bound what the relay asks of the server and of its adapter.
type Limits struct {
	// Projects caps the projects listed, and the project label.
	Projects int `yaml:"projects"`
	// Page is the events asked for in one read.
	Page int `yaml:"page"`
	// PagesPerSecond caps the reads of every project together.
	PagesPerSecond int `yaml:"pages_per_second"`
	// RequestTimeout bounds a connection's start and each request.
	RequestTimeout time.Duration `yaml:"request_timeout"`
	// PublishTimeout bounds the adapter's taking one page or one POST.
	PublishTimeout time.Duration `yaml:"publish_timeout"`
}

var uuidRE = lazyregexp.New(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Load reads the config file at path. A file others may write is
// refused: it names the key the relay offers and the server it trusts.
func Load(path string) (*Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	b, err := os.ReadFile(abs) //nolint:gosec // the operator's config, named on the command line
	if err != nil {
		return nil, fmt.Errorf("relay: read the config: %w; fix: name relay.yaml with -config (docs/relay.md)", err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("relay: %w", err)
		}
		if fi.Mode().Perm()&0o022 != 0 {
			return nil, fmt.Errorf("relay: %s is mode %04o, which others can write; fix: chmod go-w %s", abs, fi.Mode().Perm(), abs)
		}
	}
	return Parse(b, filepath.Dir(abs))
}

// Parse reads a config whose relative paths start at dir, fills in the
// defaults and checks every value, reading the receiver's header file.
// Each refusal names a fix.
func Parse(b []byte, dir string) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var c Config
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return nil, refuse("%v", "correct relay.yaml (docs/relay.md lists its keys)", err)
	}
	c.dir = dir
	c.defaults()
	if err := c.check(); err != nil {
		return nil, err
	}
	return &c, nil
}

// refuse is a refusal of the config with its fix.
func refuse(format, fix string, args ...any) error {
	return fmt.Errorf("relay: "+format+"; fix: "+fix, args...)
}

func (c *Config) defaults() {
	set := func(d *time.Duration, def time.Duration) {
		if *d == 0 {
			*d = def
		}
	}
	setInt := func(n *int, def int) {
		if *n == 0 {
			*n = def
		}
	}
	setStr := func(s *string, def string) {
		if *s == "" {
			*s = def
		}
	}
	set(&c.PollInterval, DefaultPollInterval)
	setStr(&c.Source, DefaultSource)
	setStr(&c.Adapter, DefaultAdapter)
	setStr(&c.Listen, DefaultListen)
	r := &c.Receiver
	setStr(&r.Listen, Off)
	setStr(&r.Header, DefaultReceiverHeader)
	setInt(&r.Buffer, DefaultBuffer)
	setInt(&r.BatchEvents, DefaultBatchEvents)
	setInt(&r.BatchBytes, DefaultBatchBytes)
	setInt(&r.Rate, DefaultRate)
	l := &c.Limits
	setInt(&l.Projects, DefaultProjects)
	setInt(&l.Page, DefaultPage)
	setInt(&l.PagesPerSecond, DefaultPagesPerSecond)
	set(&l.RequestTimeout, DefaultRequestTimeout)
	set(&l.PublishTimeout, DefaultPublishTimeout)
}

// within refuses n outside lo..hi, naming key.
func within(key string, n, lo, hi int) error {
	if n < lo || n > hi {
		return refuse("%s: %d is not from %d to %d", "set "+key+" within that, or leave it out for the default", key, n, lo, hi)
	}
	return nil
}

// withinD refuses d outside lo..hi, naming key.
func withinD(key string, d, lo, hi time.Duration) error {
	if d < lo || d > hi {
		return refuse("%s: %s is not from %s to %s", "set "+key+" within that, or leave it out for the default", key, d, lo, hi)
	}
	return nil
}

func (c *Config) check() error {
	l, r := c.Limits, c.Receiver
	switch {
	case c.Server.Kind == 0:
		return refuse("server: is not set", "name the server under server: as .aries.yaml does: url: for HTTPS, or host: and host_key: for SSH")
	case len(c.Projects) == 0:
		return refuse("projects: lists no project", "list the ids of the projects whose logs to read under projects:, as each one's .aries.yaml names it")
	case c.DataDir == "":
		return refuse("data_dir: is not set", "set data_dir: to a directory of the relay's own, mode 0700, where its cursors are kept")
	case !filepath.IsAbs(c.DataDir):
		return refuse("data_dir: %q is not an absolute path", "give the data directory's absolute path", c.DataDir)
	case !slices.Contains(adapters, c.Adapter):
		return refuse("adapter: %q is not one of %s", "set adapter: to one of those", c.Adapter, strings.Join(adapters, ", "))
	}
	for _, err := range []error{
		within("limits.projects", l.Projects, 1, MaxProjects),
		within("limits.page", l.Page, 1, MaxPage),
		within("limits.pages_per_second", l.PagesPerSecond, 1, MaxPagesPerSecond),
		withinD("limits.request_timeout", l.RequestTimeout, MinRequestTimeout, MaxRequestTimeout),
		withinD("limits.publish_timeout", l.PublishTimeout, MinPublishTimeout, MaxPublishTimeout),
		withinD("poll_interval", c.PollInterval, MinPollInterval, MaxPollInterval),
		within("receiver.buffer", r.Buffer, 1, MaxBuffer),
		within("receiver.batch_events", r.BatchEvents, 1, MaxBatchEvents),
		within("receiver.batch_bytes", r.BatchBytes, MinBatchBytes, MaxBatchBytes),
		within("receiver.rate", r.Rate, 1, MaxRate),
	} {
		if err != nil {
			return err
		}
	}
	if r.Buffer < r.BatchEvents {
		return refuse("receiver.buffer: %d is less than receiver.batch_events (%d), so a whole batch would never be taken", "raise receiver.buffer to batch_events or more, or lower batch_events", r.Buffer, r.BatchEvents)
	}
	if len(c.Projects) > l.Projects {
		return refuse("projects: lists %d projects, more than limits.projects (%d)", "list fewer, or raise limits.projects", len(c.Projects), l.Projects)
	}
	if err := checkSource(c.Source); err != nil {
		return err
	}
	if c.Listen != Off {
		if err := telemetry.CheckAddr(c.Listen); err != nil {
			return refuse("listen: %v", "set listen: to a loopback address and a port, such as %s, or to off", err, DefaultListen)
		}
	}
	for i, p := range c.Projects {
		if !uuidRE.MatchString(p) {
			return refuse("projects: %q is not a project's lowercase UUID", "copy the id from the project's .aries.yaml (project:)", p)
		}
		if slices.Contains(c.Projects[:i], p) {
			return refuse("projects: %s is listed twice", "list each project once", p)
		}
	}
	if err := c.checkReceiver(); err != nil {
		return err
	}
	if err := c.checkAdapter(); err != nil {
		return err
	}
	if err := c.checkSignIn(); err != nil {
		return err
	}
	c.clients = make(map[string]*client.Config, len(c.Projects))
	for _, p := range c.Projects {
		cc, err := c.client(p)
		if err != nil {
			return err
		}
		c.clients[p] = cc
	}
	if c.Workload != nil && c.clients[c.Projects[0]].Server.URL == "" {
		return refuse("workload: signs in over HTTPS, and server: names no url:", "set server.url, or sign in with key: over SSH")
	}
	return nil
}

// checkSource refuses a CloudEvents source that is not a non-empty
// URI-reference of at most 256 bytes with no space or control, as the
// sink's source is held.
func checkSource(s string) error {
	const fix = "set source: to a URI-reference such as aries/aries-relay/NAME, or leave it out for " + DefaultSource
	if len(s) > maxSource {
		return refuse("source: is longer than %d bytes", fix, maxSource)
	}
	for _, ch := range []byte(s) {
		if ch <= ' ' || ch == 0x7f {
			return refuse("source: holds a space or a control character", fix)
		}
	}
	if _, err := url.Parse(s); err != nil {
		return refuse("source: is not a URI-reference", fix)
	}
	return nil
}

// checkReceiver checks the receiver's settings and reads its header
// file. Off, nothing else of it may be set but the caps.
func (c *Config) checkReceiver() error {
	r := c.Receiver
	if _, err := pqtls.Parse(r.KeyExchange, ""); err != nil {
		return fmt.Errorf("relay: receiver.%w", err)
	}
	if r.Listen == Off {
		if r.TLSCert != "" || r.TLSKey != "" || r.HeaderFile != "" || r.KeyExchange != "" {
			return refuse("receiver: names files or key_exchange and receiver.listen is off", "set receiver.listen to the address the sink POSTs to, or remove them")
		}
		return nil
	}
	if r.KeyExchange != "" && r.TLSCert == "" {
		return refuse("receiver.key_exchange is set and the receiver has no TLS", "set receiver.tls_cert and tls_key, or remove key_exchange for a loopback receiver without TLS")
	}
	host, port, err := net.SplitHostPort(r.Listen)
	if n, perr := strconv.Atoi(port); err != nil || perr != nil || n < 1 || n > 65535 {
		return refuse("receiver.listen: %q is not IP:PORT", "set receiver.listen to an IP address and a port, such as 127.0.0.1:9468, or to off", r.Listen)
	}
	ip := net.ParseIP(host)
	if host != "" && ip == nil {
		return refuse("receiver.listen: %q names a host, not an IP address", "give a literal IP address, so that what is checked is what is bound", r.Listen)
	}
	if (r.TLSCert == "") != (r.TLSKey == "") {
		return refuse("receiver: one of tls_cert and tls_key is set", "set both, or neither for a loopback address")
	}
	if r.TLSCert == "" && (ip == nil || !ip.IsLoopback()) {
		return refuse("receiver.listen: %q is not a loopback address, and the receiver has no TLS", "set receiver.tls_cert and tls_key, or listen on 127.0.0.1 or [::1]", r.Listen)
	}
	for _, f := range []struct{ key, path string }{{"tls_cert", r.TLSCert}, {"tls_key", r.TLSKey}} {
		if f.path != "" && !filepath.IsAbs(f.path) {
			return refuse("receiver.%s is not an absolute path", "give the file's absolute path", f.key)
		}
	}
	if err := cesink.CheckHeaderName(r.Header); err != nil {
		return refuse("receiver.header: %q is not a header the sink can send", "name the header the sink's events.header names, such as Authorization", r.Header)
	}
	if r.HeaderFile == "" {
		return refuse("receiver.header_file is not set", "write the credential the sink sends in a 0600 file, and name it in receiver.header_file and in ariesd's events.header_file")
	}
	v, err := readSecret(r.HeaderFile, "receiver.header_file")
	if err != nil {
		return err
	}
	c.header = v
	return nil
}

// readSecret reads a one-line credential from path: an absolute path to
// a regular file that group and others cannot read or write, its
// trailing newline trimmed, with no control character in it (rule 2:
// never inline, never in argv).
func readSecret(path, key string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", refuse("%s is not an absolute path", "give the file's absolute path", key)
	}
	f, err := os.Open(path) //nolint:gosec // the operator's secret file
	if err != nil {
		return "", refuse("%s cannot be read: %v", "give the path of a file the relay can read, mode 0600", key, err)
	}
	defer f.Close() //nolint:errcheck // read only
	fi, err := f.Stat()
	switch {
	case err != nil:
		return "", refuse("%s cannot be read: %v", "give the path of a file the relay can read, mode 0600", key, err)
	case !fi.Mode().IsRegular():
		return "", refuse("%s is not a regular file", "give the path of a file, mode 0600", key)
	case runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0:
		return "", refuse("%s is mode %04o, which others can read", "chmod 600 the file", key, fi.Mode().Perm())
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSecretFile+1))
	if err != nil {
		return "", refuse("%s cannot be read: %v", "give the path of a file the relay can read, mode 0600", key, err)
	}
	if len(b) > maxSecretFile {
		return "", refuse("%s is larger than %d bytes", "write the credential alone, on one line", key, maxSecretFile)
	}
	v := strings.TrimSuffix(string(b), "\n")
	if v == "" {
		return "", refuse("%s is empty", "write the credential's value in it, on one line", key)
	}
	for _, ch := range []byte(v) {
		if ch < 0x20 || ch == 0x7f {
			return "", refuse("%s holds a CR, an LF or another control character", "write the credential's value on one line, with nothing after it but one newline", key)
		}
	}
	return v, nil
}

func (c *Config) checkSignIn() error {
	switch {
	case c.Key == "" && c.Workload == nil:
		return refuse("neither key: nor workload: is set", "set key: to the relay's key file, or workload: to sign in as a service principal (docs/relay.md, Signing in)")
	case c.Key != "" && c.Workload != nil:
		return refuse("both key: and workload: are set", "keep one: key: signs in by key, workload: as a service principal")
	case c.Workload != nil && client.EnvTokenKind(c.Workload.Kind):
		return refuse("workload.kind %q signs in once, with the token a job is given, and the relay signs in again as each sign-in nears its end",
			"run the relay where the platform hands out tokens (one of "+strings.Join(relayKinds(), ", ")+"), or sign in with key:", c.Workload.Kind)
	case c.Workload != nil && !slices.Contains(relayKinds(), c.Workload.Kind):
		return refuse("workload.kind %q is not one of %s", "set workload.kind to the platform the relay runs on", c.Workload.Kind, strings.Join(relayKinds(), ", "))
	}
	return nil
}

// relayKinds are the workload kinds the relay signs in with: those whose
// platform gives a new token whenever asked, as Sextant's.
func relayKinds() []string {
	return slices.DeleteFunc(slices.Clone(client.WorkloadKinds), client.EnvTokenKind)
}

// client makes project's .aries.yaml from server:, which client.Config
// checks as it checks any.
func (c *Config) client(project string) (*client.Config, error) {
	b, err := yaml.Marshal(map[string]any{"project": project, "server": &c.Server})
	if err != nil {
		return nil, refuse("server: %v", "correct server: in relay.yaml", err)
	}
	cc, err := client.ParseConfig(b)
	if err != nil {
		return nil, refuse("%v", "correct server: in relay.yaml, as .aries.yaml's server: would be (docs/aries.md)", err)
	}
	if len(cc.Unknown) > 0 {
		return nil, refuse("%s is not a key the relay knows", "remove it from relay.yaml", cc.Unknown[0])
	}
	// A CA's file is read from the config's directory, as .aries.yaml's
	// is from its repository's.
	cc.Root, cc.Checkout = c.dir, c.dir
	return cc, nil
}

// Client is project's connection config.
func (c *Config) Client(project string) (*client.Config, error) {
	cc, ok := c.clients[project]
	if !ok {
		return nil, fmt.Errorf("relay: project %s is not in the config", project)
	}
	return cc, nil
}

// KeyFile is the absolute path of the key the relay offers, or "".
func (c *Config) KeyFile() string {
	if c.Key == "" || filepath.IsAbs(c.Key) {
		return c.Key
	}
	return filepath.Join(c.dir, c.Key)
}
