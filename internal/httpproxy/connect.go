package httpproxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/ariesworx/aries/internal/safetext"
)

// maxStatus bounds what an error quotes of the proxy's status line.
const maxStatus = 200

// maxBody bounds what is read of the body of a refused CONNECT.
const maxBody = 16 << 10

// Error is a tunnel the proxy did not open: the proxy not reached, its
// refusal of CONNECT, or an answer that is not HTTP. It names the proxy
// as String prints it, never its credentials.
type Error struct {
	// Proxy is the proxy, as String prints it.
	Proxy string
	// Target is the host:port aries asked the proxy for.
	Target string
	// Status is the proxy's answer to CONNECT, or 0 when it gave none.
	Status int
	// Credentials says that aries sent the proxy credentials.
	Credentials bool

	status  string // the status line, quoted and cut
	reached bool
	err     error
}

func (e *Error) Error() string {
	target := safetext.From(e.Target).Quote()
	switch {
	case !e.reached:
		return fmt.Sprintf("cannot reach the proxy at %s: %v", e.Proxy, e.err)
	case e.Status == http.StatusProxyAuthRequired && e.Credentials:
		return fmt.Sprintf("the proxy at %s refused the credentials in its URL for CONNECT to %s: %s", e.Proxy, target, e.status)
	case e.Status == http.StatusProxyAuthRequired:
		return fmt.Sprintf("the proxy at %s wants credentials for CONNECT to %s: %s", e.Proxy, target, e.status)
	case e.Status != 0:
		return fmt.Sprintf("the proxy at %s refused CONNECT to %s: %s", e.Proxy, target, e.status)
	}
	return fmt.Sprintf("the proxy at %s gave no HTTP answer to CONNECT to %s: %v", e.Proxy, target, e.err)
}

func (e *Error) Unwrap() error { return e.err }

// Reached says that the proxy was reached: it answered CONNECT, or was
// connected to and did not.
func (e *Error) Reached() bool { return e.reached }

// Fix is the next step for e, for a refusal's fix line; host is the
// server's host, for a bypass.
func (e *Error) Fix(host string) string {
	switch {
	case !e.reached:
		return "check the proxy HTTPS_PROXY names, and that this machine reaches it; or " + Bypass(host)
	case e.Status == http.StatusProxyAuthRequired:
		return "put the proxy's credentials in HTTPS_PROXY's URL (http://user:password@host:port, with special characters percent-encoded); or " + Bypass(host)
	case e.Status == http.StatusBadGateway || e.Status == http.StatusServiceUnavailable || e.Status == http.StatusGatewayTimeout:
		return "check server.url, and retry; the proxy could not reach the server: if it persists, ask whoever runs the proxy, or " + Bypass(host)
	case e.Status != 0:
		return "have whoever runs the proxy allow CONNECT to " + host + " on its port; or " + Bypass(host)
	}
	return "check that HTTPS_PROXY names an HTTP proxy; or " + Bypass(host)
}

// Dial opens a tunnel to target, host:port, through p: a connection to
// the proxy by dial (nil is a net.Dialer's), then [Proxy.Connect].
func (p *Proxy) Dial(ctx context.Context, dial func(ctx context.Context, network, addr string) (net.Conn, error), target string) (net.Conn, error) {
	if dial == nil {
		var d net.Dialer
		dial = d.DialContext
	}
	c, err := dial(ctx, "tcp", p.host)
	if err != nil {
		return nil, p.fail(target, &Error{err: err})
	}
	t, err := p.Connect(ctx, c, target)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return t, nil
}

// Connect asks the proxy on c for a tunnel to target, host:port, with
// CONNECT, sending the proxy's credentials where its URL has them, and
// returns the tunnel: c, with what the proxy sent past its answer read
// first. The name in target is the proxy's to resolve. ctx bounds the
// exchange. On an error the caller closes c.
func (p *Proxy) Connect(ctx context.Context, c net.Conn, target string) (net.Conn, error) {
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if d, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(d)
	}
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: target},
		Host:   target,
		Header: http.Header{},
	}
	if p.user != nil {
		pw, _ := p.user.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(p.user.Username()+":"+pw)))
	}
	if err := req.Write(c); err != nil {
		return nil, p.fail(target, &Error{reached: true, err: p.cause(ctx, err)})
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return nil, p.fail(target, &Error{reached: true, err: p.cause(ctx, err)})
	}
	if resp.StatusCode/100 != 2 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
		_ = resp.Body.Close()
		return nil, p.fail(target, &Error{reached: true, Status: resp.StatusCode, status: safetext.From(resp.Status).Cut(maxStatus).Quote()})
	}
	if !stop() {
		return nil, p.fail(target, &Error{reached: true, err: ctx.Err()})
	}
	_ = c.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &tunnel{Conn: c, r: br}, nil
	}
	return c, nil
}

// fail fills e's proxy and target.
func (p *Proxy) fail(target string, e *Error) *Error {
	e.Proxy, e.Target, e.Credentials = p.String(), target, p.user != nil
	return e
}

// cause is err, or ctx's error where ctx ended the exchange.
func (p *Proxy) cause(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("the proxy closed the connection")
	}
	return err
}

// tunnel is a connection whose reads start with what the proxy sent
// past its answer to CONNECT.
type tunnel struct {
	net.Conn
	r *bufio.Reader
}

func (t *tunnel) Read(b []byte) (int, error) { return t.r.Read(b) }
