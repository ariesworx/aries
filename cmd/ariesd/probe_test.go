package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/telemetry"
)

// probeEnv is an adminEnv whose only variable is the telemetry listen
// address, when addr is not empty.
func probeEnv(out, errOut *bytes.Buffer, addr string) adminEnv {
	return adminEnv{stdout: out, stderr: errOut, getenv: func(k string) string {
		if k == server.EnvTelemetryListen {
			return addr
		}
		return ""
	}}
}

// probeConfig writes a config file of one project, which is all the
// settings need beside the listen address.
func probeConfig(t *testing.T, extra string) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "ariesd.yaml")
	if err := os.WriteFile(cfg, []byte("project: "+upgradeProject+"\n"+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// liveListener serves the daemon's own health paths on loopback, with
// ready's answer from why, until the test ends.
func liveListener(t *testing.T, why func() string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// t.Context ends before the cleanups run, which stops Serve.
	done := make(chan error, 1)
	go func() {
		done <- (*telemetry.Telemetry)(nil).Serve(t.Context(), l, telemetry.ServeOptions{Ready: func(context.Context) string { return why() }})
	}()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return l.Addr().String()
}

// atomicString is a string the listener's goroutine reads while the
// test sets it.
type atomicString struct{ v atomic.Pointer[string] }

func (a *atomicString) Store(s string) { a.v.Store(&s) }

func (a *atomicString) Load() string {
	if p := a.v.Load(); p != nil {
		return *p
	}
	return ""
}

func TestProbe(t *testing.T) {
	t.Parallel()
	var reason atomicString
	addr := liveListener(t, reason.Load)
	cfg := probeConfig(t, "")

	tests := []struct {
		name, why string
		args      []string
		ok        bool
		stdout    string
	}{
		{"live", "", []string{"live"}, true, "ok\n"},
		{"live while not ready", "the store is not open", []string{"live"}, true, "ok\n"},
		{"ready", "", []string{"ready"}, true, "ready\n"},
		{"not ready", "the store is not open", []string{"ready"}, false, "not ready: the store is not open\n"},
	}
	for _, tt := range tests {
		// Serial within the test: each case sets the one listener's answer.
		reason.Store(tt.why)
		var out, errOut bytes.Buffer
		err := probeCmd(t.Context(), probeEnv(&out, &errOut, addr), append(tt.args, "--config", cfg))
		if tt.ok != (err == nil) {
			t.Errorf("%s: %v, want ok %v", tt.name, err, tt.ok)
		}
		if !tt.ok {
			var code exitError
			if !errors.As(err, &code) || code != 1 {
				t.Errorf("%s: %v, want exit status 1", tt.name, err)
			}
		}
		if out.String() != tt.stdout || errOut.Len() != 0 {
			t.Errorf("%s: stdout %q, stderr %q, want stdout %q", tt.name, out.String(), errOut.String(), tt.stdout)
		}
	}

	// The address from the config file, as serve reads it, when the
	// environment names none.
	var out bytes.Buffer
	if err := probeCmd(t.Context(), probeEnv(&out, &out, ""), []string{"live", "--config", probeConfig(t, "telemetry:\n  listen: "+addr+"\n")}); err != nil || out.String() != "ok\n" {
		t.Errorf("from the config file: %v, %q", err, out.String())
	}
}

// TestProbeSilentListener holds the probe to its time: a listener that
// accepts and never answers fails it within the timeout, not kubelet's.
func TestProbeSilentListener(t *testing.T) {
	t.Parallel()
	addr := clienttest.SilentPort(t)
	cfg := probeConfig(t, "")
	for _, which := range []string{"live", "ready"} {
		var out, errOut bytes.Buffer
		start := time.Now()
		err := probeCmd(t.Context(), probeEnv(&out, &errOut, addr), []string{which, "--config", cfg, "--timeout", "200ms"})
		took := time.Since(start)
		if err == nil || !strings.Contains(err.Error(), "no answer from") || !strings.Contains(err.Error(), "within 200ms") || !strings.Contains(err.Error(), "fix:") {
			t.Errorf("%s: %v, want no answer within 200ms, with a fix", which, err)
		}
		if took > 2*time.Second {
			t.Errorf("%s: took %s with a timeout of 200ms", which, took)
		}
		if out.Len() != 0 {
			t.Errorf("%s: stdout %q", which, out.String())
		}
	}
}

func TestProbeNoListener(t *testing.T) {
	t.Parallel()
	cfg := probeConfig(t, "")
	var out bytes.Buffer
	err := probeCmd(t.Context(), probeEnv(&out, &out, ""), []string{"live", "--config", cfg})
	if err == nil || !strings.Contains(err.Error(), "no telemetry listen address") || !strings.Contains(err.Error(), "fix: set listen: under telemetry:") {
		t.Errorf("no address: %v", err)
	}
	// Nothing listening: refused at once, with a fix.
	err = probeCmd(t.Context(), probeEnv(&out, &out, clienttest.DeadPort(t)), []string{"ready", "--config", cfg})
	if err == nil || !strings.Contains(err.Error(), "fix: check that ariesd serve is running") {
		t.Errorf("dead port: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("printed %q", out.String())
	}
}

func TestProbeUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		nil,
		{"alive"},
		{"--timeout", "1s"},
		{"live", "extra"},
		{"live", "--timeout", "0s"},
		{"ready", "--timeout", "2m"},
		{"ready", "--dsn", "postgres://aries@/aries"},
	} {
		var out bytes.Buffer
		err := probeCmd(t.Context(), probeEnv(&out, &out, "127.0.0.1:9"), args)
		var ue usageError
		if !errors.As(err, &ue) {
			t.Errorf("%q: %v, want a usage error", args, err)
		}
	}
}

// TestProbeAnswerIsOneSafeLine holds what the probe prints of an answer
// to one line of safe text, however long or odd the body.
func TestProbeAnswerIsOneSafeLine(t *testing.T) {
	t.Parallel()
	addr, _ := rawServer(t, func(c net.Conn, _ *http.Request, _ <-chan struct{}) {
		body := "not ready: \x1b[31mred\x1b[0m\nsecond line\n" + strings.Repeat("x", 4096)
		_, _ = c.Write([]byte("HTTP/1.1 503 Service Unavailable\r\nContent-Type: text/plain\r\nConnection: close\r\n\r\n" + body))
	})
	var out bytes.Buffer
	err := probeCmd(t.Context(), probeEnv(&out, &out, addr), []string{"ready", "--config", probeConfig(t, "")})
	if err == nil {
		t.Fatal("ok on a 503")
	}
	if strings.Count(out.String(), "\n") != 1 || strings.Contains(out.String(), "\x1b") || strings.Contains(out.String(), "second line") || out.Len() > 300 {
		t.Errorf("printed %q", out.String())
	}
}

// TestProbeFollowsNoRedirect: a 302 to a path that answers 200 fails the
// probe, and the probe asks nothing more.
func TestProbeFollowsNoRedirect(t *testing.T) {
	t.Parallel()
	addr, requests := rawServer(t, func(c net.Conn, r *http.Request, _ <-chan struct{}) {
		if r.URL.Path == "/elsewhere" {
			_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 6\r\n\r\nready\n"))
			return
		}
		_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: /elsewhere\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"))
	})
	var out bytes.Buffer
	err := probeCmd(t.Context(), probeEnv(&out, &out, addr), []string{"ready", "--config", probeConfig(t, "")})
	var code exitError
	if !errors.As(err, &code) || code != 1 {
		t.Errorf("%v, want exit status 1 on a 302", err)
	}
	if out.String() != "302 Found\n" {
		t.Errorf("printed %q, want the 302's status", out.String())
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("%d requests, want 1: the redirect was followed", n)
	}
}

// TestProbeStalledBody: an answer whose headers come and whose body
// stalls fails within the timeout, as one that never answers does.
func TestProbeStalledBody(t *testing.T) {
	t.Parallel()
	addr, _ := rawServer(t, func(c net.Conn, _ *http.Request, stop <-chan struct{}) {
		_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nre"))
		<-stop
	})
	var out bytes.Buffer
	start := time.Now()
	err := probeCmd(t.Context(), probeEnv(&out, &out, addr), []string{"live", "--config", probeConfig(t, ""), "--timeout", "200ms"})
	if err == nil || !strings.Contains(err.Error(), "within 200ms") || !strings.Contains(err.Error(), "fix:") {
		t.Errorf("%v, want no answer within 200ms, with a fix", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %s with a timeout of 200ms", took)
	}
	if out.Len() != 0 {
		t.Errorf("printed %q", out.String())
	}
}

// TestProbeCanceled: a probe stopped by a signal says so, with no fix
// that blames the daemon.
func TestProbeCanceled(t *testing.T) {
	t.Parallel()
	addr := clienttest.SilentPort(t)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	var out bytes.Buffer
	err := probeCmd(ctx, probeEnv(&out, &out, addr), []string{"ready", "--config", probeConfig(t, ""), "--timeout", "10s"})
	if err == nil || !strings.HasSuffix(err.Error(), " canceled") || strings.Contains(err.Error(), "fix:") {
		t.Errorf("%v, want a plain cancellation", err)
	}
}

// rawServer answers each connection on loopback with respond, after
// reading its request, so that the answer is never one before it. It
// counts the requests. respond may block on stop, which closes when the
// test ends; the cleanup waits for every goroutine it started.
func rawServer(t *testing.T, respond func(c net.Conn, r *http.Request, stop <-chan struct{})) (string, *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer func() { _ = c.Close() }()
				r, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil {
					return
				}
				requests.Add(1)
				respond(c, r, stop)
			})
		}
	})
	t.Cleanup(func() {
		close(stop)
		_ = l.Close()
		wg.Wait()
	})
	return l.Addr().String(), &requests
}
