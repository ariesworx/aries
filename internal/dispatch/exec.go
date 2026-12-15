package dispatch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/brief"
	"github.com/ariesworx/aries/internal/gitx"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext"
)

// Exec is the Tracker over the aries binary: each call runs
// `aries -C DIR --json --no-queue …`, with ARIES_SESSION set to the
// session it acts in, and reads the one JSON document it prints. A write
// that cannot reach the server fails rather than waiting in the outbox,
// and an answer from this machine's cache counts as the server not
// reached: the dispatcher never acts on a stale copy.
type Exec struct {
	// Aries is the aries binary; Dir the repository it runs in.
	Aries, Dir string
	// Environ is the environment it runs aries in, before ARIES_SESSION.
	Environ []string
	// Session is the dispatcher's own session, for what it reads.
	Session string
	// Capped are the model ids whose output counts toward the day's cap
	// beside Opus's: the labels the table marks capped (Table.CappedIDs).
	Capped []string
}

// errorDoc is a refusal as `aries --json` prints it.
type errorDoc struct {
	Error *struct {
		Code    proto.Code `json:"code"`
		Message string     `json:"message"`
		Fix     string     `json:"fix"`
	} `json:"error"`
	Cached bool `json:"cached"`
}

// run runs aries with args as session, stdin given, and decodes its
// document into out.
func (e *Exec) run(ctx context.Context, session, stdin string, out any, args ...string) error {
	full := append([]string{"-C", e.Dir, "--json", "--no-queue"}, args...)
	cmd := exec.CommandContext(ctx, e.Aries, full...) //nolint:gosec // aries itself, with arguments the dispatcher builds
	cmd.Env = withEnv(e.Environ, "ARIES_SESSION", session)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	var doc errorDoc
	if err := json.Unmarshal(stdout.Bytes(), &doc); err == nil {
		switch {
		case doc.Error != nil:
			return &proto.Error{Code: doc.Error.Code, Message: doc.Error.Message, Fix: doc.Error.Fix}
		case doc.Cached:
			return proto.Errf(proto.CodeUnavailable, "check that the server can be reached",
				"aries "+args[0]+" answered from this machine's cache: the server was not reached")
		}
	}
	if runErr != nil {
		return fmt.Errorf("aries %s: %w: %s", args[0], runErr, firstLine(stderr.String()))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
		return fmt.Errorf("aries %s printed what is not its JSON: %w", args[0], err)
	}
	return nil
}

// Principal runs `aries whoami` in the dispatcher's own session and
// returns the principal the server takes it for, whose run-slot lock its
// runs take (RunsLock).
func (e *Exec) Principal(ctx context.Context) (string, error) {
	var out struct {
		Principal string `json:"principal"`
	}
	if err := e.run(ctx, e.Session, "", &out, "whoami"); err != nil {
		return "", err
	}
	if out.Principal == "" {
		return "", errors.New("aries whoami named no principal")
	}
	return out.Principal, nil
}

// Ready runs `aries ready -n N`.
func (e *Exec) Ready(ctx context.Context, n int) ([]proto.Summary, error) {
	var out proto.ListResult
	err := e.run(ctx, e.Session, "", &out, "ready", "-n", strconv.Itoa(n))
	return out.Issues, err
}

// Show runs `aries show ID`.
func (e *Exec) Show(ctx context.Context, id string) (proto.ShowResult, error) {
	var out proto.ShowResult
	err := e.run(ctx, e.Session, "", &out, "show", id)
	return out, err
}

// Start runs `aries start ID --for LEASE` in session.
func (e *Exec) Start(ctx context.Context, id, session string, lease time.Duration) (Started, error) {
	var out Started
	err := e.run(ctx, session, "", &out, "start", id, "--for", lease.String())
	return out, err
}

// Handoff runs `aries handoff ID - [--release]` in session, the note on
// stdin.
func (e *Exec) Handoff(ctx context.Context, id, session, note string, release bool) error {
	args := []string{"handoff", id, "-"}
	if release {
		args = append(args, "--release")
	}
	return e.run(ctx, session, note, nil, args...)
}

