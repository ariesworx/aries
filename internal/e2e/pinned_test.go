package e2e

import (
	"strings"
	"testing"
)

// A test that runs once, in the gate's run over SSH, may only make worlds
// that pin their transport: one that did not would lose its run over
// HTTPS.
func TestPinnedWorld(t *testing.T) {
	t.Parallel()
	once := "TestPinnedWorldOnce" // no test of the package has this name
	runsOnce.Store(once, true)
	tests := []struct {
		name string // the test's name
		o    daemonOpts
		ok   bool
	}{
		{name: "TestPinnedWorldOther", ok: true},
		{name: "TestPinnedWorldOther", o: daemonOpts{ssh: true}, ok: true},
		{name: once, o: daemonOpts{ssh: true}, ok: true},
		{name: once, o: daemonOpts{https: true, many: true}, ok: true},
		{name: once + "/a_subtest", o: daemonOpts{https: true}, ok: true},
		{name: once},
		{name: once, o: daemonOpts{many: true, keys: true}},
		{name: once + "/a_subtest"},
	}
	for _, tc := range tests {
		err := pinnedWorld(tc.name, tc.o)
		if (err == nil) != tc.ok {
			t.Errorf("pinnedWorld(%q, ssh=%t https=%t) = %v, want ok %t", tc.name, tc.o.ssh, tc.o.https, err, tc.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "pinnedOnce") {
			t.Errorf("pinnedWorld(%q): %v does not name pinnedOnce", tc.name, err)
		}
	}
}

// pinnedOnce is called first, from a top-level test: one that has
// already made a world that does not pin its transport, or a subtest,
// is refused, so that no test's run over HTTPS is dropped by the order
// of its calls.
func TestMarkOnce(t *testing.T) {
	t.Parallel()
	late := "TestMarkOnceLate" // no test of the package has these names
	if err := pinnedWorld(late, daemonOpts{}); err != nil {
		t.Fatalf("pinnedWorld(%q) before pinnedOnce = %v", late, err)
	}
	tests := []struct {
		name string
		ok   bool
	}{
		{name: "TestMarkOnceFirst", ok: true},
		{name: late},
		{name: "TestMarkOnceFirst/a_subtest"},
	}
	for _, tc := range tests {
		err := markOnce(tc.name)
		if (err == nil) != tc.ok {
			t.Errorf("markOnce(%q) = %v, want ok %t", tc.name, err, tc.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "pinnedOnce") {
			t.Errorf("markOnce(%q): %v does not name pinnedOnce", tc.name, err)
		}
	}
}
