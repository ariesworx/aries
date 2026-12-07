package pgtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// PoolLimit is the most servers a [Pool] runs at once, on a machine with
// eight processors or more. A pool runs one for every two processors Go
// may use (GOMAXPROCS), since a test and its server are each about a
// processor's work, and a test that asks for one while that many are
// held waits. On CI's four processors that is two, where the tests of
// four packages run at once.
const PoolLimit = 4

// poolLimit is the servers a pool on this machine runs at once.
func poolLimit() int {
	return min(PoolLimit, max(1, runtime.GOMAXPROCS(0)/2))
}

// Pool is the Postgres servers of one test binary, which its tests share,
// each in databases of its own ([Pool.Database]), so that tests can run
// in parallel (t.Parallel). A test that needs a server no other test is
// using, one it may stop, freeze, count the sessions of or make a role
// on, takes it alone ([Pool.Alone]).
//
// The pool starts a server when a test asks and none is unused, up to
// one for every two processors and [PoolLimit] at most, each in a
// temporary directory of its own. At that limit a test shares the server
// the fewest others hold, unless one is waiting to take that one alone.
// When the last of a server's tests ends, the pool drops what they left
// on it. [Pool.Close] stops them all and removes their directories. The
// zero value is not usable: make one with [NewPool].
type Pool struct {
	prefix string
	limit  int
	orphan sync.Once // starts the watch for the parent's end (Warm)

	mu      sync.Mutex
	free    *sync.Cond // signaled when a server is given up, a start fails, or the pool closes
	all     []*Server
	state   map[*Server]*serverState
	starts  int // servers starting or started
	waiting int // holders waiting for a server
	held    map[string]*hold
	closed  bool
}

// serverState is who holds a server of the pool.
type serverState struct {
	holders  int  // holders that have it
	alone    bool // its one holder has it alone
	draining bool // a holder waits to take it alone: no one else is given it
	dropping bool // what its last holders left is being dropped
}

// usable reports whether a holder who shares may be given the server.
func (st *serverState) usable() bool { return !st.alone && !st.draining && !st.dropping }

// hold is a holder's server and how many times it has taken it.
type hold struct {
	srv   *Server
	refs  int
	alone bool
}

// NewPool returns a pool whose servers are started each in a new
// directory under the default temporary directory whose name begins
// with prefix. It starts none: the caller should Close it.
func NewPool(prefix string) *Pool {
	p := &Pool{prefix: prefix, limit: poolLimit(), held: map[string]*hold{}, state: map[*Server]*serverState{}}
	p.free = sync.NewCond(&p.mu)
	return p
}

// Server returns the server t's test holds, having first taken one for
// it if it held none: a test and its subtests have the same one, for as
// long as any of them that asked is running. The test gives it up when
// it ends, after the cleanups it registers from here on, so a database
// made on it can be dropped in one. The error is [Start]'s, [ErrNoPostgres]
// included, on which callers skip.
func (p *Pool) Server(t testing.TB) (*Server, error) {
	t.Helper()
	return p.hold(t, p.take)
}

// Alone is [Pool.Server] for a test that needs a server no other test is
// using: to stop, restart or freeze it, count its sessions, or make a
// role on it, which is the server's and not a database's. It waits until
// the tests that share the server have ended, and gives it to no other
// test meanwhile. A test calls it before anything else takes a server
// for it, or it is refused: its server would already be shared.
func (p *Pool) Alone(t testing.TB) (*Server, error) {
	t.Helper()
	return p.hold(t, p.takeAlone)
}

// hold takes, with take, the server t's test holds, and gives it up when
// t ends.
func (p *Pool) hold(t testing.TB, take func(string) (*Server, error)) (*Server, error) {
	t.Helper()
	// A test's server is its top-level test's: a subtest reads what its
	// parent wrote.
	holder, _, _ := strings.Cut(t.Name(), "/")
	s, err := take(holder)
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() {
		if err := p.release(holder); err != nil {
			t.Errorf("drop what the test left on its Postgres server: %v", err)
		}
	})
	return s, nil
}

// Database makes an empty database on the server t's test holds
// ([Pool.Server]) and returns the DSN of [User] on it. The database is
// dropped when t ends, after the cleanups t registers from here on, which
// close what the test opened on it; a drop that fails fails t.
func (p *Pool) Database(t testing.TB) (string, error) {
	t.Helper()
	return p.database(t, (*Server).NewDatabase)
}

// database is Database with the server's database made by create.
func (p *Pool) database(t testing.TB, create func(*Server, context.Context) (string, error)) (string, error) {
	t.Helper()
	s, err := p.Server(t)
	if err != nil {
		return "", err
	}
	dsn, err := create(s, t.Context())
	if err != nil {
		return "", err
	}
	t.Cleanup(func() {
		if err := s.DropDatabase(dsn); err != nil {
			t.Errorf("drop the test's database: %v", err)
		}
	})
	return dsn, nil
}

// Warm starts the pool's first server, if it has none, and leaves it for
// the first test that asks. Called before the tests run, it keeps a test
// that counts goroutines from being the one to start a server. A failure
// to start is reported to the tests, by Server.
//
// From then on the process also ends, and its servers with it, once the
// process that started it is gone: a test binary whose go test was
// killed would otherwise run on to the end of its tests.
func (p *Pool) Warm() {
	p.orphan.Do(func() { endWithParent(func() { _ = p.Close() }) })
	const holder = "\x00warm" // no test's name
	if _, err := p.take(holder); err == nil {
		_ = p.release(holder)
	}
}

