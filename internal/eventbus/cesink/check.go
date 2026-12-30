package cesink

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The sink's defaults and bounds (event-export.md §3.3). buffer,
// batch_events, batch_bytes and rate are the caps on what the sink
// holds and sends (rule 18), each with its ceiling.
const (
	DefaultSource = "aries/ariesd"

	DefaultBuffer = 4096
	MaxBuffer     = 65536

	DefaultBatchEvents = 100
	MaxBatchEvents     = 1000

	// DefaultBatchBytes and MaxBatchBytes are Azure Event Grid's limit
	// of 1 MB a request.
	DefaultBatchBytes = 1_000_000
	MinBatchBytes     = 4096
	MaxBatchBytes     = 1_000_000

	DefaultRate = 1000
	MaxRate     = 100_000

	DefaultRetries = 3
	MaxRetries     = 10

	DefaultFlushInterval = time.Second
	DefaultTimeout       = 10 * time.Second
	DefaultDrainTimeout  = 5 * time.Second

	// The ceilings of the durations: a part batch held past a minute is
	// no longer live, a batch's delivery is bounded, and a drain past a
	// minute would hold ariesd's stop past systemd's kill and lose
	// telemetry's last export.
	MaxFlushInterval = time.Minute
	MaxTimeout       = 5 * time.Minute
	MaxDrainTimeout  = time.Minute

	// maxSource is the longest CloudEvents source taken.
	maxSource = 256

	// maxHeaderFile is the most of a header file read: a credential is
	// a line, never more.
	maxHeaderFile = 8 << 10
	// maxCAFile is the most of a CA bundle read.
	maxCAFile = 1 << 20
)

// The modes of event-export.md §3.1.
const (
	ModeBatched    = "batched"
	ModeStructured = "structured"
)

// The classes events.kinds names, which the instruments' kind
// attribute takes.
const (
	ClassRequests = "requests"
	ClassUsage    = "usage"
	ClassLog      = "log"
)

// Classes lists every class, in the order the settings document them.
func Classes() []string { return []string{ClassRequests, ClassUsage, ClassLog} }

// Why an event was dropped: the queue was full, past events.rate, its
// POST was refused, it failed or ran out of time, or Close's drain
// ended before it was sent.
const (
	ReasonFull    = "full"
	ReasonRate    = "rate"
	ReasonRefused = "refused"
	ReasonError   = "error"
	ReasonClosed  = "closed"
)

// Reasons lists every drop reason.
func Reasons() []string {
	return []string{ReasonFull, ReasonRate, ReasonRefused, ReasonError, ReasonClosed}
}

// How a POST ended: a 2xx; a failure that is tried again; a refusal (a
// 4xx other than 429, or a redirect); a last failure; and the batch's
// timeout reached.
const (
	PostOK      = "ok"
	PostRetried = "retried"
	PostRefused = "refused"
	PostError   = "error"
	PostTimeout = "timeout"
)

// Why a POST got no answer, on events.post_failed's reason: the
// target's certificate or the TLS handshake, its name, the connection,
// a timeout, or anything else. A POST that was answered has none.
const (
	FailureTLS     = "tls"
	FailureDNS     = "dns"
	FailureDial    = "dial"
	FailureTimeout = "timeout"
	FailureOther   = "other"
)

// Failures lists every reason a POST got no answer.
func Failures() []string {
	return []string{FailureTLS, FailureDNS, FailureDial, FailureTimeout, FailureOther}
}

// PostResults lists every result of a POST.
func PostResults() []string {
	return []string{PostOK, PostRetried, PostRefused, PostError, PostTimeout}
}

// CheckURL refuses a URL the sink will not POST to: one that is not
// https://, but for http:// to a literal loopback IP (a relay on the
// same machine, never a name such as localhost that resolves
// elsewhere), and one with userinfo.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("events: url is not a URL; fix: set events: url: to https://HOST/PATH")
	}
	if u.User != nil {
		return fmt.Errorf("events: url holds userinfo, and a credential never goes in the URL; fix: remove it, and put the credential in the file events.header_file names")
	}
	if u.Hostname() == "" || u.Opaque != "" {
		return fmt.Errorf("events: url has no host; fix: set events: url: to https://HOST/PATH")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
			return nil
		}
		return fmt.Errorf("events: url is http:// to a host that is not a literal loopback IP; fix: use https://, or http://127.0.0.1:PORT or http://[::1]:PORT for a relay on this machine")
	default:
		return fmt.Errorf("events: url's scheme is not https; fix: set events: url: to https://HOST/PATH")
	}
}

