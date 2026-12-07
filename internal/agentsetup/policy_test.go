package agentsetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The guard without a policy file applies its built-in denies alone and
// decides nothing of a command it cannot read (docs/design/guard.md §14),
// so setup tells the person, with the fix, and reports it as a finding
// that is not a failure. A file that is there says nothing; one that
// cannot be read is its own state, not an absent one.
func TestGuardPolicyState(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, root string)
		want  PolicyState
		err   bool
	}{
		{name: "present", setup: func(t *testing.T, root string) {
			t.Helper()
			if err := os.Mkdir(filepath.Join(root, ".aries"), 0o755); err != nil { //nolint:gosec // a test's own directory
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".aries", "guard.yaml"), []byte("version: 1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, want: PolicyPresent},
		{name: "present and empty", setup: func(t *testing.T, root string) {
			t.Helper()
			if err := os.Mkdir(filepath.Join(root, ".aries"), 0o755); err != nil { //nolint:gosec // a test's own directory
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".aries", "guard.yaml"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}, want: PolicyPresent},
		{name: "absent", setup: func(*testing.T, string) {}, want: PolicyAbsent},
		{name: "absent with .aries", setup: func(t *testing.T, root string) {
			t.Helper()
			if err := os.Mkdir(filepath.Join(root, ".aries"), 0o755); err != nil { //nolint:gosec // a test's own directory
				t.Fatal(err)
			}
		}, want: PolicyAbsent},
		{name: "unreadable", setup: func(t *testing.T, root string) {
			t.Helper()
			// A directory is unreadable as a file, whoever runs the test.
			if err := os.MkdirAll(filepath.Join(root, ".aries", "guard.yaml"), 0o755); err != nil { //nolint:gosec // a test's own directory
				t.Fatal(err)
			}
		}, want: PolicyUnreadable, err: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			tc.setup(t, root)
			got, err := GuardPolicyState(root)
			if got != tc.want || (err != nil) != tc.err {
				t.Errorf("GuardPolicyState = %v, %v; want %v, error %v", got, err, tc.want, tc.err)
			}
		})
	}
}

// Only an absent file is a finding: it names what the guard then does and
// does not, and a fix that says how to start one.
func TestPolicyFinding(t *testing.T) {
	t.Parallel()
	for _, s := range []PolicyState{PolicyPresent, PolicyUnreadable} {
		if msg, fix, ok := s.Finding(); ok || msg != "" || fix != "" {
			t.Errorf("%v.Finding() = %q, %q, %v; want none", s, msg, fix, ok)
		}
	}
	msg, fix, ok := PolicyAbsent.Finding()
	if !ok {
		t.Fatal("PolicyAbsent.Finding() found nothing")
	}
	for _, want := range []string{".aries/guard.yaml", "built-in", "cannot read"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	for _, want := range []string{".aries/guard.yaml", "docs/design/guard.md", "aries guard --check", "default branch"} {
		if !strings.Contains(fix, want) {
			t.Errorf("fix %q lacks %q", fix, want)
		}
	}
	if strings.ContainsAny(msg+fix, "\n\x00") {
		t.Errorf("finding spans lines: %q %q", msg, fix)
	}
}
