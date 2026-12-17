package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scp's and sftp's -S name the program they run for the connection, and
// sftp's -D (and scp's, undocumented) a server they run in place of
// one: a program the guard never reads, run through an allowed scp or
// sftp. Each is denied built in, whatever its value and the policy say
// (ar-7uih6vrf).
func TestDecideSSHProgram(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, top := filepath.Join(base, "alice"), filepath.Join(base, "repo")
	for _, d := range []string{filepath.Join(home, ".ssh"), filepath.Join(top, ".git")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	getenv := func(k string) string {
		return map[string]string{"HOME": home, "GOTOOLCHAIN": "local", "GOFLAGS": "-mod=readonly"}[k]
	}
	const why = "a program it runs"
	_, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, tc := range []struct {
			cmd       string
			deny      bool
			uncertain bool
		}{
			// The issue's.
			{`scp -S /tmp/evil a b:c`, true, false},
			{`sftp -S /tmp/evil host`, true, false},
			{`sftp -D /tmp/evil`, true, false},
			// Every form of the option, after others and among them.
			{`scp -S/tmp/evil a b:c`, true, false},
			{`scp -3qS /tmp/evil a b:c`, true, false},
			{`scp -P 22 -S x a b:c`, true, false},
			{`scp a b:c -S x`, true, false},
			{`sftp -S/tmp/evil host`, true, false},
			{`sftp -qD/tmp/evil`, true, false},
			{`sftp -D '/tmp/evil -e' host`, true, false},
			{`sftp -b - -D /tmp/evil`, true, false},
			// scp's -D, undocumented, runs a server as sftp's does.
			{`scp -D /tmp/evil a b:c`, true, false},
			// Any value: ssh is what scp and sftp run without one.
			{`scp -S ssh a b:c`, true, false},
			{`scp -S /usr/bin/ssh a b:c`, true, false},
			{`sftp -S ssh host`, true, false},
			{`sftp -D /usr/lib/openssh/sftp-server`, true, false},
			// Through a wrapper, a path or a shell.
			{`env scp -S x a b:c`, true, false},
			{`timeout 5 sftp -S x host`, true, false},
			{`/usr/bin/scp -S x a b:c`, true, false},
			{`sh -c "sftp -D x"`, true, false},
			// A value not known before it runs.
			{`scp -S "$P" a b:c`, true, true},
			{`scp -S"$P" a b:c`, true, true},
			{`sftp -S $(command -v ssh) host`, true, true},
			{`sftp -D"$X"`, true, true},
			// xargs appends words that are read as options until the
			// first operand.
			{`echo -S /tmp/evil a b:c | xargs scp`, true, true},
			{`echo -D /tmp/evil | xargs sftp`, true, true},
			{`echo /tmp/evil a b:c | xargs scp -S`, true, true},
			{`echo /tmp/evil | xargs sftp -q -D`, true, true},
			{`echo -S x a b:c | xargs -0 scp -3`, true, true},
			// What runs no program of the command's.
			{`scp a b:c`, false, false},
			{`scp -P 22 -i "$KEY" a b:c`, false, false},
			{`scp -3 a b:c d:e`, false, false},
			{`sftp host`, false, false},
			{`sftp -s /usr/lib/openssh/sftp-server host`, false, false},
			{`sftp -b /tmp/batch host`, false, false},
			{`scp -- -S x host:b`, false, false},
			{`ssh -S /tmp/ctl host`, false, false},
			{`ssh -D 1080 host`, false, false},
			{`ssh host scp -S x a b:c`, false, false},
			{`echo scp -S x`, false, false},
			{`echo b:c | xargs scp a`, false, false},
			{`echo host | xargs sftp --`, false, false},
		} {
			c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
			v := p.Decide(c, Headless)
			denied := v.Answer == Deny && strings.Contains(v.Reason, why)
			if denied != tc.deny {
				t.Errorf("%s: %q: %s (%s): %s; want denied: %v", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason, tc.deny)
				continue
			}
			if !tc.deny {
				continue
			}
			if v.Rule != "builtin" {
				t.Errorf("%s: %q: %s: %s; want the built-in rule", p.Source, tc.cmd, v.Rule, v.Reason)
			}
			if got := strings.Contains(v.Reason, "cannot be ruled out"); got != tc.uncertain {
				t.Errorf("%s: %q: %s; want uncertain: %v", p.Source, tc.cmd, v.Reason, tc.uncertain)
			}
		}
	}
}
