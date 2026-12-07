package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// standInAries is a stand-in for `aries lock run NAME [--capacity N]
// [--wait] [--for D] -- CMD...`: it records the call, keeps the lock as
// one directory per slot under slots/, refuses with "busy" when the lock
// is full and --wait is not given, waits when it is, and releases its
// slot when the command ends or it is interrupted or terminated.
const standInAries = `#!/bin/sh
root=$(dirname "$0")/..
echo "aries $*" >>"$root/calls"
[ "$1 $2" = "lock run" ] || { echo "stand-in: unexpected $*" >&2; exit 2; }
name=$3
shift 3
cap=1 wait=0
while [ $# -gt 0 ] && [ "$1" != -- ]; do
	case $1 in
	--capacity) cap=$2; shift ;;
	--for) shift ;;
	--wait) wait=1 ;;
	esac
	shift
done
shift
mkdir -p "$root/slots"
slot=
while [ -z "$slot" ]; do
	i=1
	while [ "$i" -le "$cap" ]; do
		if mkdir "$root/slots/$i" 2>/dev/null; then slot=$i; break; fi
		i=$((i + 1))
	done
	[ -n "$slot" ] && break
	[ "$wait" = 1 ] || { echo "aries: $name is busy" >&2; exit 1; }
	sleep 0.1
done
release() { rmdir "$root/slots/$slot"; }
"$@" &
child=$!
# As aries lock run does: ask the command to stop, kill it if it does not.
trap 'kill -TERM "$child" 2>/dev/null; (sleep 1; kill -KILL "$child" 2>/dev/null) & wait "$child" 2>/dev/null; release; exit 130' INT TERM
wait "$child"
rc=$?
release
exit "$rc"
`

// lockTree is a gate tree with the stand-in aries, and a stand-in
// hostname that prints the file hostname: build-1 unless a test writes
// another, so that what the lock is named does not depend on the machine
// the test runs on.
func lockTree(t *testing.T) gateTree {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("scripts/gate.sh is for a POSIX shell")
	}
	g := newGateTree(t)
	g.write(t, "fakebin/aries", standInAries)
	g.write(t, "fakebin/hostname", "#!/bin/sh\n"+`cat "$(dirname "$0")/../hostname"`+"\n")
	g.write(t, "hostname", "build-1\n")
	// The machine's ids are the files the stand-in tree names, absent until
	// a test writes one, so that the lock's name does not depend on the
	// machine the test runs on either.
	g.env = []string{"ARIES_GATE_BOOT_ID_FILE=" + filepath.Join(g.root, "boot_id"), "ARIES_GATE_MACHINE_ID_FILE=" + filepath.Join(g.root, "machine_id")}
	return g
}

// lockName runs the gate with --pgtest-lock and returns the name the lock
// was taken under, without the "pgtest/", with the output of the run.
func (g gateTree) lockName(t *testing.T) (name, out string) {
	t.Helper()
	out, status, calls := g.run(t, "--quick", "--pgtest-lock")
	if status != 0 {
		t.Fatalf("exited %d:\n%s", status, out)
	}
	for _, c := range calls {
		if rest, ok := strings.CutPrefix(c, "aries lock run pgtest/"); ok {
			name, _, _ = strings.Cut(rest, " ")
			return name, out
		}
	}
	t.Fatalf("no lock was taken: %v", calls)
	return "", out
}

// slotsHeld returns how many slots of the stand-in's lock are held.
func (g gateTree) slotsHeld(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(g.root, "slots"))
	if err != nil {
		return 0
	}
	return len(ents)
}

