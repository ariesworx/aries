//go:build unix

package scripts_test

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

// TestReleaseDispatchRevokesOnTerm holds the revoke to a run that is
// cancelled: GitHub signals the step's processes when a run is cancelled
// or times out, and a token issued before then is revoked on the way out
// although the dispatch never answered.
func TestReleaseDispatchRevokesOnTerm(t *testing.T) {
	t.Parallel()
	skipReleaseDispatch(t)
	r := newReleaseDispatch(t)
	goodApp(t, r)
	blocked := filepath.Join(filepath.Dir(r.log), "blocked")
	env := dispatchEnv()
	env["FAKE_BLOCK"] = "POST /repos/example/deploy/dispatches"
	env["FAKE_BLOCKED"] = blocked
	cmd := r.command("dispatch", env)
	// Its own process group, signaled whole, as a runner signals a step.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(blocked); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			t.Fatal("the dispatch request was never sent")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("the script succeeded after TERM, want a failure")
		}
	case <-time.After(30 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		t.Fatal("the script did not end after TERM")
	}
	log := r.finished(t)
	want := []string{
		"GET /repos/example/deploy/installation",
		"POST /app/installations/42/access_tokens",
		"POST /repos/example/deploy/dispatches",
		"DELETE /installation/token",
	}
	if c := dispatchCalls(log); !slices.Equal(c, want) {
		t.Errorf("calls %v, want %v: the token revoked after TERM", c, want)
	}
}
