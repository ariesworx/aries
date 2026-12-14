package forge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// script is a Run that answers each call in turn from its steps, and
// records the calls and how long the caller gave each.
type script struct {
	steps []step
	calls int
	gave  []time.Duration
}

type step struct {
	out    string
	err    error
	stderr string // with err, the error is an *ExitError carrying it
	block  bool   // wait for the call's context to end
}

func (s *script) run(ctx context.Context, _, _ string, _ ...string) ([]byte, error) {
	if dl, ok := ctx.Deadline(); ok {
		s.gave = append(s.gave, time.Until(dl))
	}
	st := s.steps[min(s.calls, len(s.steps)-1)]
	s.calls++
	if st.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	err := st.err
	if err != nil && st.stderr != "" {
		err = &ExitError{Err: err, Stderr: st.stderr}
	}
	return []byte(st.out), err
}

// waits is a Policy's Sleep that records each wait and does not sleep.
type waits []time.Duration

func (w *waits) sleep(_ context.Context, d time.Duration) error {
	*w = append(*w, d)
	return nil
}

func policy(w *waits) Policy {
	return Policy{Timeout: 200 * time.Millisecond, Attempts: 3, Backoff: 2 * time.Second, MaxWait: 30 * time.Second, Sleep: w.sleep}
}

var errExit = errors.New("exit status 1")

func TestCall(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		steps       []step
		wantOut     string
		wantCalls   int
		wantWaits   []time.Duration
		unavailable bool
		auth        bool
		errHas      string
	}{
		{name: "ok at once", steps: []step{{out: "[]"}}, wantOut: "[]", wantCalls: 1},
		{
			name:      "a 502, then ok",
			steps:     []step{{err: errExit, stderr: "HTTP 502: Bad Gateway (https://api.example.com/graphql)"}, {out: "ok"}},
			wantOut:   "ok",
			wantCalls: 2, wantWaits: []time.Duration{2 * time.Second},
		},
		{
			name: "down throughout: retried, then unavailable",
			steps: []step{
				{err: errExit, stderr: "HTTP 503: Service Unavailable"},
				{err: errExit, stderr: "error connecting to api.example.com"},
				{err: errExit, stderr: "dial tcp: lookup api.example.com: no such host"},
			},
			wantCalls: 3, wantWaits: []time.Duration{2 * time.Second, 4 * time.Second},
			unavailable: true, errHas: "no such host",
		},
		{
			name:      "Retry-After is honored",
			steps:     []step{{err: errExit, stderr: "HTTP 429: Too Many Requests\nRetry-After: 7"}, {out: "ok"}},
			wantOut:   "ok",
			wantCalls: 2, wantWaits: []time.Duration{7 * time.Second},
		},
		{
			name:      "Retry-After past the cap waits the cap",
			steps:     []step{{err: errExit, stderr: "API rate limit exceeded; retry after 3600 seconds"}, {out: "ok"}},
			wantOut:   "ok",
			wantCalls: 2, wantWaits: []time.Duration{30 * time.Second},
		},
		{
			name:      "a call that hangs is timed out and retried",
			steps:     []step{{block: true}, {out: "ok"}},
			wantOut:   "ok",
			wantCalls: 2, wantWaits: []time.Duration{2 * time.Second},
		},
		{
			name:      "gh signed out: unavailable, not retried",
			steps:     []step{{err: errExit, stderr: "To get started with GitHub CLI, please run:  gh auth login"}},
			wantCalls: 1, unavailable: true, auth: true,
		},
		{
			name:      "HTTP 401: unavailable, not retried",
			steps:     []step{{err: errExit, stderr: "HTTP 401: Bad credentials (https://api.example.com/graphql)"}},
			wantCalls: 1, unavailable: true, auth: true,
		},
		{
			name:      "glab signed out: unavailable, not retried",
			steps:     []step{{err: errExit, stderr: "glab: 401 Unauthorized (HTTP 401)"}},
			wantCalls: 1, unavailable: true, auth: true,
		},
		{
			name:      "glab with no host signed in: unavailable, not retried",
			steps:     []step{{err: errExit, stderr: "none of the git remotes configured for this repository point to a known GitLab host. Please use `glab auth login` to authenticate and configure a new host for glab."}},
			wantCalls: 1, unavailable: true, auth: true,
		},
		{
			name:      "glab's 502, then ok",
			steps:     []step{{err: errExit, stderr: "glab: 502 Bad Gateway (HTTP 502)"}, {out: "ok"}},
			wantOut:   "ok",
			wantCalls: 2, wantWaits: []time.Duration{2 * time.Second},
		},
		{
			name:      "glab's 404 is an answer",
			steps:     []step{{err: errExit, stderr: "glab: 404 Not Found (HTTP 404)"}},
			wantCalls: 1, errHas: "404",
		},
		{
			name:      "an answer is not retried, and its output kept",
			steps:     []step{{out: `[{"name":"test","bucket":"fail"}]`, err: errExit, stderr: "some checks were not successful"}},
			wantOut:   `[{"name":"test","bucket":"fail"}]`,
			wantCalls: 1, errHas: "some checks were not successful",
		},
		{
			name:      "no PR is an answer",
			steps:     []step{{err: errExit, stderr: `no pull requests found for branch "x"`}},
			wantCalls: 1, errHas: "no pull requests found",
		},
		{
			name:      "a plain error's text is classified too",
			steps:     []step{{err: fmt.Errorf("exit status 1: HTTP 500: Internal Server Error")}, {out: "ok"}},
			wantOut:   "ok",
			wantCalls: 2, wantWaits: []time.Duration{2 * time.Second},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var w waits
			s := &script{steps: tt.steps}
			out, err := Call(t.Context(), policy(&w), s.run, "dir", "gh", "pr", "list")
			if string(out) != tt.wantOut {
				t.Errorf("out = %q, want %q", out, tt.wantOut)
			}
			if s.calls != tt.wantCalls {
				t.Errorf("calls = %d, want %d", s.calls, tt.wantCalls)
			}
			if fmt.Sprint([]time.Duration(w)) != fmt.Sprint(tt.wantWaits) {
				t.Errorf("waits = %v, want %v", w, tt.wantWaits)
			}
			if got := IsUnavailable(err); got != tt.unavailable {
				t.Errorf("IsUnavailable(%v) = %v, want %v", err, got, tt.unavailable)
			}
			var u *Unavailable
			if errors.As(err, &u) && u.Auth != tt.auth {
				t.Errorf("Auth = %v, want %v", u.Auth, tt.auth)
			}
			if tt.errHas != "" && (err == nil || !strings.Contains(err.Error(), tt.errHas)) {
				t.Errorf("err = %v, want it to name %q", err, tt.errHas)
			}
			if tt.errHas == "" && !tt.unavailable && err != nil {
				t.Errorf("err = %v", err)
			}
			for _, g := range s.gave {
				if g > 200*time.Millisecond {
					t.Errorf("a call was given %v, past the timeout", g)
				}
			}
		})
	}
}

