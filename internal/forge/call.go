// Package forge is aries's one layer over the forge, the host of the
// repository's changes and CI (docs/design/forge.md). It holds:
//
//   - [Forge], the interface every forge implements, and its neutral
//     types: [Change] with its [State], [Merge], labels and files,
//     [Check] with its [Conclusion], [File] with its line counts, and a
//     change's [Detail] with its [CIRun]s. GitHub's implementation, over
//     gh, is the package forge/github; a host's own words stay there.
//   - [Settings], the forge: setting of .aries.yaml, and [Resolved], what
//     a command reads it as: the [Kind], and a host other than the
//     kind's own, held to the checkout's origin.
//   - [Call], how every forge command runs: each call has a timeout of
//     its own and a bounded retry with backoff, which honors a
//     Retry-After the host gave; and a forge that could not be reached
//     is a typed result, [Unavailable], told apart from an answer, such
//     as a check that failed. The dispatcher holds its starts on it
//     rather than counting it as a CI failure, and the commands'
//     refusals say the forge was not reached (Fix).
//   - [ParseDiff], git's unified diff read into [File]s, for any forge
//     whose diff is git's.
package forge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Run runs a command in dir and returns its standard output, and an
// error when it fails; the output is returned either way.
type Run func(ctx context.Context, dir, name string, args ...string) ([]byte, error)

// Policy is how long one call may take and how often it is tried.
type Policy struct {
	// Timeout is how long one attempt may take.
	Timeout time.Duration
	// Attempts is how many times a call is tried, the first included.
	Attempts int
	// Backoff is the wait after the first failed attempt, doubled after
	// each later one; a Retry-After the host gave replaces it.
	Backoff time.Duration
	// MaxWait caps any one wait, Retry-After's included.
	MaxWait time.Duration
	// Sleep waits d or until ctx ends; nil waits on a timer. Tests
	// replace it.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Default is the policy of every forge call aries makes: a minute an
// attempt, three attempts, 2s and then 4s between them, and no wait over
// 30s. A forge down for longer is Unavailable, and the caller decides
// when to ask again.
var Default = Policy{Timeout: time.Minute, Attempts: 3, Backoff: 2 * time.Second, MaxWait: 30 * time.Second}

// withDefaults is p with Default's value for each field it leaves zero.
func (p Policy) withDefaults() Policy {
	if p.Timeout <= 0 {
		p.Timeout = Default.Timeout
	}
	if p.Attempts <= 0 {
		p.Attempts = Default.Attempts
	}
	if p.Backoff <= 0 {
		p.Backoff = Default.Backoff
	}
	if p.MaxWait <= 0 {
		p.MaxWait = Default.MaxWait
	}
	return p
}

// Fix is the next step of a refusal for a forge that was not reached.
const Fix = "the forge (GitHub) could not be reached: check its status and that `gh auth status` passes here, then run again"

// Unavailable is a forge that could not be reached: down, failing,
// limiting the rate, timed out, or refusing gh's sign-in (Auth). It is
// not an answer about the work, and is never a CI failure.
type Unavailable struct {
	// Op names the call, such as "gh pr list".
	Op string
	// Auth is true when the forge refused gh's credentials: the model's
	// own sign-in is another matter.
	Auth bool
	// Err is the last attempt's error.
	Err error
}

func (u *Unavailable) Error() string {
	why := "could not be reached"
	if u.Auth {
		why = "refused gh's sign-in"
	}
	return fmt.Sprintf("%s: the forge %s: %v", u.Op, why, u.Err)
}

func (u *Unavailable) Unwrap() error { return u.Err }

// IsUnavailable reports whether err is, or wraps, an *Unavailable.
func IsUnavailable(err error) bool {
	var u *Unavailable
	return errors.As(err, &u)
}

// ExitError is a command that ran and failed, with the whole of its
// standard error; its message holds the first line alone.
type ExitError struct {
	Err    error
	Stderr string
}

func (e *ExitError) Error() string {
	first, _, _ := strings.Cut(strings.TrimSpace(e.Stderr), "\n")
	if first == "" {
		return e.Err.Error()
	}
	return e.Err.Error() + ": " + first
}

func (e *ExitError) Unwrap() error { return e.Err }

// waitDelay is how long Command waits, once its context ends and the
// command is killed, for the command's output to close: a child it
// started can hold it open after it is gone.
const waitDelay = 5 * time.Second

// Command runs name in dir once, with no timeout or retry of its own:
// Call adds those. A failure is an *ExitError.
func Command(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	return command(ctx, waitDelay, nil, dir, name, args...)
}

// CommandEnv is Command with env, each NAME=value, added to the
// process's environment: the GitHub forge hands gh a host this way
// (GH_HOST).
func CommandEnv(env ...string) Run {
	env = slices.Clone(env)
	return func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		return command(ctx, waitDelay, env, dir, name, args...)
	}
}

