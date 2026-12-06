package dispatch

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/store"
)

// maxLockName is the store's, held here so that dispatch links nothing of
// the store.
func TestMaxLockNameIsTheStores(t *testing.T) {
	t.Parallel()
	if maxLockName != store.MaxLockName {
		t.Errorf("maxLockName = %d, the store's MaxLockName is %d", maxLockName, store.MaxLockName)
	}
}

func TestRunsLock(t *testing.T) {
	t.Parallel()
	longest := "a" + strings.Repeat("z", 63) // the longest principal the store takes: 64 bytes
	fits := "a" + strings.Repeat("b", maxLockName-len(RunsLockPrefix)-1)
	tests := []struct {
		name, principal, want string
		ok                    bool
	}{
		{"short", "alice", "dispatch/runs/alice", true},
		{"dots, dashes and digits", "bob-cloud.worker_2", "dispatch/runs/bob-cloud.worker_2", true},
		{"exactly fits", fits, RunsLockPrefix + fits, true},
		{"one too long", fits + "c", RunsLockPrefix + (fits + "c")[:36] + "/" + shortHash(fits+"c"), true},
		{"longest principal", longest, RunsLockPrefix + longest[:36] + "/" + shortHash(longest), true},
		{"empty", "", "", false},
		{"upper case", "Alice", "", false},
		{"slash", "alice/bob", "", false},
		{"leading digit", "1alice", "", false},
		{"too long for a principal", longest + "z", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if store.PrincipalPattern.MatchString(tt.principal) != tt.ok {
				t.Fatalf("the store's PrincipalPattern takes %q: %v, the case says %v", tt.principal, !tt.ok, tt.ok)
			}
			got, err := RunsLock(tt.principal)
			if (err == nil) != tt.ok {
				t.Fatalf("RunsLock(%q) error = %v, want ok %v", tt.principal, err, tt.ok)
			}
			if !tt.ok {
				return
			}
			if got != tt.want {
				t.Errorf("RunsLock(%q) = %q, want %q", tt.principal, got, tt.want)
			}
			if len(got) > maxLockName || !store.ValidLockName(got) {
				t.Errorf("RunsLock(%q) = %q (%d bytes): not a lock name the store takes", tt.principal, got, len(got))
			}
		})
	}
}

// Two long principals that share their first 36 bytes still get
// locks of their own.
func TestRunsLockLongPrincipalsDiffer(t *testing.T) {
	t.Parallel()
	stem := "a" + strings.Repeat("x", 50)
	a, errA := RunsLock(stem + "-one")
	b, errB := RunsLock(stem + "-two")
	if errA != nil || errB != nil {
		t.Fatalf("RunsLock: %v, %v", errA, errB)
	}
	if a == b {
		t.Errorf("RunsLock gave two principals one lock, %q", a)
	}
}

// A shortened name is no principal's own: a principal named as the
// shortened part would be, 36 bytes, a dash and the hash, is short
// enough to keep its name whole, and so gets another lock.
func TestRunsLockShortenedIsNoPrincipals(t *testing.T) {
	t.Parallel()
	long := "a" + strings.Repeat("y", 60)
	short, err := RunsLock(long)
	if err != nil {
		t.Fatal(err)
	}
	lookalike := long[:36] + "-" + shortHash(long)
	other, err := RunsLock(lookalike)
	if err != nil {
		t.Fatal(err)
	}
	if short == other {
		t.Errorf("RunsLock(%q) and RunsLock(%q) are both %q", long, lookalike, short)
	}
	if !strings.Contains(strings.TrimPrefix(short, RunsLockPrefix), "/") {
		t.Errorf("RunsLock(%q) = %q: its hash is not set apart by a slash", long, short)
	}
}