// TestCallCanceled holds that the caller's own end is not an outage: it
// is returned as it is, and nothing is retried.
func TestCallCanceled(t *testing.T) {
	t.Parallel()
	var w waits
	ctx, cancel := context.WithCancel(t.Context())
	s := &script{steps: []step{{block: true}}}
	go cancel()
	p := policy(&w)
	p.Timeout = time.Hour
	_, err := Call(ctx, p, s.run, "dir", "gh", "pr", "list")
	if !errors.Is(err, context.Canceled) || IsUnavailable(err) {
		t.Errorf("err = %v, want context.Canceled and not unavailable", err)
	}
	if s.calls != 1 || len(w) != 0 {
		t.Errorf("calls %d, waits %v: want one call and no wait", s.calls, w)
	}
}

// TestCallSleepCanceled holds that a wait between attempts ends with
// the caller's context.
func TestCallSleepCanceled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The context is live through the first attempt, and ends 50ms into
	// the hour's wait that follows it: only the wait can see the end.
	calls := 0
	run := func(actx context.Context, _, _ string, _ ...string) ([]byte, error) {
		calls++
		if actx.Err() != nil {
			t.Errorf("attempt %d began with its context ended", calls)
		}
		time.AfterFunc(50*time.Millisecond, cancel)
		return nil, &ExitError{Err: errExit, Stderr: "HTTP 503"}
	}
	p := Policy{Timeout: time.Minute, Attempts: 3, Backoff: time.Hour, MaxWait: time.Hour}
	start := time.Now()
	_, err := Call(ctx, p, run, "dir", "gh")
	took := time.Since(start)
	if !errors.Is(err, context.Canceled) || IsUnavailable(err) {
		t.Errorf("err = %v, want context.Canceled and not unavailable", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1: the wait is where the end is seen", calls)
	}
	if took < 50*time.Millisecond || took > 10*time.Second {
		t.Errorf("Call returned after %v, want just past the 50ms at which its context ended", took)
	}
}

