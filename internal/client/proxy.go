package client

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"

	"github.com/ariesworx/aries/internal/httpproxy"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext"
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
		return nil, proto.Errf(proto.CodeInvalid, httpproxy.EnvFix(err, fixHost(serverURL)), err.Error())
	}
	return p, nil
}

// fixHost is the host of a server's URL for a fix: quoted, since it
// comes from .aries.yaml.
func fixHost(serverURL string) string { return safetext.From(hostName(serverURL)).Quote() }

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
// way to the server not set up, which no later attempt gets past, and so
// is an answer that is not HTTP (a TLS or SOCKS port). It is nil where
// err is no tunnel's.
func proxyFailed(err error, serverURL string) error {
	e, ok := errors.AsType[*httpproxy.Error](err)
	if !ok {
		return nil
	}
	pe := proto.Errf(proto.CodeUnavailable, e.Fix(fixHost(serverURL)), e.Error())
	switch {
	case e.Garbled():
		return &setupError{pe: pe}
	case e.Status == 0, e.Status == http.StatusBadGateway, e.Status == http.StatusServiceUnavailable, e.Status == http.StatusGatewayTimeout:
		return notReached(pe)
	}
	return &setupError{pe: pe}
}
