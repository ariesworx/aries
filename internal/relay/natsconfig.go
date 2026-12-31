package relay

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ariesworx/aries/internal/lazyregexp"
)

// DefaultSubjectPrefix is the first token of every subject the NATS
// adapter publishes to (event-export.md §4.3).
const DefaultSubjectPrefix = "aries"

// maxSubjectPrefix is the longest subject prefix taken.
const maxSubjectPrefix = 64

var prefixRE = lazyregexp.New(`^[A-Za-z0-9_-]+$`)

// NATSConfig is nats:, the NATS adapter's settings: PR 614's, carried
// over by hand (event-export.md §4.4). Secrets are files named by
// absolute path, never inline and never in argv (rule 2).
type NATSConfig struct {
	// URL is the NATS server: nats://HOST:PORT, tls://HOST:PORT or
	// HOST:PORT. One server: a cluster tells the client of the others.
	URL string `yaml:"url"`
	// SubjectPrefix is the first token of every subject.
	SubjectPrefix string `yaml:"subject_prefix"`
	// JetStream publishes with JetStream and waits for every PubAck;
	// unset, core NATS, which a stream on the subjects still captures.
	JetStream bool `yaml:"jetstream"`
	// UsernameFile and PasswordFile hold a user and its password, each a
	// line; one requires the other.
	UsernameFile string `yaml:"username_file"`
	PasswordFile string `yaml:"password_file"`
	// CredsFile (a JWT and seed), NKeyFile (a seed) and TokenFile (a
	// line) are the other methods. At most one method is set.
	CredsFile string `yaml:"creds_file"`
	NKeyFile  string `yaml:"nkey_file"`
	TokenFile string `yaml:"token_file"`
	// TLSCAFile is a CA bundle the server's certificate is checked
	// against, in place of the system's roots; TLSCertFile and TLSKeyFile
	// are the relay's client certificate, set together.
	TLSCAFile   string `yaml:"tls_ca_file"`
	TLSCertFile string `yaml:"tls_cert_file"`
	TLSKeyFile  string `yaml:"tls_key_file"`

	// user, password and token are what the files hold, read at start.
	user, password, token string
}

// checkAdapter holds adapter: and nats: to each other.
func (c *Config) checkAdapter() error {
	switch {
	case c.Adapter == AdapterNATS && c.NATS == nil:
		return refuse("adapter: nats and nats.url is not set", "set nats.url to the NATS server, such as tls://nats.example.com:4222 (docs/relay.md, The NATS adapter)")
	case c.Adapter != AdapterNATS && c.NATS != nil:
		return refuse("nats: is set and adapter: is %s", "set adapter: nats, or remove nats:", c.Adapter)
	case c.NATS == nil:
		return nil
	}
	return c.NATS.check()
}