func (g gateTree) started(t *testing.T) int {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(g.root, "started.*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(m)
}

// start runs gate.sh without waiting for it.
func (g gateTree) start(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sh", append([]string{filepath.Join(g.root, "scripts", "gate.sh")}, args...)...) //nolint:gosec // the repository's script, copied by the test
	cmd.Env = append([]string{
		"PATH=" + g.bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + g.root, "TMPDIR=" + t.TempDir(),
	}, g.env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestGatePgtestLock(t *testing.T) {
	t.Parallel()
	const lock = "aries lock run pgtest/build-1 --capacity 2 --wait -- sh -c "
	const quickTest = "ARIES_REQUIRE_POSTGRES=1 scripts/leftovers.sh go test ./..."
	for _, tc := range []struct {
		name  string
		args  []string
		env   []string
		calls []string
	}{
		{name: "the flag locks the test step", args: []string{"--quick", "--pgtest-lock"},
			calls: []string{"gofmt -l .", "go vet ./...", "golangci-lint run ./...", "git ls-files -co --exclude-standard -z *.sh", "shellcheck install.sh",
				lock + quickTest, "go test ./..."}},
		{name: "the variable locks it too", args: []string{"--quick"}, env: []string{"ARIES_GATE_PGTEST_LOCK=1"},
			calls: []string{"gofmt -l .", "go vet ./...", "golangci-lint run ./...", "git ls-files -co --exclude-standard -z *.sh", "shellcheck install.sh",
				lock + quickTest, "go test ./..."}},
		{name: "without it nothing changes", args: []string{"--quick"},
			calls: []string{"gofmt -l .", "go vet ./...", "golangci-lint run ./...", "git ls-files -co --exclude-standard -z *.sh", "shellcheck install.sh", "go test ./..."}},
		{name: "a variable that is not 1 does not lock", args: []string{"--quick"}, env: []string{"ARIES_GATE_PGTEST_LOCK=0"},
			calls: []string{"gofmt -l .", "go vet ./...", "golangci-lint run ./...", "git ls-files -co --exclude-standard -z *.sh", "shellcheck install.sh", "go test ./..."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := lockTree(t)
			g.env = append(g.env, tc.env...)
			out, status, calls := g.run(t, tc.args...)
			if status != 0 {
				t.Errorf("exited %d:\n%s", status, out)
			}
			if !slices.Equal(calls, tc.calls) {
				t.Errorf("ran\n  %s\nwant\n  %s", strings.Join(calls, "\n  "), strings.Join(tc.calls, "\n  "))
			}
			if n := g.slotsHeld(t); n != 0 {
				t.Errorf("%d slots still held", n)
			}
		})
	}

	t.Run("both whole-suite steps of the gate are locked", func(t *testing.T) {
		t.Parallel()
		g := lockTree(t)
		_, status, calls := g.run(t, "--pgtest-lock")
		if status != 0 {
			t.Fatalf("exited %d", status)
		}
		var locked []string
		for _, c := range calls {
			if strings.HasPrefix(c, "aries ") {
				locked = append(locked, c)
			}
		}
		want := []string{
			lock + "ARIES_REQUIRE_POSTGRES=1 scripts/leftovers.sh go test -race -shuffle=on ./...",
			lock + "ARIES_REQUIRE_POSTGRES=1 ARIES_E2E_TRANSPORT=https scripts/leftovers.sh go test -race -shuffle=on ./internal/e2e/",
		}
		if !slices.Equal(locked, want) {
			t.Errorf("locked\n  %s\nwant\n  %s", strings.Join(locked, "\n  "), strings.Join(want, "\n  "))
		}
	})

	t.Run("a failing test releases the lock and fails the gate", func(t *testing.T) {
		t.Parallel()
		g := lockTree(t)
		g.write(t, "fail", "go test")
		out, status, _ := g.run(t, "--quick", "--pgtest-lock")
		if status != 1 || !strings.Contains(out, "it broke") {
			t.Errorf("exited %d, want 1 with the test's output:\n%s", status, out)
		}
		if n := g.slotsHeld(t); n != 0 {
			t.Errorf("%d slots still held after the failure", n)
		}
	})

	t.Run("a full lock is waited for, not failed", func(t *testing.T) {
		t.Parallel()
		g := lockTree(t)
		g.write(t, "block", "")
		var runs []*exec.Cmd
		for range 3 {
			runs = append(runs, g.start(t, "--quick", "--pgtest-lock"))
		}
		waitFor(t, "two runs to hold the lock", func() bool { return g.started(t) == 2 })
		time.Sleep(time.Second) // the third has had its chance
		if n, held := g.started(t), g.slotsHeld(t); n != 2 || held != 2 {
			t.Errorf("%d test runs started and %d slots held while two hold the lock, want 2 and 2", n, held)
		}
		if err := os.Remove(filepath.Join(g.root, "block")); err != nil {
			t.Fatal(err)
		}
		for i, c := range runs {
			if err := c.Wait(); err != nil {
				t.Errorf("run %d: %v", i, err)
			}
		}
		if n := g.slotsHeld(t); n != 0 {
			t.Errorf("%d slots still held at the end", n)
		}
	})

	t.Run("an interrupted gate releases the lock", func(t *testing.T) {
		t.Parallel()
		g := lockTree(t)
		g.write(t, "block", "")
		c := g.start(t, "--quick", "--pgtest-lock")
		waitFor(t, "the run to hold the lock", func() bool { return g.started(t) == 1 && g.slotsHeld(t) == 1 })
		if err := c.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if err := c.Wait(); err == nil {
			t.Error("the terminated gate exited 0")
		}
		if n := g.slotsHeld(t); n != 0 {
			t.Errorf("%d slots still held after the interrupt", n)
		}
		_ = os.Remove(filepath.Join(g.root, "block"))
	})

	// A lock's name is a lowercase letter or digit, then lowercase
	// letters, digits and . _ / -, at most 59 in all (store.ValidLockName),
	// and a machine's name is often none of that: a Mac's is mixed case.
	for _, tc := range []struct{ name, host, lock string }{
		{"a mixed-case name is lowercased", "Alices-MacBook-Pro.local", "pgtest/alices-macbook-pro.local"},
		{"characters a lock name may not have become -", "Bob's Mac mini_2", "pgtest/bob-s-mac-mini_2"},
		{"bytes outside ASCII become -", "café", "pgtest/caf--"}, // é is two bytes in UTF-8
		{"a long name is cut to fit", strings.Repeat("a", 60), "pgtest/" + strings.Repeat("a", 52)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := lockTree(t)
			g.write(t, "hostname", tc.host+"\n")
			out, status, calls := g.run(t, "--quick", "--pgtest-lock")
			if status != 0 {
				t.Errorf("exited %d:\n%s", status, out)
			}
			want := "aries lock run " + tc.lock + " --capacity 2 --wait -- sh -c "
			if !slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, want) }) {
				t.Errorf("ran\n  %s\nwant a call starting %q", strings.Join(calls, "\n  "), want)
			}
			if len(tc.lock) > 59 {
				t.Fatalf("the case's lock %q is longer than a lock's name may be", tc.lock)
			}
		})
	}

	// Cloud containers all report the hostname vm, and each has a kernel and
	// System V shared memory of its own: the lock is named for the kernel,
	// by its boot id, or else the machine id, hashed, and the name has the
	// hostname only to be read by.
	const bootA = "0f3c1c6e-5b0a-4d1e-9a52-1d2b7a6c9e01"
	const bootB = "7d9e2b44-8c1f-4a63-b0d7-93e5a1f4c2aa"
	const machA = "5c8a1f0e3b2d4c6a9e7f1b0d2a3c4e5f"
	const machB = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	withIDs := func(t *testing.T, host, boot, machine string) gateTree {
		t.Helper()
		g := lockTree(t)
		g.write(t, "hostname", host+"\n")
		if boot != "" {
			g.write(t, "boot_id", boot+"\n")
		}
		if machine != "" {
			g.write(t, "machine_id", machine+"\n")
		}
		return g
	}
	hashed := regexp.MustCompile(`^[a-z0-9._-]+-[0-9a-f]{12}$`)

	t.Run("containers named alike get locks of their own by boot id", func(t *testing.T) {
		t.Parallel()
		a, _ := withIDs(t, "vm", bootA, machA).lockName(t)
		b, _ := withIDs(t, "vm", bootB, machA).lockName(t) // the same image, so the same machine id
		again, _ := withIDs(t, "vm", bootA, machA).lockName(t)
		if !hashed.MatchString(a) || !strings.HasPrefix(a, "vm-") {
			t.Errorf("lock name %q, want vm- and 12 hex digits", a)
		}
		if a == b {
			t.Errorf("two boots share the lock %q", a)
		}
		if a != again {
			t.Errorf("one machine's lock changed between runs: %q then %q", a, again)
		}
	})

	t.Run("the boot id decides, not the machine id", func(t *testing.T) {
		t.Parallel()
		a, _ := withIDs(t, "vm", bootA, machA).lockName(t)
		b, _ := withIDs(t, "vm", bootA, machB).lockName(t)
		if a != b {
			t.Errorf("the machine id changed the lock of one boot: %q, %q", a, b)
		}
	})

	t.Run("the machine id is next", func(t *testing.T) {
		t.Parallel()
		a, _ := withIDs(t, "vm", "", machA).lockName(t)
		b, _ := withIDs(t, "vm", "", machB).lockName(t)
		again, _ := withIDs(t, "vm", "", machA).lockName(t)
		withBoot, _ := withIDs(t, "vm", bootA, machA).lockName(t)
		if !hashed.MatchString(a) || a == b || a != again || a == withBoot {
			t.Errorf("machine-id locks %q, %q, %q, and with a boot id %q, want 12 hex digits, two that differ, one that repeats, and one other than the boot id's", a, b, again, withBoot)
		}
	})

	t.Run("a blank boot id is no id", func(t *testing.T) {
		t.Parallel()
		blank, _ := withIDs(t, "vm", " \t", machA).lockName(t)
		none, _ := withIDs(t, "vm", "", machA).lockName(t)
		if blank != none {
			t.Errorf("a blank boot id gave %q, want the machine id's %q", blank, none)
		}
	})

	t.Run("with neither it is the hostname, as it was", func(t *testing.T) {
		t.Parallel()
		if name, _ := withIDs(t, "Build-1", "", "").lockName(t); name != "build-1" {
			t.Errorf("lock %q, want build-1", name)
		}
	})

	t.Run("an id is never printed or passed on", func(t *testing.T) {
		t.Parallel()
		g := withIDs(t, "vm", bootA, machA)
		g.write(t, "fail", "go test") // the output of a failure is the most that is kept
		out, _, _ := g.run(t, "--quick", "--pgtest-lock")
		calls, err := os.ReadFile(filepath.Join(g.root, "calls")) //nolint:gosec // test temp dir
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{bootA, machA, strings.ReplaceAll(bootA, "-", "")} {
			if strings.Contains(out, id) || strings.Contains(string(calls), id) {
				t.Errorf("the id %q is in the output or the calls:\n%s\n%s", id, out, calls)
			}
		}
	})

	t.Run("a hash tool that fails gives another, and a name that is still valid", func(t *testing.T) {
		t.Parallel()
		g := withIDs(t, "vm", bootA, "")
		g.write(t, "fakebin/sha256sum", "#!/bin/sh\nexit 1\n")
		name, _ := g.lockName(t)
		if !regexp.MustCompile(`^vm-[0-9a-f]+$`).MatchString(name) && !regexp.MustCompile(`^vm-[0-9]+$`).MatchString(name) {
			t.Errorf("lock %q, want vm- and digits", name)
		}
		if len("pgtest/"+name) > 59 {
			t.Errorf("lock pgtest/%s is longer than a lock's name may be", name)
		}
	})

	t.Run("a long hostname leaves room for the hash", func(t *testing.T) {
		t.Parallel()
		name, _ := withIDs(t, strings.Repeat("a", 80), bootA, "").lockName(t)
		if len("pgtest/"+name) > 59 || !hashed.MatchString(name) {
			t.Errorf("lock pgtest/%s, want at most 59 characters ending in the hash", name)
		}
	})

	t.Run("an id without a hostname is enough", func(t *testing.T) {
		t.Parallel()
		name, _ := withIDs(t, "", bootA, "").lockName(t)
		if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(name) {
			t.Errorf("lock %q, want 12 hex digits", name)
		}
	})

	t.Run("a machine with no name", func(t *testing.T) {
		t.Parallel()
		g := lockTree(t)
		g.write(t, "hostname", "")
		out, status, _ := g.run(t, "--quick", "--pgtest-lock")
		if status != 2 || !strings.Contains(out, "cannot read this machine's name") || !strings.Contains(out, "fix: ") {
			t.Errorf("exited %d, want 2 saying the name could not be read:\n%s", status, out)
		}
	})

	t.Run("asked for without aries on PATH", func(t *testing.T) {
		t.Parallel()
		g := newGateTree(t)                                  // no stand-in
		g.env = []string{"PATH=" + g.bin + ":/usr/bin:/bin"} // the system's tools and no aries
		out, status, _ := g.run(t, "--quick", "--pgtest-lock")
		if status != 2 || !strings.Contains(out, "aries is not installed") || !strings.Contains(out, "fix: ") {
			t.Errorf("exited %d, want 2 naming aries:\n%s", status, out)
		}
	})
}