// take gives holder a server to share: the one it has, or else one no
// one holds, or a new one, or, at the limit, the one the fewest others
// hold, of those no one holds alone or waits to; or else the next of
// those.
func (p *Pool) take(holder string) (*Server, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		if p.closed {
			return nil, errors.New("pgtest: the pool is closed")
		}
		if h := p.held[holder]; h != nil {
			h.refs++
			return h.srv, nil
		}
		var best *Server
		for _, s := range p.all {
			if st := p.state[s]; st.usable() && (best == nil || st.holders < p.state[best].holders) {
				best = s
			}
		}
		if best == nil || p.state[best].holders > 0 {
			if started, err := p.startOne(); err != nil {
				return nil, err
			} else if started {
				// Another goroutine of the same test may have taken
				// one meanwhile: go round again.
				continue
			}
		}
		if best != nil {
			p.give(holder, best, false)
			return best, nil
		}
		p.wait()
	}
}

// takeAlone gives holder a server no other holder has, and keeps it from
// any other holder until holder gives it up: one no one holds, or a new
// one, or, at the limit, the one with the fewest holders once they have
// given it up.
func (p *Pool) takeAlone(holder string) (*Server, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if h := p.held[holder]; h != nil {
		if !h.alone {
			return nil, fmt.Errorf("pgtest: %s shares its server already: call Alone before anything else takes one for the test", holder)
		}
		h.refs++
		return h.srv, nil
	}
	var drained *Server // the server holder waits for, which no one else is given meanwhile
	defer func() {
		if drained != nil {
			p.state[drained].draining = false
			p.free.Broadcast()
		}
	}()
	for {
		if p.closed {
			return nil, errors.New("pgtest: the pool is closed")
		}
		if drained != nil {
			if st := p.state[drained]; st.holders == 0 && !st.dropping {
				s := drained
				st.draining, drained = false, nil
				p.give(holder, s, true)
				return s, nil
			}
		} else {
			var best *Server
			for _, s := range p.all {
				if st := p.state[s]; !st.alone && !st.draining && (best == nil || st.holders < p.state[best].holders) {
					best = s
				}
			}
			if best != nil && p.state[best].holders == 0 && !p.state[best].dropping {
				p.give(holder, best, true)
				return best, nil
			}
			started, err := p.startOne()
			if err != nil {
				return nil, err
			}
			if started {
				continue
			}
			if best != nil {
				drained = best
				p.state[best].draining = true
			}
		}
		p.wait()
	}
}

// give records holder's first take of s. The caller holds p.mu.
func (p *Pool) give(holder string, s *Server, alone bool) {
	p.held[holder] = &hold{srv: s, refs: 1, alone: alone}
	st := p.state[s]
	st.holders++
	st.alone = alone
}

// wait waits for the pool to change. The caller holds p.mu.
func (p *Pool) wait() {
	p.waiting++
	p.free.Wait()
	p.waiting--
}

// startOne starts a server, if the pool is under its limit, and reports
// whether it did. The caller holds p.mu, which startOne gives up while
// the server starts.
func (p *Pool) startOne() (bool, error) {
	if p.starts >= p.limit {
		return false, nil
	}
	p.starts++
	p.mu.Unlock()
	s, err := p.start()
	p.mu.Lock()
	if err != nil {
		p.starts--
		p.free.Broadcast()
		return false, err
	}
	if p.closed {
		// Close did not know of this one.
		p.mu.Unlock()
		err := errors.Join(s.Stop(), os.RemoveAll(s.dir))
		p.mu.Lock()
		return false, errors.Join(errors.New("pgtest: the pool is closed"), err)
	}
	p.all = append(p.all, s)
	p.state[s] = &serverState{}
	p.free.Broadcast()
	return true, nil
}

// release gives up one of holder's takes, and its hold on the server
// with the last. When no one else holds the server, what its holders
// left, such as a database the daemon under test made for a new
// project, is dropped before anyone is given it, and a failure to drop
// it is the error.
func (p *Pool) release(holder string) error {
	p.mu.Lock()
	h := p.held[holder]
	if h == nil {
		p.mu.Unlock()
		return nil
	}
	if h.refs--; h.refs > 0 {
		p.mu.Unlock()
		return nil
	}
	delete(p.held, holder)
	st := p.state[h.srv]
	st.holders--
	st.alone = false
	if st.holders > 0 || p.closed {
		p.free.Broadcast()
		p.mu.Unlock()
		return nil
	}
	st.dropping = true
	p.mu.Unlock()
	err := h.srv.dropAll()
	p.mu.Lock()
	defer p.mu.Unlock()
	st.dropping = false
	p.free.Broadcast()
	if p.closed {
		// Close stopped the server, perhaps under the drop.
		return nil
	}
	return err
}

// start starts one server in a directory of its own.
func (p *Pool) start() (*Server, error) {
	// Start looks for Postgres too, but only after the directory is made.
	if _, err := lookPostgres(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", p.prefix)
	if err != nil {
		return nil, fmt.Errorf("pgtest: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := Start(ctx, dir)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	return s, nil
}

// Close stops every server the pool started and removes its directory.
// The tests have ended by then; a test still running finds its server
// gone.
func (p *Pool) Close() error {
	p.mu.Lock()
	p.closed = true
	all := p.all
	p.all = nil // the state stays, for the holders still to release
	p.free.Broadcast()
	p.mu.Unlock()
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	for i, s := range all {
		wg.Go(func() { errs[i] = errors.Join(s.Stop(), os.RemoveAll(s.dir)) })
	}
	wg.Wait()
	return errors.Join(errs...)
}
