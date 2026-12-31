package relay

import (
	"bufio"
	"context"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// RequireNATSEnv names the environment variable that makes a missing
// nats-server a failure rather than a skip, as ARIES_REQUIRE_POSTGRES
// does for Postgres.
const RequireNATSEnv = "ARIES_REQUIRE_NATS"

// natsServer is a nats-server the test started, with JetStream, on a
// loopback port and a store of its own.
type natsServer struct {
	t     *testing.T
	bin   string
	port  int
	store string
	cmd   *exec.Cmd
	done  chan struct{}
}

// startNATS starts a nats-server from PATH, or skips the test without
// one unless ARIES_REQUIRE_NATS is set. It is stopped when the test ends.
func startNATS(t *testing.T) *natsServer {
	t.Helper()
	bin, err := exec.LookPath("nats-server")
	if err != nil {
		if v := os.Getenv(RequireNATSEnv); v != "" && v != "0" {
			t.Fatalf("%s is set but nats-server is not on PATH: install a nats-server release and put its directory on PATH", RequireNATSEnv)
		}
		t.Skip("nats-server is not on PATH; set " + RequireNATSEnv + "=1 to fail instead")
	}
	s := &natsServer{t: t, bin: bin, port: freePort(t), store: t.TempDir()}
	s.start()
	t.Cleanup(s.stop)
	return s
}

// url is the server's client URL.
func (s *natsServer) url() string { return "nats://127.0.0.1:" + strconv.Itoa(s.port) }

// start runs the server on its port and store, and waits until it is
// ready.
func (s *natsServer) start() {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.Command(s.bin, "-a", "127.0.0.1", "-p", strconv.Itoa(s.port), "-js", "-sd", s.store, "--http_port", "0") //nolint:gosec // nats-server from PATH, the test's own arguments
	stderr, err := cmd.StderrPipe()
	if err != nil {
		s.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		s.t.Fatalf("start nats-server: %v", err)
	}
	s.cmd, s.done = cmd, make(chan struct{})
	ready := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(stderr)
		said := false
		for sc.Scan() {
			if !said && strings.Contains(sc.Text(), "Server is ready") {
				said = true
				close(ready)
			}
		}
		_ = cmd.Wait()
		close(s.done)
	}()
	select {
	case <-ready:
	case <-s.done:
		s.t.Fatalf("nats-server exited before it was ready")
	case <-ctx.Done():
		s.stop()
		s.t.Fatalf("nats-server was not ready within 30s")
	}
}

// stop kills the server, if it runs, and waits for it.
func (s *natsServer) stop() {
	if s.cmd == nil {
		return
	}
	_ = s.cmd.Process.Kill()
	<-s.done
	s.cmd = nil
}

// freePort is a loopback port free now, for a server that must come back
// on the same one.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() //nolint:errcheck // a probe
	return l.Addr().(*net.TCPAddr).Port
}

// eventually calls f until it returns nil, or fails the test after d.
func eventually(t *testing.T, d time.Duration, f func() error) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		err := f()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after %s: %v", d, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