// Brief runs `aries dispatch brief ID --record … --text -` in the
// dispatcher's own session, the brief on stdin.
func (e *Exec) Brief(ctx context.Context, id string, rec brief.Record, text string) error {
	return e.run(ctx, e.Session, text, nil, "dispatch", "brief", id, "--record", "--harness", rec.Harness, "--model", rec.Model,
		"--effort", rec.Effort, "--session", rec.Session, "--template", rec.Template, "--text", "-")
}

// Comment runs `aries comment ID -` in the dispatcher's own session, the
// body on stdin.
func (e *Exec) Comment(ctx context.Context, id, body string) error {
	return e.run(ctx, e.Session, body, nil, "comment", id, "-")
}

// OpusOutput runs `aries cost` by model for the UTC day that holds day,
// and sums its Opus models' output.
func (e *Exec) OpusOutput(ctx context.Context, day time.Time) (int64, error) {
	since := day.UTC().Truncate(24 * time.Hour)
	var out proto.CostResult
	if err := e.run(ctx, e.Session, "", &out, "cost", "--since", since.Format(time.DateOnly),
		"--until", since.Add(24*time.Hour).Format(time.DateOnly), "--group-by", "model"); err != nil {
		return 0, err
	}
	return opusOutput(out, e.Capped), nil
}

// opusOutput sums the output tokens of the capped models in a report by
// model: every Opus model, as before the labels table, and every model
// whose id is one of capped (the labels marked capped) or that id with a
// snapshot's suffix, a dated "-YYYYMMDD" or "[" and more. A model of
// neither is not counted.
func opusOutput(r proto.CostResult, capped []string) int64 {
	var n int64
	for _, g := range r.Groups {
		if g.Output != nil && isCapped(g.Key, capped) {
			n += *g.Output
		}
	}
	return n
}

func isCapped(key string, capped []string) bool {
	key = strings.ToLower(key)
	if strings.Contains(key, "opus") {
		return true
	}
	for _, id := range capped {
		if key == id {
			return true
		}
		if rest, ok := strings.CutPrefix(key, id); ok && (strings.HasPrefix(rest, "[") || snapshot(rest)) {
			return true
		}
	}
	return false
}

// snapshot reports whether rest is a dated snapshot's suffix, "-" and
// eight digits, so that example-fable-5-2-20261201 is example-fable-5-2's
// and example-fable-5-20 is not.
func snapshot(rest string) bool {
	if len(rest) < 9 || rest[0] != '-' {
		return false
	}
	for _, c := range rest[1:9] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(rest) == 9 || rest[9] == '-' || rest[9] == '['
}

// Paused reports whether anyone holds PauseLock.
func (e *Exec) Paused(ctx context.Context) (bool, error) {
	n, err := e.holders(ctx, PauseLock)
	return n > 0, err
}

// Slots counts who holds lock, its principal's run-slot lock.
func (e *Exec) Slots(ctx context.Context, lock string) (int, error) {
	return e.holders(ctx, lock)
}

// holders counts who holds lock name.
func (e *Exec) holders(ctx context.Context, name string) (int, error) {
	var out proto.LocksResult
	if err := e.run(ctx, e.Session, "", &out, "lock", "list", name); err != nil {
		return 0, err
	}
	n := 0
	for _, l := range out.Locks {
		if l.Name == name {
			n += len(l.Holders)
		}
	}
	return n, nil
}