// CheckSource refuses a CloudEvents source that is not a non-empty
// URI-reference of at most 256 bytes with no space or control
// character, such as aries/ariesd/NAME.
func CheckSource(s string) error {
	const fix = "; fix: set events: source: to a URI-reference such as aries/ariesd/NAME, or leave it out for " + DefaultSource
	if s == "" || len(s) > maxSource {
		return errors.New("events: source is empty or longer than 256 bytes" + fix)
	}
	for _, c := range []byte(s) {
		if c <= ' ' || c == 0x7f {
			return errors.New("events: source holds a space or a control character" + fix)
		}
	}
	if _, err := url.Parse(s); err != nil {
		return errors.New("events: source is not a URI-reference" + fix)
	}
	return nil
}

// refusedHeaders are the names a credential header may not take: the
// target's host, the request's framing and the User-Agent, which the
// sink sets itself, and the hop-by-hop headers, which HTTP/2 forbids
// (Go's transport fails every request that carries one).
var refusedHeaders = []string{"Host", "Content-Type", "Content-Length", "Transfer-Encoding", "User-Agent",
	"Connection", "Keep-Alive", "Proxy-Connection", "Upgrade", "TE"}

// CheckHeaderName refuses a credential header's name that is not an
// HTTP token, one of the headers the sink sets itself, or a hop-by-hop
// header.
func CheckHeaderName(name string) error {
	if name == "" {
		return fmt.Errorf("events: header is empty; fix: name the header that carries the credential, such as Authorization")
	}
	for _, c := range []byte(name) {
		if !tokenByte(c) {
			return fmt.Errorf("events: header is not an HTTP header name; fix: name the header that carries the credential, such as Authorization")
		}
	}
	for _, r := range refusedHeaders {
		if strings.EqualFold(name, r) {
			return fmt.Errorf("events: header %s is one the sink sets itself, or a hop-by-hop header; fix: name the header that carries the credential, such as Authorization", r)
		}
	}
	return nil
}

// tokenByte reports whether c may appear in an HTTP token (RFC 9110
// §5.6.2).
func tokenByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0
}

// ReadHeaderFile reads the credential header's value from path: an
// absolute path to a regular file that group and others cannot read,
// one line, its trailing newline trimmed, with no CR, LF or other
// control in it (rule 2: never inline, never in argv).
func ReadHeaderFile(path string) (string, error) {
	b, err := readPrivate(path, "header_file", maxHeaderFile)
	if err != nil {
		return "", err
	}
	v := strings.TrimSuffix(string(b), "\n")
	if v == "" {
		return "", fmt.Errorf("events: header_file is empty; fix: write the credential's value in it, on one line")
	}
	for _, c := range []byte(v) {
		if c < 0x20 || c == 0x7f {
			return "", fmt.Errorf("events: header_file holds a CR, an LF or another control character; fix: write the credential's value on one line, with nothing after it but one newline")
		}
	}
	return v, nil
}

// ReadCAFile reads the CA bundle at path into a pool that starts from
// the system's roots.
func ReadCAFile(path string) (*x509.CertPool, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("events: ca_file is not an absolute path; fix: give the CA bundle's absolute path")
	}
	f, err := os.Open(path) //nolint:gosec // the operator's CA bundle
	if err != nil {
		return nil, fmt.Errorf("events: ca_file cannot be read: %w; fix: give the path of a readable PEM bundle", err)
	}
	defer f.Close() //nolint:errcheck // read only
	b, err := io.ReadAll(io.LimitReader(f, maxCAFile+1))
	if err != nil {
		return nil, fmt.Errorf("events: ca_file cannot be read: %w; fix: give the path of a readable PEM bundle", err)
	}
	if len(b) > maxCAFile {
		return nil, fmt.Errorf("events: ca_file is larger than %d bytes; fix: give a bundle of the certificates the target needs", maxCAFile)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(b) {
		return nil, fmt.Errorf("events: ca_file holds no PEM certificate; fix: give a PEM bundle")
	}
	return pool, nil
}

// readPrivate reads at most max bytes of the file at path, refusing a
// path that is not absolute, a file that is not regular, and one group
// or others may read or write.
func readPrivate(path, setting string, maxLen int64) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("events: %s is not an absolute path; fix: give the file's absolute path", setting)
	}
	f, err := os.Open(path) //nolint:gosec // the operator's secret file
	if err != nil {
		return nil, fmt.Errorf("events: %s cannot be read: %w; fix: give the path of a file ariesd can read, mode 0600", setting, err)
	}
	defer f.Close() //nolint:errcheck // read only
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("events: %s cannot be read: %w; fix: give the path of a file ariesd can read, mode 0600", setting, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("events: %s is not a regular file; fix: give the path of a file, mode 0600", setting)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("events: %s is mode %04o, which others may read; fix: chmod 600 the file", setting, fi.Mode().Perm())
	}
	b, err := io.ReadAll(io.LimitReader(f, maxLen+1))
	if err != nil {
		return nil, fmt.Errorf("events: %s cannot be read: %w; fix: give the path of a file ariesd can read, mode 0600", setting, err)
	}
	if int64(len(b)) > maxLen {
		return nil, errors.New("events: " + setting + " is larger than a header's value can be; fix: write only the credential's value in it")
	}
	return b, nil
}
