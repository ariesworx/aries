package server

import (
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// NATSSettings are the optional nats: settings of ariesd's config.
// Secrets are file paths: a username, password, token, credentials or
// NKey never appears inline in YAML or on a command-line flag.
type NATSSettings struct {
	// URL is the NATS server, nats://HOST:PORT, tls://HOST:PORT or
	// HOST:PORT. Empty, the default, disables the bus.
	URL string `yaml:"url"`
	// SubjectPrefix is the first token of every subject. Default
	// DefaultNATSSubjectPrefix.
	SubjectPrefix string `yaml:"subject_prefix"`
	// JetStream, when true, publishes with JetStream PublishAsync and a
	// Nats-Msg-Id header. Default false: Core NATS publish, which a
	// JetStream stream on the same subjects still captures.
	JetStream bool `yaml:"jetstream"`
	// IncludeArgSummaries attaches a redacted argument summary to tool
	// events. Default false: payloads stay metadata-only.
	IncludeArgSummaries bool `yaml:"include_arg_summaries"`
	// UsernameFile and PasswordFile are the files of a username and
	// password. Each requires the other.
	UsernameFile string `yaml:"username_file"`
	PasswordFile string `yaml:"password_file"`
	// CredsFile, NKeyFile and TokenFile are alternate auth files. At
	// most one auth method may be set.
	CredsFile string `yaml:"creds_file"`
	NKeyFile  string `yaml:"nkey_file"`
	TokenFile string `yaml:"token_file"`
	// TLSCAFile, TLSCertFile and TLSKeyFile turn TLS on. Unset, the
	// connection is plain TCP. Cert and key must be set together.
	TLSCAFile   string `yaml:"tls_ca_file"`
	TLSCertFile string `yaml:"tls_cert_file"`
	TLSKeyFile  string `yaml:"tls_key_file"`
	// BufferSize is the publisher's bounded queue. Default
	// DefaultNATSBufferSize.
	BufferSize int `yaml:"buffer_size"`
	// PublishTimeout bounds one publish. Default DefaultNATSPublishTimeout.
	PublishTimeout Duration `yaml:"publish_timeout"`
	// DrainTimeout bounds Close's drain. Default DefaultNATSDrainTimeout.
	DrainTimeout Duration `yaml:"drain_timeout"`
}

// Defaults of nats:.
const (
	DefaultNATSSubjectPrefix  = "aries"
	DefaultNATSBufferSize     = 1024
	MaxNATSBufferSize         = 65536
	DefaultNATSPublishTimeout = 2 * time.Second
	DefaultNATSDrainTimeout   = 5 * time.Second
)

// resolveNATS applies environment overrides and defaults, and refuses
// inline secrets, incomplete auth, relative paths, and sizes or
// timeouts that are not positive.
func (s *Settings) resolveNATS(getenv func(string) string) error {
	n := &s.NATS
	override := func(dst *string, key string) {
		if v := getenv(key); v != "" {
			*dst = v
		}
	}
	override(&n.URL, EnvNATSURL)
	override(&n.SubjectPrefix, EnvNATSSubjectPrefix)
	override(&n.UsernameFile, EnvNATSUsernameFile)
	override(&n.PasswordFile, EnvNATSPasswordFile)
	override(&n.CredsFile, EnvNATSCredsFile)
	override(&n.NKeyFile, EnvNATSNKeyFile)
	override(&n.TokenFile, EnvNATSTokenFile)
	override(&n.TLSCAFile, EnvNATSTLSCAFile)
	override(&n.TLSCertFile, EnvNATSTLSCertFile)
	override(&n.TLSKeyFile, EnvNATSTLSKeyFile)
	if v := getenv(EnvNATSJetStream); v != "" {
		b, err := parseBoolEnv(v)
		if err != nil {
			return fmt.Errorf("nats: jetstream: %s is %q; fix: set %s to true or false", EnvNATSJetStream, v, EnvNATSJetStream)
		}
		n.JetStream = b
	}
	if v := getenv(EnvNATSIncludeArgSummaries); v != "" {
		b, err := parseBoolEnv(v)
		if err != nil {
			return fmt.Errorf("nats: include_arg_summaries: %s is %q; fix: set %s to true or false", EnvNATSIncludeArgSummaries, v, EnvNATSIncludeArgSummaries)
		}
		n.IncludeArgSummaries = b
	}
	if v := getenv(EnvNATSBufferSize); v != "" {
		size, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("nats: buffer_size: %s is %q; fix: set %s to a positive integer", EnvNATSBufferSize, v, EnvNATSBufferSize)
		}
		n.BufferSize = size
	}
	if v := getenv(EnvNATSPublishTimeout); v != "" {
		d, err := proto.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("nats: publish_timeout: %s is %q; fix: set %s to a duration of more than zero, such as 2s", EnvNATSPublishTimeout, v, EnvNATSPublishTimeout)
		}
		n.PublishTimeout = Duration(d)
	}
	if v := getenv(EnvNATSDrainTimeout); v != "" {
		d, err := proto.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("nats: drain_timeout: %s is %q; fix: set %s to a duration of more than zero, such as 5s", EnvNATSDrainTimeout, v, EnvNATSDrainTimeout)
		}
		n.DrainTimeout = Duration(d)
	}

	if n.SubjectPrefix == "" {
		n.SubjectPrefix = DefaultNATSSubjectPrefix
	}
	if n.BufferSize == 0 {
		n.BufferSize = DefaultNATSBufferSize
	}
	if n.PublishTimeout == 0 {
		n.PublishTimeout = Duration(DefaultNATSPublishTimeout)
	}
	if n.DrainTimeout == 0 {
		n.DrainTimeout = Duration(DefaultNATSDrainTimeout)
	}

	if n.URL == "" {
		if n.UsernameFile != "" || n.PasswordFile != "" || n.CredsFile != "" || n.NKeyFile != "" || n.TokenFile != "" ||
			n.TLSCAFile != "" || n.TLSCertFile != "" || n.TLSKeyFile != "" {
			return fmt.Errorf("nats: auth or TLS files are set and url is empty; fix: set nats: url: or %s, or remove the unused files", EnvNATSURL)
		}
		return nil
	}
	if err := checkNATSURL(n.URL); err != nil {
		return err
	}
	if n.BufferSize < 1 || n.BufferSize > MaxNATSBufferSize {
		return fmt.Errorf("nats: buffer_size is %d; it must be from 1 to %d; fix: set nats: buffer_size: within that, or leave it out for %d", n.BufferSize, MaxNATSBufferSize, DefaultNATSBufferSize)
	}
	if time.Duration(n.PublishTimeout) <= 0 {
		return fmt.Errorf("nats: publish_timeout is %s; it must be more than zero; fix: set nats: publish_timeout: to a duration such as 2s", time.Duration(n.PublishTimeout))
	}
	if time.Duration(n.DrainTimeout) <= 0 {
		return fmt.Errorf("nats: drain_timeout is %s; it must be more than zero; fix: set nats: drain_timeout: to a duration such as 5s", time.Duration(n.DrainTimeout))
	}
	if (n.UsernameFile == "") != (n.PasswordFile == "") {
		if n.UsernameFile == "" {
			return fmt.Errorf("nats: password_file is set and username_file is not; fix: set both nats: username_file: and password_file:, or neither")
		}
		return fmt.Errorf("nats: username_file is set and password_file is not; fix: set both nats: username_file: and password_file:, or neither")
	}
	methods := 0
	if n.UsernameFile != "" {
		methods++
	}
	if n.CredsFile != "" {
		methods++
	}
	if n.NKeyFile != "" {
		methods++
	}
	if n.TokenFile != "" {
		methods++
	}
	if methods > 1 {
		return fmt.Errorf("nats: more than one auth method is set; fix: use one of username_file and password_file, creds_file, nkey_file, or token_file")
	}
	if (n.TLSCertFile == "") != (n.TLSKeyFile == "") {
		if n.TLSCertFile == "" {
			return fmt.Errorf("nats: tls_key_file is set and tls_cert_file is not; fix: set both nats: tls_cert_file: and tls_key_file:, or neither")
		}
		return fmt.Errorf("nats: tls_cert_file is set and tls_key_file is not; fix: set both nats: tls_cert_file: and tls_key_file:, or neither")
	}
	for _, f := range []struct{ name, path string }{
		{"username_file", n.UsernameFile}, {"password_file", n.PasswordFile},
		{"creds_file", n.CredsFile}, {"nkey_file", n.NKeyFile}, {"token_file", n.TokenFile},
		{"tls_ca_file", n.TLSCAFile}, {"tls_cert_file", n.TLSCertFile}, {"tls_key_file", n.TLSKeyFile},
	} {
		if f.path == "" {
			continue
		}
		if !filepath.IsAbs(f.path) {
			return fmt.Errorf("nats: %s: %q is not an absolute path; fix: set it to the file's absolute path", f.name, f.path)
		}
	}
	return nil
}

