package client

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/ariesworx/aries/internal/httpproxy"
	"github.com/ariesworx/aries/internal/proto"
)

// proxyFor is the HTTP CONNECT proxy aries reaches serverURL through,
// as getenv names it (internal/httpproxy), or nil to reach it directly.
// A variable aries cannot use is refused before anything is dialed.
func proxyFor(getenv func(string) string, serverURL string) (*httpproxy.Proxy, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	u, err := url.Parse(serverURL)
	if err != nil {
		return nil, err
	}
	p, err := httpproxy.FromEnv(getenv, u.Hostname(), cmp.Or(u.Port(), "443"))
	if err != nil {
		fix := "set HTTPS_PROXY to an http:// proxy's URL, or unset it; or " + httpproxy.Bypass(u.Hostname())
		if strings.HasPrefix(err.Error(), httpproxy.EnvOff) {
			fix = "set " + httpproxy.EnvOff + " to off, or unset it"
		}
		return nil, proto.Errf(proto.CodeInvalid, fix, err.Error())
	}
	return p, nil
}

// dialVia is the dial of a connection to the server, through p where it
// is set: what wsconn.DialWith and an http.Transport's DialContext take.
func dialVia(p *httpproxy.Proxy) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if p == nil {
		var d net.Dialer
		return d.DialContext
	}
	return func(ctx context.Context, _, addr string) (net.Conn, error) { return p.Dial(ctx, nil, addr) }
}

// proxyFailed words a tunnel the proxy did not open: a proxy not
// reached, one that gave no answer, or its 502, 503 or 504, is the
// server not reached, and a write is queued; any other refusal is the
// way to the server not set up, which no later attempt gets past. It is
// nil where err is no tunnel's.
func proxyFailed(err error, host string) error {
	e, ok := errors.AsType[*httpproxy.Error](err)
	if !ok {
		return nil
	}
	pe := proto.Errf(proto.CodeUnavailable, e.Fix(host), e.Error())
	switch e.Status {
	case 0, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return notReached(pe)
	}
	return &setupError{pe: pe}
}

// inspectedFix is the fix where a proxy appears to terminate TLS: the
// key proof is bound to aries's own TLS session, which such a proxy
// breaks, and aries never sends one bound to nothing in its place.
func inspectedFix(host string) string {
	return httpproxy.Bypass(host) + ", or have whoever runs the proxy pass " + host + " through without inspecting it; the key proof is bound to aries's own TLS session, and aries never sends one bound to nothing"
}

// throughInspecting words what failed where a proxy may terminate TLS.
func throughInspecting(p *httpproxy.Proxy, msg string) string {
	return fmt.Sprintf("%s; aries reached the server through the proxy at %s, which appears to terminate TLS", msg, p)
}