func (n *NATSConfig) check() error {
	if n.SubjectPrefix == "" {
		n.SubjectPrefix = DefaultSubjectPrefix
	}
	if n.URL == "" {
		return refuse("nats.url is not set", "set nats.url to the NATS server, such as tls://nats.example.com:4222")
	}
	if err := checkNATSURL(n.URL); err != nil {
		return err
	}
	if len(n.SubjectPrefix) > maxSubjectPrefix || !prefixRE.MatchString(n.SubjectPrefix) {
		return refuse("nats.subject_prefix: %q is not one token of letters, digits, _ and -, at most %d bytes", "set it to such a token, or leave it out for %s",
			n.SubjectPrefix, maxSubjectPrefix, DefaultSubjectPrefix)
	}
	if (n.UsernameFile == "") != (n.PasswordFile == "") {
		if n.UsernameFile == "" {
			return refuse("nats.password_file is set and username_file is not", "set both nats.username_file and nats.password_file, or neither")
		}
		return refuse("nats.username_file is set and password_file is not", "set both nats.username_file and nats.password_file, or neither")
	}
	methods := 0
	for _, f := range []string{n.UsernameFile, n.CredsFile, n.NKeyFile, n.TokenFile} {
		if f != "" {
			methods++
		}
	}
	if methods > 1 {
		return refuse("nats: more than one auth method is set", "keep one of username_file with password_file, creds_file, nkey_file and token_file")
	}
	// A password or a token goes to the server as it is, so only over
	// TLS: a tls:// URL, or a CA of its own (the maintainer, 31 December
	// 2026). creds_file and nkey_file sign the server's nonce and send no
	// secret, so plain NATS may carry them.
	if (n.UsernameFile != "" || n.TokenFile != "") && !strings.HasPrefix(n.URL, "tls://") && n.TLSCAFile == "" {
		return refuse("nats: a password or token over plain NATS would cross the network as it is", "set nats.url to tls://HOST:PORT, or set nats.tls_ca_file, or sign in with creds_file or nkey_file")
	}
	if (n.TLSCertFile == "") != (n.TLSKeyFile == "") {
		if n.TLSCertFile == "" {
			return refuse("nats.tls_key_file is set and tls_cert_file is not", "set both nats.tls_cert_file and nats.tls_key_file, or neither")
		}
		return refuse("nats.tls_cert_file is set and tls_key_file is not", "set both nats.tls_cert_file and nats.tls_key_file, or neither")
	}
	// The public files need only be absolute; nats.go reads them at the
	// connection.
	for _, f := range []struct{ key, path string }{{"nats.tls_ca_file", n.TLSCAFile}, {"nats.tls_cert_file", n.TLSCertFile}} {
		if f.path != "" && !filepath.IsAbs(f.path) {
			return refuse("%s is not an absolute path", "give the file's absolute path", f.key)
		}
	}
	// Files nats.go reads itself, which hold a secret: held as the
	// secrets read here are, though their content is not one line.
	for _, f := range []struct{ key, path string }{{"nats.creds_file", n.CredsFile}, {"nats.nkey_file", n.NKeyFile}, {"nats.tls_key_file", n.TLSKeyFile}} {
		if f.path != "" {
			if err := checkPrivate(f.path, f.key); err != nil {
				return err
			}
		}
	}
	var err error
	for _, f := range []struct {
		key, path string
		dst       *string
	}{{"nats.username_file", n.UsernameFile, &n.user}, {"nats.password_file", n.PasswordFile, &n.password}, {"nats.token_file", n.TokenFile, &n.token}} {
		if f.path == "" {
			continue
		}
		if *f.dst, err = readSecret(f.path, f.key); err != nil {
			return err
		}
	}
	return nil
}

// checkNATSURL refuses a URL that is not one NATS server, or that holds
// a credential.
func checkNATSURL(raw string) error {
	const fix = "set nats.url to nats://HOST:PORT, tls://HOST:PORT or HOST:PORT"
	// Userinfo first: no later refusal quotes a URL that may hold a
	// password (rule 2).
	if strings.Contains(raw, "@") {
		return refuse("nats.url holds userinfo, and a credential never goes in the URL", "put the user and password in nats.username_file and nats.password_file, or the token in nats.token_file")
	}
	if strings.Contains(raw, ",") {
		return refuse("nats.url: %q names more than one server", "name one server of the cluster; it tells the relay of the others", raw)
	}
	host := raw
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return refuse("nats.url: %q is not a NATS URL", fix, raw)
		}
		if u.Scheme != "nats" && u.Scheme != "tls" {
			return refuse("nats.url: scheme %q is not nats or tls", fix, u.Scheme)
		}
		if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return refuse("nats.url: %q has a path, a query or a fragment", fix, raw)
		}
		host = u.Host
	}
	h, p, err := net.SplitHostPort(host)
	if err != nil || h == "" || p == "" {
		return refuse("nats.url: %q is not HOST:PORT", fix, raw)
	}
	return nil
}

// checkPrivate refuses a file that is not absolute, cannot be read, is
// not a regular file, or that group or others may read or write.
func checkPrivate(path, key string) error {
	if !filepath.IsAbs(path) {
		return refuse("%s is not an absolute path", "give the file's absolute path", key)
	}
	fi, err := os.Stat(path)
	switch {
	case err != nil:
		return refuse("%s cannot be read: %v", "give the path of a file the relay can read, mode 0600", key, err)
	case !fi.Mode().IsRegular():
		return refuse("%s is not a regular file", "give the path of a file, mode 0600", key)
	case runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0:
		return refuse("%s is mode %04o, which others can read", "chmod 600 the file", key, fi.Mode().Perm())
	}
	return nil
}
