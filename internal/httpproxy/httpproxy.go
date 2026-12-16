// Package httpproxy is aries's route to an HTTPS server through an HTTP
// CONNECT proxy, the one route out that many agent sandboxes, CI
// runners and corporate networks have (docs/setup.md, The network).
//
// The proxy is read from the environment as Go reads it for an https://
// URL: HTTPS_PROXY, else https_proxy, with NO_PROXY, else no_proxy,
// naming the hosts reached directly, and a loopback host never
// proxied. ARIES_PROXY=off turns the proxy off for aries alone. Only an
// http:// proxy is used: aries asks it for a tunnel with CONNECT
// host:port, so the server's name is resolved at the proxy, never here,
// and TLS runs end to end inside the tunnel, which is what the key
// proof is bound to (internal/keyproof). A proxy that terminates TLS
// breaks that binding, and the proof fails. This package adds no
// fallback: aries signs a proof bound to nothing only where the
// server's challenge asks for none, and a server that terminates TLS
// asks for the exporter and refuses an unbound proof, so a proxy that
// changed the challenge gains nothing. A sign-in's token is bound to
// the machine's key (DPoP), not to the TLS session, and passes such a
// proxy.
//
// The proxy's credentials, the userinfo of its URL, are sent in
// Proxy-Authorization and nowhere else: a [Proxy] prints as its scheme,
// host and port alone, by every verb, and no error names them
// (rule 2). The package reads its environment through the getenv it is
// given, never the process's, and uses the standard library alone;
// net/http's own ProxyFromEnvironment reads the process's environment
// once and keeps it.
package httpproxy

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/ariesworx/aries/internal/safetext"
)

// EnvOff is the variable that turns the proxy off for aries: "off", or
// empty to use the proxy the environment names. Any other value is
// refused, so that a misspelling does not pass for either.
const EnvOff = "ARIES_PROXY"

// ErrBadOff is FromEnv's refusal of a value of EnvOff other than "off".
var ErrBadOff = errors.New(EnvOff + " takes only off, which reaches the server directly, or nothing")

// EnvFix is the fix for FromEnv's refusal err, with host, quoted, the
// server's host for a bypass.
func EnvFix(err error, host string) string {
	if errors.Is(err, ErrBadOff) {
		return "set " + EnvOff + " to off, or unset it"
	}
	return "set HTTPS_PROXY to an http:// proxy's URL, or unset it; or " + Bypass(host)
}

// Proxy is an http:// proxy aries reaches a server through.
type Proxy struct {
	host string // host:port of the proxy
	user *url.Userinfo
}

// String is the proxy as aries prints it: http://host:port, never with
// its credentials.
func (p *Proxy) String() string { return "http://" + p.host }

// GoString keeps %#v from printing the credentials.
func (p *Proxy) GoString() string { return p.String() }

// Format prints p as String does, whatever the verb, so that no verb
// prints the credentials.
func (p *Proxy) Format(f fmt.State, verb rune) {
	s := p.String()
	if verb == 'q' {
		s = fmt.Sprintf("%q", s)
	}
	_, _ = f.Write([]byte(s))
}

// Addr is the proxy's host and port, for a dial.
func (p *Proxy) Addr() string { return p.host }

// Host is the proxy's host, without its port.
func (p *Proxy) Host() string {
	h, _, _ := net.SplitHostPort(p.host)
	return h
}

// FromEnv is the proxy aries reaches host:port through over HTTPS, by
// getenv, or nil to reach it directly. An error says which variable
// aries cannot use and never quotes a proxy's URL, which may hold
// credentials.
func FromEnv(getenv func(string) string, host, port string) (*Proxy, error) {
	switch v := getenv(EnvOff); v {
	case "off":
		return nil, nil
	case "":
	default:
		return nil, fmt.Errorf("%w; it is %s", ErrBadOff, safetext.From(v).Cut(40).Quote())
	}
	name, raw := "HTTPS_PROXY", getenv("HTTPS_PROXY")
	if raw == "" {
		name, raw = "https_proxy", getenv("https_proxy")
	}
	if raw == "" || !useProxy(getenv, strings.ToLower(host), port) {
		return nil, nil
	}
	if !strings.Contains(raw, "://") {
		// As Go reads it, a proxy with no scheme is http://.
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%s is not a proxy URL aries reads (http://host:port, with user:password@ before the host where the proxy wants credentials)", name)
	}
	if u.Scheme != "http" {
		return nil, fmt.Errorf("%s names a proxy of scheme %s; aries reaches a server through an http:// proxy, by CONNECT, alone", name, safetext.From(u.Scheme).Cut(20).Quote())
	}
	h, p := u.Hostname(), u.Port()
	if h == "" {
		return nil, fmt.Errorf("%s names no proxy host", name)
	}
	if p == "" {
		p = "80"
	}
	return &Proxy{host: net.JoinHostPort(h, p), user: u.User}, nil
}

// useProxy reports whether host:port is reached through the proxy, by
// NO_PROXY's rules as Go has them: "*" for every host; an IP address,
// or a CIDR range, for an address; a name for that host and every one
// below it; a name with a leading dot ("*." too) for the hosts below it
// alone; each with an optional port. A loopback host is never proxied.
func useProxy(getenv func(string) string, host, port string) bool {
	if host == "localhost" {
		return false
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return false
	}
	no := getenv("NO_PROXY")
	if no == "" {
		no = getenv("no_proxy")
	}
	for e := range strings.SplitSeq(no, ",") {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if e == "*" {
			return false
		}
		if _, n, err := net.ParseCIDR(e); err == nil {
			if ip != nil && n.Contains(ip) {
				return false
			}
			continue
		}
		eh, ep := e, ""
		if h, p, err := net.SplitHostPort(e); err == nil {
			if h == "" {
				continue // a port alone names no host, as Go has it
			}
			eh, ep = h, p
		}
		if ep != "" && ep != port {
			continue
		}
		if eip := net.ParseIP(eh); eip != nil {
			if ip != nil && eip.Equal(ip) {
				return false
			}
			continue
		}
		if strings.HasPrefix(eh, "*.") {
			eh = eh[1:] // "*.name" is ".name"; a "*" without the dot is no wildcard
		}
		if strings.HasPrefix(eh, ".") {
			if strings.HasSuffix(host, eh) {
				return false
			}
			continue
		}
		if host == eh || strings.HasSuffix(host, "."+eh) {
			return false
		}
	}
	return true
}

// Bypass is the fix that reaches host directly instead of through the
// proxy, for a refusal's fix line.
func Bypass(host string) string {
	return "add " + host + " to NO_PROXY, or set " + EnvOff + "=off, where this machine has a direct route to the server"
}

// InspectedFix is the fix where a proxy appears to terminate TLS: the
// key proof is bound to aries's own TLS session, which such a proxy
// breaks, and aries never sends one bound to nothing in its place.
func InspectedFix(host string) string {
	return Bypass(host) + ", or have whoever runs the proxy pass " + host + " through without inspecting it; the key proof is bound to aries's own TLS session, and aries never sends one bound to nothing"
}

// Inspecting words what failed, msg, where the proxy p may terminate
// TLS: the proxy first, since a long msg may be cut.
func Inspecting(p *Proxy, msg string) string {
	return fmt.Sprintf("through the proxy at %s, which appears to terminate TLS: %s", p, msg)
}
