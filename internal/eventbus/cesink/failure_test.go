package cesink

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/logs"
)

// TestFailureOf is ar-73kmt5ui's item 1: a POST that got no answer is
// told by a fixed word for why, read from the error's types and never
// from its text.
func TestFailureOf(t *testing.T) {
	t.Parallel()
	dial := func(err error) error {
		return &url.Error{Op: "Post", URL: "https://sink.example.com/", Err: &net.OpError{Op: "dial", Net: "tcp", Err: err}}
	}
	cert := &x509.Certificate{}
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"unknown authority", &url.Error{Op: "Post", Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{Cert: cert}}}, FailureTLS},
		{"bare unknown authority", x509.UnknownAuthorityError{Cert: cert}, FailureTLS},
		{"expired", fmt.Errorf("post: %w", x509.CertificateInvalidError{Cert: cert, Reason: x509.Expired}), FailureTLS},
		{"wrong host", x509.HostnameError{Certificate: cert, Host: "sink.example.com"}, FailureTLS},
		{"alert", &url.Error{Op: "Post", Err: tls.AlertError(40)}, FailureTLS},
		{"not tls", &url.Error{Op: "Post", Err: tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}}, FailureTLS},
		{"no such host", dial(&net.DNSError{Err: "no such host", Name: "sink.example.com", IsNotFound: true}), FailureDNS},
		{"dns timeout", dial(&net.DNSError{Err: "i/o timeout", Name: "sink.example.com", IsTimeout: true}), FailureDNS},
		{"refused", dial(&os.SyscallError{Syscall: "connect", Err: errors.New("connection refused")}), FailureDial},
		{"dial timeout", dial(timeoutError{}), FailureDial},
		{"deadline", &url.Error{Op: "Post", Err: context.DeadlineExceeded}, FailureTimeout},
		{"read timeout", &url.Error{Op: "Post", Err: &net.OpError{Op: "read", Net: "tcp", Err: timeoutError{}}}, FailureTimeout},
		{"reset", &url.Error{Op: "Post", Err: &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}}, FailureOther},
		{"proxy", &url.Error{Op: "Post", Err: errors.New("Bad Gateway")}, FailureOther},
		{"canceled", &url.Error{Op: "Post", Err: context.Canceled}, FailureOther},
	} {
		if got := failureOf(c.err); got != c.want {
			t.Errorf("%s: failureOf(%v) = %q, want %q", c.name, c.err, got, c.want)
		}
		if !slices.Contains(Failures(), failureOf(c.err)) {
			t.Errorf("%s: %q is not in Failures()", c.name, failureOf(c.err))
		}
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// lines is a slog.Handler that keeps the records it is given.
type lines struct {
	mu   sync.Mutex
	recs []map[string]any
}

func (l *lines) Enabled(context.Context, slog.Level) bool { return true }
func (l *lines) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *lines) WithGroup(string) slog.Handler            { return l }
func (l *lines) Handle(_ context.Context, r slog.Record) error {
	m := map[string]any{}
	r.Attrs(func(a slog.Attr) bool {
		m[a.Key] = a.Value.Any()
		return true
	})
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recs = append(l.recs, m)
	return nil
}

func (l *lines) failed() []map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for _, m := range l.recs {
		if fmt.Sprint(m[logs.KeyEvent]) == string(logs.EventsPostFailed) {
			out = append(out, m)
		}
	}
	return out
}

// TestPostFailedLine holds events.post_failed's fields for an answer
// refused, which has no reason, and for a target whose certificate is
// not trusted.
func TestPostFailedLine(t *testing.T) {
	t.Parallel()
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
		l := &lines{}
		s := openTest(t, Config{URL: tg.srv.URL, Log: slog.New(l)})
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{logs.KeyEvent: string(logs.EventsPostFailed), "status": int64(400), "result": PostRefused}
		if got := l.failed(); len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(want) {
			t.Errorf("lines = %v, want one %v", got, want)
		}
	})
	t.Run("5xx to the last try", func(t *testing.T) {
		t.Parallel()
		tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
		l := &lines{}
		s := openTest(t, Config{URL: tg.srv.URL, Retries: 1, Log: slog.New(l)})
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{logs.KeyEvent: string(logs.EventsPostFailed), "status": int64(502), "result": PostError}
		if got := l.failed(); len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(want) {
			t.Errorf("lines = %v, want one %v", got, want)
		}
	})
	t.Run("untrusted certificate", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
		t.Cleanup(srv.Close)
		l := &lines{}
		m := newMetrics()
		s := openTest(t, Config{URL: srv.URL, Retries: DefaultRetries, Timeout: 10 * time.Second, Metrics: m, Log: slog.New(l)})
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{logs.KeyEvent: string(logs.EventsPostFailed), "status": int64(0), "result": PostError, logs.KeyReason: FailureTLS}
		if got := l.failed(); len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(want) {
			t.Errorf("lines = %v, want one %v", got, want)
		}
		if m.get(m.dropped, ClassRequests+"/"+ReasonError) != 1 {
			t.Errorf("dropped = %v, want the batch as error", m.dropped)
		}
		if m.get(m.posts, PostRetried) != 0 || m.get(m.posts, PostError) != 1 {
			t.Errorf("posts = %v, want one attempt, an error, no retry", m.posts)
		}
	})
	t.Run("another handshake failure retries", func(t *testing.T) {
		t.Parallel()
		// https:// to a target that speaks plain HTTP: the handshake
		// fails, but no certificate was refused. net/http replaces the
		// tls.RecordHeaderError with an error of text alone, so the
		// line says other.
		tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		l := &lines{}
		m := newMetrics()
		s := openTest(t, Config{URL: "https://" + tg.srv.Listener.Addr().String(), Retries: 2, Metrics: m, Log: slog.New(l)})
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if m.get(m.posts, PostRetried) != 2 || m.get(m.posts, PostError) != 1 {
			t.Errorf("posts = %v, want two retried and a last error", m.posts)
		}
		want := map[string]any{logs.KeyEvent: string(logs.EventsPostFailed), "status": int64(0), "result": PostError, logs.KeyReason: FailureOther}
		if got := l.failed(); len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(want) {
			t.Errorf("lines = %v, want one %v", got, want)
		}
	})
}

// TestUnverified: only a certificate that did not verify ends a batch
// at once.
func TestUnverified(t *testing.T) {
	t.Parallel()
	cert := &x509.Certificate{}
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"verification", &url.Error{Op: "Post", Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{Cert: cert}}}, true},
		{"unknown authority", x509.UnknownAuthorityError{Cert: cert}, true},
		{"expired", x509.CertificateInvalidError{Cert: cert, Reason: x509.Expired}, true},
		{"wrong host", x509.HostnameError{Certificate: cert, Host: "sink.example.com"}, true},
		{"alert", tls.AlertError(40), false},
		{"not tls", tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}, false},
		{"refused", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, false},
	} {
		if got := unverified(c.err); got != c.want {
			t.Errorf("%s: unverified = %v, want %v", c.name, got, c.want)
		}
	}
}