// CommandIn is Command with env, each NAME=value, as the whole of the
// command's environment, in place of the process's: the GitHub forge
// leaves variables out this way.
func CommandIn(env []string) Run {
	env = slices.Clone(env)
	return func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		return runIn(ctx, waitDelay, env, dir, name, args...)
	}
}

func command(ctx context.Context, wait time.Duration, env []string, dir, name string, args ...string) ([]byte, error) {
	var all []string
	if len(env) > 0 {
		all = append(os.Environ(), env...)
	}
	return runIn(ctx, wait, all, dir, name, args...)
}

// runIn runs name with env as its whole environment, or the process's
// when env is nil.
func runIn(ctx context.Context, wait time.Duration, env []string, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // gh, with an explicit argv and no shell
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = wait
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), &ExitError{Err: err, Stderr: stderr.String()}
	}
	return stdout.Bytes(), nil
}

// Call runs name with args in dir through run (Command when nil) under
// policy p: each attempt under p.Timeout, and an attempt that met an
// outage tried again after a backoff, up to p.Attempts. It returns the
// first answer, failed or not, with its output; *Unavailable when every
// attempt met an outage or the forge refused gh's sign-in; and the
// caller's own context error, unwrapped, when ctx ended.
func Call(ctx context.Context, p Policy, run Run, dir, name string, args ...string) ([]byte, error) {
	p = p.withDefaults()
	if run == nil {
		run = Command
	}
	op := strings.Join(append([]string{name}, args[:min(2, len(args))]...), " ")
	wait := p.Backoff
	for attempt := 1; ; attempt++ {
		actx, cancel := context.WithTimeout(ctx, p.Timeout)
		out, err := run(actx, dir, name, args...)
		timedOut := actx.Err() != nil && ctx.Err() == nil
		cancel()
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		text := errText(err)
		kind := classify(text)
		if timedOut {
			kind, err = outage, fmt.Errorf("timed out after %v: %w", p.Timeout, err)
		}
		switch kind {
		case answer:
			return out, err
		case auth:
			return out, &Unavailable{Op: op, Auth: true, Err: err}
		}
		if attempt >= p.Attempts {
			return out, &Unavailable{Op: op, Err: err}
		}
		d := wait
		if ra := retryAfter(text); ra > 0 {
			d = ra
		}
		if err := sleep(ctx, p, min(d, p.MaxWait)); err != nil {
			return out, err
		}
		wait *= 2
	}
}

func sleep(ctx context.Context, p Policy, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// errText is what err says, the whole of a command's standard error
// included.
func errText(err error) string {
	var ee *ExitError
	if errors.As(err, &ee) {
		return err.Error() + "\n" + ee.Stderr
	}
	return err.Error()
}

type kind int

const (
	answer kind = iota // the forge answered: not retried
	outage             // the forge was not reached: retried
	auth               // the forge refused gh's sign-in: not retried
)

// authSigns are what gh says when the forge refuses its credentials.
var authSigns = []string{"http 401", "gh auth login", "bad credentials", "authentication required",
	"not logged into", "requires authentication"}

// outageSigns are what gh, Go's network stack and the host say when the
// forge could not be reached or would not serve.
var outageSigns = []string{
	"http 429", "rate limit", "abuse detection",
	"service unavailable", "bad gateway", "gateway timeout", "internal server error",
	"error connecting to", "connection refused", "connection reset", "no such host",
	"network is unreachable", "temporary failure in name resolution", "i/o timeout",
	"tls handshake", "unexpected eof", "timeout awaiting", "deadline exceeded",
	"server is temporarily unavailable", "something went wrong",
}

// classify says whether text is the forge's answer, an outage or a
// refused sign-in.
func classify(text string) kind {
	s := strings.ToLower(text)
	for _, w := range authSigns {
		if strings.Contains(s, w) {
			return auth
		}
	}
	if httpStatus5xx(s) {
		return outage
	}
	for _, w := range outageSigns {
		if strings.Contains(s, w) {
			return outage
		}
	}
	return answer
}

// httpStatus5xx reports whether s holds gh's "HTTP 5NN".
func httpStatus5xx(s string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], "http 5")
		if j < 0 {
			return false
		}
		k := i + j + len("http ")
		if k+3 <= len(s) && isDigits(s[k:k+3]) && (k+3 == len(s) || !isDigit(s[k+3])) {
			return true
		}
		i = k
	}
}

// retryAfter is the wait a host asked for in text, as a Retry-After
// header or a "retry after N seconds", or 0.
func retryAfter(text string) time.Duration {
	s := strings.ToLower(text)
	for _, mark := range []string{"retry-after:", "retry after "} {
		i := strings.Index(s, mark)
		if i < 0 {
			continue
		}
		rest := strings.TrimLeft(s[i+len(mark):], " \t")
		n := 0
		for n < len(rest) && isDigit(rest[n]) {
			n++
		}
		if secs, err := strconv.Atoi(rest[:n]); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return 0
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isDigits(s string) bool {
	for i := range len(s) {
		if !isDigit(s[i]) {
			return false
		}
	}
	return true
}
