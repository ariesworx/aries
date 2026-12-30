package relay

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// fakeConn is a project's connection: events served from a fake log,
// watch taken, and lost on demand. With ringOnce, its first events call
// pushes, as a commit during a read would.
type fakeConn struct {
	log      *fakeLog
	onPush   func(proto.Push)
	ringOnce bool

	mu     sync.Mutex
	rung   bool
	lost   bool
	events int
}

var errLost = errors.New("the connection is lost")

func (c *fakeConn) Call(ctx context.Context, op string, args, result any) error {
	switch op {
	case proto.OpWatch:
		return nil
	case proto.OpEvents:
		a := args.(proto.EventsArgs)
		res, err := c.log.Events(ctx, a.After, a.Limit)
		if err != nil {
			return err
		}
		*result.(*proto.EventsResult) = res
		c.mu.Lock()
		c.events++
		ring := c.ringOnce && !c.rung
		c.rung = c.rung || ring
		c.mu.Unlock()
		if ring {
			c.onPush(proto.Push{Op: proto.EvEvent})
		}
		return nil
	}
	return errors.New("not faked: " + op)
}

func (c *fakeConn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lost {
		return errLost
	}
	return nil
}

func (c *fakeConn) Close() error { return nil }

// fakeServer dials fakeConns and counts the dials and the sign-ins.
type fakeServer struct {
	mu       sync.Mutex
	logs     map[string]*fakeLog
	ringOnce bool
	conns    []*fakeConn
	dials    map[string]int
	gen      int
}

func (f *fakeServer) dial(_ context.Context, project string, onPush func(proto.Push)) (conn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dials[project]++
	c := &fakeConn{log: f.logs[project], onPush: onPush, ringOnce: f.ringOnce}
	f.conns = append(f.conns, c)
	return c, nil
}

func (f *fakeServer) signIn(context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gen, nil
}

func (f *fakeServer) dialsOf(project string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dials[project]
}

func (f *fakeServer) eventsCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.conns {
		c.mu.Lock()
		n += c.events
		c.mu.Unlock()
	}
	return n
}

// newFakeRelay is a relay of projects over f, its events taken by a.
func newFakeRelay(t *testing.T, f *fakeServer, a Adapter, projects ...string) *Relay {
	t.Helper()
	text := "server:\n  url: https://aries.example.com\nkey: id_ed25519\ndata_dir: /d\nprojects:\n"
	for _, p := range projects {
		text += "  - " + p + "\n"
	}
	cfg, err := Parse([]byte(text), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.DataDir = dataDir(t)
	rl, err := New(cfg, Env{Adapter: a})
	if err != nil {
		t.Fatal(err)
	}
	rl.dial, rl.signInFn = f.dial, f.signIn
	return rl
}

// run runs rl until the returned stop is called; stop waits for Run to
// return, which synctest holds to every goroutine of it having ended.
func run(rl *Relay) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		rl.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// A push during a read rings the doorbell: the next round is at once,
// not after poll_interval; and with nothing rung, the next is after it.
func TestRunDoorbellGivesOneMoreRound(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		log := &fakeLog{epoch: epoch1}
		log.add(3)
		f := &fakeServer{logs: map[string]*fakeLog{projectA: log}, dials: map[string]int{}, ringOnce: true}
		rl := newFakeRelay(t, f, &capture{}, projectA)
		stop := run(rl)
		time.Sleep(time.Second)
		synctest.Wait()
		if n := f.eventsCalls(); n != 2 {
			t.Errorf("reads within a second of a push = %d, want 2: the read, and one more at once", n)
		}
		if rl.Ready(t.Context()) != "" {
			t.Errorf("not ready after a good read")
		}
		time.Sleep(DefaultPollInterval)
		synctest.Wait()
		if n := f.eventsCalls(); n != 3 {
			t.Errorf("reads after poll_interval = %d, want 3", n)
		}
		stop()
	})
}

// A lost connection is made again at the next round, and a live one is
// kept.
func TestRunRedialsALostConnection(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		log := &fakeLog{epoch: epoch1}
		log.add(2)
		f := &fakeServer{logs: map[string]*fakeLog{projectA: log}, dials: map[string]int{}}
		rl := newFakeRelay(t, f, &capture{}, projectA)
		stop := run(rl)
		time.Sleep(DefaultPollInterval + time.Second)
		synctest.Wait()
		if n := f.dialsOf(projectA); n != 1 {
			t.Errorf("dials with the connection live = %d, want 1", n)
		}
		f.mu.Lock()
		f.conns[0].mu.Lock()
		f.conns[0].lost = true
		f.conns[0].mu.Unlock()
		f.mu.Unlock()
		time.Sleep(2 * DefaultPollInterval)
		synctest.Wait()
		if n := f.dialsOf(projectA); n != 2 {
			t.Errorf("dials after the connection was lost = %d, want 2", n)
		}
		stop()
	})
}

// A new sign-in has every project's connection made again with it.
func TestRunRedialsEveryProjectOnANewSignIn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		a, b := &fakeLog{epoch: epoch1}, &fakeLog{epoch: epoch2}
		a.add(1)
		b.add(1)
		f := &fakeServer{logs: map[string]*fakeLog{projectA: a, projectB: b}, dials: map[string]int{}}
		rl := newFakeRelay(t, f, &capture{}, projectA, projectB)
		stop := run(rl)
		time.Sleep(time.Second)
		synctest.Wait()
		f.mu.Lock()
		f.gen++
		f.mu.Unlock()
		time.Sleep(DefaultPollInterval)
		synctest.Wait()
		if da, db := f.dialsOf(projectA), f.dialsOf(projectB); da != 2 || db != 2 {
			t.Errorf("dials after a new sign-in = %d and %d, want 2 each", da, db)
		}
		stop()
	})
}

// A first round that fails leaves /readyz not ready; Run returns at
// cancel with none of its goroutines left (synctest.Test fails on one).
func TestRunNotReadyAfterAFailureAndStops(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		log := &fakeLog{epoch: epoch1, fail: &proto.Error{Code: proto.CodeUnavailable, Message: "down"}}
		f := &fakeServer{logs: map[string]*fakeLog{projectA: log}, dials: map[string]int{}}
		rl := newFakeRelay(t, f, &capture{}, projectA)
		stop := run(rl)
		time.Sleep(time.Second)
		synctest.Wait()
		if rl.Ready(t.Context()) == "" {
			t.Errorf("ready after a first read that failed")
		}
		log.mu.Lock()
		log.fail = nil
		log.mu.Unlock()
		time.Sleep(DefaultPollInterval)
		synctest.Wait()
		if r := rl.Ready(t.Context()); r != "" {
			t.Errorf("not ready after a good read: %s", r)
		}
		stop()
	})
}
