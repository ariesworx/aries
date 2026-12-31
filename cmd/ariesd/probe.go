package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/safetext"
	"github.com/ariesworx/aries/internal/server"
)

// An exec probe (docs/design/kubernetes.md §5): kubelet's own httpGet
// connects to the pod's address, and the telemetry listener answers on
// loopback alone, so the probe is a process in the pod's network
// namespace that asks the listener and says by its exit status. The
// image has no shell and no curl, only ariesd.

// defaultProbeTimeout is how long a probe waits for its answer, from
// the dial to the body. It starts once the process has started and
// read its settings, so it is under kubelet's default timeoutSeconds,
// 1s, to leave that time; kubelet's timeoutSeconds must be more than
// --timeout for the probe's reason to reach kubelet's events.
const defaultProbeTimeout = 800 * time.Millisecond

// maxProbeTimeout caps --timeout: a probe must never hang kubelet,
// whatever it is given.
const maxProbeTimeout = time.Minute

// probeLine caps what the probe reads of an answer's body, whose first
// line it prints: the listener's answers are a word or one line.
const probeLine = 256

// probePath is the path `ariesd probe WHICH` asks for. A switch, not a
// package map, so that nothing is allocated at init (TestInitAllocations):
// a probe starts a process every few seconds.
func probePath(which string) (string, bool) {
	switch which {
	case "live":
		return "/healthz", true
	case "ready":
		return "/readyz", true
	}
	return "", false
}

// probeCmd runs `ariesd probe live|ready [--config FILE] [--timeout D]`:
// a GET of /healthz or /readyz on the telemetry listener the settings
// name, as serve reads them. It prints the answer's first line and
// returns nil on a 200, and exitError(1) on any other status; no answer
// within the timeout, or none at all, is an error with a fix, which
// main prints and exits 1 on.
func probeCmd(ctx context.Context, env adminEnv, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageError("probe needs live or ready")
	}
	path, ok := probePath(args[0])
	if !ok {
		return usageError(fmt.Sprintf("probe %q: want live or ready", args[0]))
	}
	var cfgPath string
	timeout := defaultProbeTimeout
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfgPath, "config", "", "config file")
	fs.DurationVar(&timeout, "timeout", defaultProbeTimeout, "how long to wait for the answer")
	if err := fs.Parse(args[1:]); err != nil {
		return usageError(err.Error())
	}
	switch {
	case fs.NArg() > 0:
		return usageError("probe takes live or ready and no other argument")
	case timeout <= 0 || timeout > maxProbeTimeout:
		return usageError(fmt.Sprintf("--timeout %s: want more than 0 and at most %s", timeout, maxProbeTimeout))
	}
	s, err := server.ResolveSettings(server.Settings{}, cfgPath, env.getenv)
	if err != nil {
		return err
	}
	if s.Telemetry.Listen == "" {
		return fmt.Errorf("no telemetry listen address, so there is nothing to probe; fix: set listen: under telemetry: in the config file, "+
			"or $%s, to the loopback HOST:PORT ariesd serve listens on, such as 127.0.0.1:9464", server.EnvTelemetryListen)
	}
	host, port, err := net.SplitHostPort(s.Telemetry.Listen)
	if err != nil {
		return err // ResolveSettings checked it
	}
	url := "http://" + net.JoinHostPort(host, port) + path
	code, line, err := probe(ctx, url, timeout)
	switch {
	case errors.Is(err, context.Canceled):
		// Stopped by a signal (kubelet's, or a person's): nothing to fix.
		return fmt.Errorf("probe %s canceled", url)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("no answer from %s within %s; fix: check that ariesd serve is running and not stalled (`ariesd status`), "+
			"or give the probe longer with --timeout and kubelet's timeoutSeconds", url, timeout)
	case err != nil:
		return fmt.Errorf("probe %s: %w; fix: check that ariesd serve is running with this config and its telemetry listener on %s",
			url, err, s.Telemetry.Listen)
	}
	_, _ = fmt.Fprintln(env.stdout, line)
	if code != http.StatusOK {
		return exitError(1)
	}
	return nil
}

// probe GETs url within timeout, through no proxy and following no
// redirect, and returns the status and the first line of the body,
// escaped to print on one line.
func probe(ctx context.Context, url string, timeout time.Duration) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	c := &http.Client{
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	line, err := bufio.NewReader(io.LimitReader(resp.Body, probeLine)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		return 0, "", err
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		line = resp.Status
	}
	return resp.StatusCode, safetext.Line(line), nil
}