func checkNATSURL(raw string) error {
	if strings.Contains(raw, "@") {
		return fmt.Errorf("nats: url holds userinfo; a password never goes in the URL; fix: put the username and password in username_file and password_file")
	}
	if !strings.Contains(raw, "://") {
		if _, _, err := net.SplitHostPort(raw); err != nil {
			return fmt.Errorf("nats: url: %q is not HOST:PORT; fix: set nats: url: to nats://HOST:PORT or HOST:PORT", raw)
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("nats: url: %q is not a NATS URL; fix: set nats: url: to nats://HOST:PORT or HOST:PORT", raw)
	}
	if u.User != nil {
		return fmt.Errorf("nats: url holds userinfo; a password never goes in the URL; fix: put the username and password in username_file and password_file")
	}
	switch u.Scheme {
	case "nats", "tls":
	default:
		return fmt.Errorf("nats: url: scheme %q is not nats or tls; fix: set nats: url: to nats://HOST:PORT, tls://HOST:PORT or HOST:PORT", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("nats: url: %q is not HOST:PORT; fix: set nats: url: to nats://HOST:PORT or HOST:PORT", raw)
	}
	return nil
}

func parseBoolEnv(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "t", "true", "yes", "on":
		return true, nil
	case "0", "f", "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("not a boolean")
}