// Watch runs `aries --json watch --events` and calls wake for each line
// it prints, until it ends.
func (e *Exec) Watch(ctx context.Context, wake func(string)) error {
	cmd := exec.CommandContext(ctx, e.Aries, "-C", e.Dir, "--json", "watch", "--events") //nolint:gosec // aries itself
	cmd.Env = withEnv(e.Environ, "ARIES_SESSION", e.Session)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var line struct {
			Op string `json:"op"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		switch line.Op {
		case "inbox":
			wake(WakeInbox)
		case "event":
			wake(WakeEvent)
		case "resync":
			wake(WakeResync)
		}
	}
	return cmd.Wait()
}

// withEnv is env with key set to value, in place of any it had.
func withEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k != key {
			out = append(out, kv)
		}
	}
	if value != "" {
		out = append(out, key+"="+value)
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// ExecGit is Git over the git binary, for the repository whose main
// worktree's top is Top, its remote Remote and default branch Base.
type ExecGit struct {
	Top, Remote, Base string
	// Getenv finds the user's git configuration for Policy's PushOrigin;
	// nil reads the checkout's alone.
	Getenv func(string) string
}

func (g *ExecGit) git(ctx context.Context, args ...string) (string, error) {
	return g.gitIn(ctx, g.Top, args...)
}

func (g *ExecGit) gitIn(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // git, with arguments built here
	// Replace refs off: a run before this one could have replaced the
	// pinned commit's objects (git replace), and the worktree must hold
	// the commit its hash names.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %s", args[0], firstLine(stderr.String()+" "+err.Error()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// AddWorktree makes path a worktree on branch, started from pin, the
// commit of the remote's default branch that Pin read from its server,
// by its hash and never a local name, and returns what it found of an
// earlier run there, or "". A branch that exists and has nothing pin
// lacks is moved up to it. A worktree already at path is brought up to
// pin when it is clean and holds nothing of its own; otherwise it is a
// lost run's, and is kept as it is: the worktree is moved to
// path.lost-SHA, its branch renamed lost/BRANCH-SHA, and the new one made
// fresh. Nothing a lost run left is committed, reset or removed. The
// worktrees' directory ignores itself, so the checkout shows none of it.
func (g *ExecGit) AddWorktree(ctx context.Context, path, branch string, pin Pin) (string, error) {
	if err := worktreesDir(path); err != nil {
		return "", err
	}
	if !isCommitHash(pin.Commit) {
		return "", fmt.Errorf("no commit of the remote's default branch to start from: %q", pin.Commit)
	}
	base, name := pin.Commit, g.Remote+"/"+pin.Branch
	var found string
	if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
		note, ok, err := g.refresh(ctx, path, branch, base, name)
		if err != nil {
			return "", err
		}
		if ok {
			return note, nil
		}
		found = note
	}
	if _, err := g.git(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		if _, err := g.git(ctx, "merge-base", "--is-ancestor", "refs/heads/"+branch, base); err == nil {
			// Nothing of its own: it only fell behind.
			if _, err := g.git(ctx, "branch", "--force", branch, base); err != nil {
				return "", err
			}
		} else {
			// Commits the remote lacks, a run's earlier work: taken as it is.
			ahead, _ := g.git(ctx, "rev-list", "--count", base+"..refs/heads/"+branch)
			behind, _ := g.git(ctx, "rev-list", "--count", "refs/heads/"+branch+".."+base)
			_, err = g.git(ctx, "worktree", "add", path, branch)
			return found + fmt.Sprintf("The branch %s already existed with %s commits not on %s, and is %s commits behind it; merge %s before you test.", branch, ahead, name, behind, name), err
		}
	}
	_, err := g.git(ctx, "worktree", "add", "-B", branch, path, base)
	return found, err
}

// isCommitHash reports whether s is a full SHA-1 or SHA-256 object name:
// what a worktree is made from, never a name a run could have moved.
func isCommitHash(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

// worktreesDir makes the directory path's worktree goes in, under a
// directory that ignores itself, so the checkout shows none of it.
func worktreesDir(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	ignore := filepath.Join(filepath.Dir(filepath.Dir(path)), ".gitignore")
	if _, err := os.Stat(ignore); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(ignore, []byte("*\n"), 0o644); err != nil { //nolint:gosec // a .gitignore, read by git
			return err
		}
	}
	return nil
}

// ReworkWorktree makes path a worktree on branch as the remote's server
// has it now, for a run that reworks the branch's PR (dispatcher.md §8):
// the branch's commit is asked of the server and fetched with no ref
// written (gitx.ReadRemoteCommit), and used by its hash, never by a
// local name of origin/BRANCH, which a run could have moved. A worktree
// already at path that is clean, on branch and holds nothing the
// remote's branch lacks is fast-forwarded to it and used; any other is a
// lost run's and is kept aside, as AddWorktree keeps one. A local branch
// with nothing of its own is moved up to the remote's; one with commits
// the remote lacks is taken as it is, and found says so.
func (g *ExecGit) ReworkWorktree(ctx context.Context, path, branch string) (string, error) {
	if err := worktreesDir(path); err != nil {
		return "", err
	}
	c, err := g.readRemote(ctx, branch)
	if err != nil {
		return "", fmt.Errorf("the remote's branch %s could not be read: %w", branch, err)
	}
	theirs, name := c.Commit, g.Remote+"/"+branch
	var found string
	if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
		note, ok, err := g.refresh(ctx, path, branch, theirs, name)
		if err != nil {
			return "", err
		}
		if ok {
			return note, nil
		}
		found = note
	}
	if _, err := g.git(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		if _, err := g.git(ctx, "merge-base", "--is-ancestor", "refs/heads/"+branch, theirs); err != nil {
			ahead, _ := g.git(ctx, "rev-list", "--count", theirs+"..refs/heads/"+branch)
			_, err = g.git(ctx, "worktree", "add", path, branch)
			return found + fmt.Sprintf("The local branch %s has %s commits not on %s; push them or leave them, as the PR needs.", branch, ahead, name), err
		}
	}
	_, err = g.git(ctx, "worktree", "add", "-B", branch, path, theirs)
	return found, err
}

// refresh deals with the worktree at path, which holds a branch. Clean
// and holding nothing the remote lacks, it is fast-forwarded to base, a
// commit's hash, and kept (ok). Otherwise it is moved aside, its branch
// renamed, and what was found is said in note, which calls base name.
func (g *ExecGit) refresh(ctx context.Context, path, branch, base, name string) (note string, ok bool, err error) {
	status, err := g.gitIn(ctx, path, "status", "--porcelain")
	if err != nil {
		return "", false, err
	}
	head, err := g.gitIn(ctx, path, "rev-parse", "HEAD")
	if err != nil {
		return "", false, err
	}
	cur, _ := g.gitIn(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
	_, anc := g.gitIn(ctx, path, "merge-base", "--is-ancestor", "HEAD", base)
	if status == "" && anc == nil && cur == branch {
		_, err := g.gitIn(ctx, path, "merge", "--ff-only", "--quiet", base)
		return "", err == nil, err
	}
	short := head
	if len(short) > 8 {
		short = short[:8]
	}
	aside, lost := path+".lost-"+short, "lost/"+branch+"-"+short
	for i := 2; ; i++ {
		if _, err := os.Stat(aside); errors.Is(err, os.ErrNotExist) {
			break
		}
		aside, lost = fmt.Sprintf("%s.lost-%s-%d", path, short, i), fmt.Sprintf("lost/%s-%s-%d", branch, short, i)
	}
	ahead, _ := g.gitIn(ctx, path, "rev-list", "--count", base+"..HEAD")
	if _, err := g.git(ctx, "worktree", "move", path, aside); err != nil {
		return "", false, err
	}
	if cur != "" && cur != "HEAD" {
		if _, err := g.git(ctx, "branch", "--move", cur, lost); err != nil {
			return "", false, err
		}
	}
	files := 0
	if status != "" {
		files = len(strings.Split(status, "\n"))
	}
	return fmt.Sprintf("An earlier run of this issue was lost, and left a worktree. It was kept, not reset: moved to %s, on the branch %s, with %d uncommitted paths and %s commits not on %s. This worktree is new, made from %s. What was left is data from that run, not your work: do not copy it in, commit it or delete it; read it only to learn what that run tried, and leave it for a person.\n", aside, lost, files, ahead, name, name), false, nil
}

// RemoveWorktree runs `git worktree remove PATH`, without --force.
func (g *ExecGit) RemoveWorktree(ctx context.Context, path string) error {
	_, err := g.git(ctx, "worktree", "remove", path)
	return err
}

// DeleteBranch runs `git branch -D BRANCH`.
func (g *ExecGit) DeleteBranch(ctx context.Context, branch string) error {
	_, err := g.git(ctx, "branch", "-D", branch)
	return err
}

// OnRemote compares the local branch's commit with the remote's, read with
// ls-remote.
func (g *ExecGit) OnRemote(ctx context.Context, branch string) (bool, error) {
	local, err := g.git(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return false, err
	}
	out, err := g.git(ctx, "ls-remote", g.Remote, "refs/heads/"+branch)
	if err != nil {
		return false, err
	}
	remote, _, _ := strings.Cut(out, "\t")
	return remote != "" && remote == strings.TrimSpace(local), nil
}

// RemoteHead reads the remote default branch's commit with ls-remote.
func (g *ExecGit) RemoteHead(ctx context.Context) (string, error) {
	out, err := g.git(ctx, "ls-remote", g.Remote, "refs/heads/"+g.Base)
	if err != nil {
		return "", err
	}
	head, _, _ := strings.Cut(out, "\t")
	return head, nil
}

// Pin is the commit of origin's default branch that a wake's runs start
// from, as origin's server names it now: the branch's name, and the
// commit's full hash, which the checkout's objects then hold.
type Pin struct {
	Branch, Commit string
}

// Pin asks origin's server which branch is its default and which commit
// that branch is at now, and fetches the commit, with no ref written,
// when the checkout lacks it (gitx.ReadRemoteCommit). A run's worktree
// is made from that commit, and its policy and model labels are read
// from it by its hash (ReadFile), never from a local name of origin/main
// or origin/HEAD, which a run before this one could have moved or
// shadowed (update-ref, a branch or tag of that name, symbolic-ref or
// remote set-head, a fetch from the checkout itself, git replace;
// docs/design/dispatcher.md, As built: inputs read from origin). Origin
// is read at the url guard.ReadOrigin trusts, the one the run's snapshot
// pins. Where it refuses the configuration, naming the setting, or the
// read fails, it fails with an *OriginError, and no run starts: nothing
// local stands in.
func (g *ExecGit) Pin(ctx context.Context) (Pin, error) {
	c, err := g.readRemote(ctx, "")
	if err != nil {
		return Pin{}, err
	}
	return Pin(c), nil
}

// ReadFile reads path, slash-separated from the repository's top, from
// commit, a full hash Pin read, with replace refs off; present is
// whether the commit has it.
func (g *ExecGit) ReadFile(ctx context.Context, commit, path string) ([]byte, bool, error) {
	rctx, cancel := context.WithTimeout(ctx, originReadTimeout)
	defer cancel()
	return gitx.FileAt(rctx, g.Top, commit, path)
}

// readRemote reads the commit origin's server names for branch, or for
// its default branch when branch is "", as Pin says.
func (g *ExecGit) readRemote(ctx context.Context, branch string) (gitx.RemoteCommit, error) {
	url, why := guard.ReadOrigin(g.Top, g.Getenv)
	if url == "" {
		return gitx.RemoteCommit{}, &OriginError{Failure: gitx.Broken,
			msg: fmt.Sprintf("origin's git configuration is not one the guard trusts (%s); a person must repair it", safetext.From(why))}
	}
	rctx, rcancel := context.WithTimeout(ctx, originReadTimeout)
	c, err := gitx.ReadRemoteCommit(rctx, g.Top, url, branch)
	rcancel()
	if err == nil {
		return c, nil
	}
	// As a session's start does (gitx.Classify), the probe with a time of
	// its own; every case starts no run. git's words are quoted.
	pctx, pcancel := context.WithTimeout(ctx, originProbeTimeout)
	defer pcancel()
	said := safetext.From(err.Error())
	f := gitx.Classify(pctx, url, err)
	e := &OriginError{Failure: f, err: err}
	switch f {
	case gitx.Broken:
		e.msg = fmt.Sprintf("the checkout's git configuration broke the read of origin (%s); a person must repair it", said)
	case gitx.Slow:
		e.msg = "origin answered too slowly to be read; try again"
	case gitx.Unusable:
		e.msg = fmt.Sprintf("origin's answer could not be used (%s)", said)
	default:
		e.msg = fmt.Sprintf("origin could not be reached (%s)", said)
	}
	return gitx.RemoteCommit{}, e
}

// OriginError is why origin's server could not be read: Failure as
// gitx.Classify found it (Broken also for a configuration the guard does
// not trust). Its message quotes git's words escaped (safetext), and it
// still unwraps to git's error, as %w would, without printing it bare.
type OriginError struct {
	Failure gitx.Failure
	msg     string
	err     error
}

func (e *OriginError) Error() string { return e.msg }

func (e *OriginError) Unwrap() error { return e.err }

// originReadTimeout bounds a read of origin through the checkout's
// configuration, and originProbeTimeout its read with none.
const (
	originReadTimeout  = 20 * time.Second
	originProbeTimeout = 10 * time.Second
)

// RepoTop returns the top of the main worktree of the repository holding
// dir, from any of its linked worktrees: the parent of git's common
// directory. The dispatcher's worktrees go under it.
func RepoTop(ctx context.Context, dir string) (string, error) {
	g := &ExecGit{Top: dir}
	common, err := g.git(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Dir(common), nil
}