// TestCommandWaitDelay holds that a command timed out returns even when
// a child it started still holds its output open: the wait gives up
// after waitDelay instead of waiting for the child.
func TestCommandWaitDelay(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	// The orphaned sleep would outlive the test: kill it at the end.
	t.Cleanup(func() {
		b, err := os.ReadFile(pidFile) //nolint:gosec // the test's own file, under t.TempDir
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	// The background sleep keeps stdout open after sh is killed.
	_, err = runIn(ctx, 200*time.Millisecond, nil, dir, sh, "-c", `sleep 30 & echo $! > "$1"; wait`, "sh", pidFile)
	took := time.Since(start)
	if err == nil {
		t.Error("a command killed at its timeout did not fail")
	}
	if took > 5*time.Second {
		t.Errorf("Command returned after %v, want about its timeout and wait delay", took)
	}
}

func TestPolicyDefaults(t *testing.T) {
	t.Parallel()
	p, d := (Policy{}).withDefaults(), Default.withDefaults()
	if p.Timeout != d.Timeout || p.Attempts != d.Attempts || p.Backoff != d.Backoff || p.MaxWait != d.MaxWait {
		t.Errorf("the zero Policy is %+v, want Default %+v", p, Default)
	}
	if Default.Timeout <= 0 || Default.Attempts < 2 || Default.Backoff <= 0 || Default.MaxWait < Default.Backoff {
		t.Errorf("Default = %+v: want a timeout, a retry and a cap past the first backoff", Default)
	}
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   string
		want time.Duration
	}{
		{"Retry-After: 12", 12 * time.Second},
		{"retry-after:5\n", 5 * time.Second},
		{"You have exceeded a secondary rate limit. Please retry after 60 seconds.", 60 * time.Second},
		{"Retry-After: soon", 0},
		{"HTTP 503", 0},
		{"Retry-After: -3", 0},
	}
	for _, tt := range tests {
		if got := retryAfter(tt.in); got != tt.want {
			t.Errorf("retryAfter(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestUnavailableText(t *testing.T) {
	t.Parallel()
	err := &Unavailable{Op: "gh pr list", Err: errors.New("HTTP 503")}
	if got := err.Error(); !strings.Contains(got, "gh pr list") || !strings.Contains(got, "HTTP 503") || !strings.Contains(got, "could not be reached") {
		t.Errorf("Error() = %q", got)
	}
	if !strings.Contains(Fix, "gh auth status") {
		t.Errorf("Fix = %q: want it to name gh auth status", Fix)
	}
	if f := FixFor("glab"); !strings.Contains(f, "glab auth status") || strings.Contains(f, "gh ") {
		t.Errorf("FixFor(glab) = %q: want it to name glab auth status alone", f)
	}
	if FixFor("gh") != Fix {
		t.Errorf("FixFor(gh) = %q; want Fix", FixFor("gh"))
	}
	auth := &Unavailable{Op: "glab api projects/:id/merge_requests", Auth: true, Err: errors.New("HTTP 401")}
	if got := auth.Error(); !strings.Contains(got, "refused glab's sign-in") {
		t.Errorf("Error() = %q; want it to name glab's sign-in", got)
	}
	wrapped := fmt.Errorf("gh pr view: %w", err)
	if !IsUnavailable(wrapped) {
		t.Error("IsUnavailable does not see through a wrap")
	}
	if IsUnavailable(nil) || IsUnavailable(errors.New("HTTP 503")) {
		t.Error("IsUnavailable is true for what is not an *Unavailable")
	}
}

// TestCommand runs a real program through Command: its output, and the
// whole of its standard error kept on the error while the message holds
// the first line.
func TestCommand(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	out, err := Command(t.Context(), t.TempDir(), sh, "-c", "echo out; printf 'first\\nRetry-After: 9\\n' >&2; exit 1")
	if string(out) != "out\n" {
		t.Errorf("out = %q", out)
	}
	var ee *ExitError
	if !errors.As(err, &ee) || !strings.Contains(ee.Stderr, "Retry-After: 9") {
		t.Fatalf("err = %#v, want an *ExitError with the whole of stderr", err)
	}
	if msg := err.Error(); !strings.HasSuffix(msg, ": first") {
		t.Errorf("Error() = %q, want the first line of stderr", msg)
	}
	if out, err := Command(t.Context(), t.TempDir(), sh, "-c", "echo fine"); err != nil || string(out) != "fine\n" {
		t.Errorf("Command = %q, %v", out, err)
	}
}

// TestCommandIn runs a program with exactly the environment it is
// given: how the GitHub forge hands gh a host (GH_HOST) and leaves the
// enterprise tokens out.
func TestCommandIn(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	run := CommandIn([]string{"ARIES_FORGE_TEST=git.example.com"})
	out, err := run(t.Context(), t.TempDir(), sh, "-c", `printf '%s|%s' "$ARIES_FORGE_TEST" "${HOME-unset}"`)
	if err != nil || string(out) != "git.example.com|unset" {
		t.Errorf("CommandIn's run = %q, %v; want the variable and nothing of the process's", out, err)
	}
}
