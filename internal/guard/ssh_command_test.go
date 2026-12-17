package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ssh runs the value of ProxyCommand, LocalCommand, KnownHostsCommand
// and a Match's exec through the user's shell, which the guard never
// reads: each is denied built in, whatever the policy says, for ssh, scp
// and sftp in every -o form (ar-2f3xnlr5). So are a word not known where
// ssh reads options, which may be one, and -F, a configuration that may
// run one. Match is denied defensively: ssh refuses it with -o.
func TestDecideSSHCommands(t *testing.T) {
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
	const why = "a command ssh runs"
	_, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, tc := range []struct {
			cmd       string
			deny      bool
			uncertain bool
		}{
			// The issue's three.
			{`ssh -o ProxyCommand='cp /tmp/x /home/alice/.ssh/config' host`, true, false},
			{`ssh -o ProxyCommand='git push --force origin main' x`, true, false},
			{`ssh -o ProxyCommand='gh pr merge 1' x`, true, false},
			// Every -o form, any case.
			{`ssh -oProxyCommand='nc %h %p' host`, true, false},
			{`ssh -o 'ProxyCommand nc %h %p' host`, true, false},
			{`ssh -o "proxycommand=nc %h %p" host`, true, false},
			{`ssh -o ' PROXYCOMMAND = nc %h %p' host`, true, false},
			{`ssh -o ProxyCommand 'nc %h %p' host`, true, false},
			{`ssh -o ProxyCommand=none host`, true, false},
			{`ssh -vo ProxyCommand=x host`, true, false},
			{`ssh -vAoProxyCommand=x host`, true, false},
			{`ssh host -o ProxyCommand=x`, true, false},
			{`ssh -o LocalCommand=id -o PermitLocalCommand=yes host`, true, false},
			{`ssh -o 'localcommand id' host`, true, false},
			{`ssh -o KnownHostsCommand=/tmp/x host`, true, false},
			{`ssh -oKnownHostsCommand='/tmp/x %H' host`, true, false},
			// ssh removes double quotes from a keyword.
			{`ssh -o 'Proxy"Command"=touch /tmp/p' host`, true, false},
			{`ssh -o '"ProxyCommand" touch /tmp/p' host`, true, false},
			{`ssh -o "\"ProxyCommand\"=x" host`, true, false},
			{`sftp -o 'Local"Command" x' host`, true, false},
			{`scp -o 'KnownHosts"Command"=x' a b:c`, true, false},
			// An unknown word where ssh reads options may be one: before
			// the destination and as the first word after it, and for
			// scp and sftp anywhere.
			{`X='-oProxyCommand=x'; ssh "$X" host`, true, true},
			{`ssh host "$X"`, true, true},
			{`ssh $OPTS host`, true, true},
			{`ssh $(echo -oProxyCommand=x) host`, true, true},
			{`ssh "$HOST" true`, true, true},
			{`scp "$X" a host:b`, true, true},
			{`scp a "$DEST":b`, true, true},
			{`sftp "$X" host`, true, true},
			{`ssh -"$X" host`, true, true},
			{`ssh -v$X host`, true, true},
			{`ssh -o"ProxyCommand=$X" host`, true, false},
			// -F reads a configuration that may run a command, and needs
			// no file written.
			{`echo 'ProxyCommand x' | ssh -F /dev/stdin host true`, true, false},
			{`ssh -F /dev/fd/3 host`, true, false},
			{`ssh -F /tmp/cfg host`, true, false},
			{`ssh -F <(echo 'ProxyCommand x') host`, true, true},
			{`ssh -F"$C" host`, true, true},
			{`scp -F /tmp/cfg a b:c`, true, false},
			{`sftp -F/tmp/cfg host`, true, false},
			// Match cannot be given with -o (ssh refuses it, as Include):
			// its exec is denied all the same, defensively.
			{`ssh -o 'Match exec "true"' host`, true, false},
			{`ssh -o 'match host x !exec "true"' host`, true, false},
			{`ssh -o 'Match all EXEC true' host`, true, false},
			{`ssh -o Match=exec\ true host`, true, false},
			{`ssh -o Match 'exec true' host`, true, false},
			// scp and sftp read -o as ssh does.
			{`scp -o ProxyCommand=x a git@github.com:b`, true, false},
			{`scp -oLocalCommand=x -oPermitLocalCommand=yes a b:c`, true, false},
			{`scp -3O -o 'KnownHostsCommand x' a b:c`, true, false},
			{`sftp -o KnownHostsCommand=x host`, true, false},
			{`sftp -oProxyCommand=x host`, true, false},
			{`sftp -o 'Match exec x' host`, true, false},
			// Through a wrapper or a shell.
			{`env ssh -o ProxyCommand=x host`, true, false},
			{`timeout 5 ssh -o ProxyCommand=x host`, true, false},
			{`sh -c "ssh -o ProxyCommand=x host"`, true, false},
			{`/usr/bin/ssh -o ProxyCommand=x host`, true, false},
			// A keyword or a Match not known before it runs.
			{`ssh -o "$OPT" host`, true, true},
			{`ssh -o "${OPT}=x" host`, true, true},
			{`ssh -o "Match $M" host`, true, true},
			{`ssh -o "ProxyCommand=$CMD" host`, true, false},
			// What ssh runs no command from.
			{`ssh -o ProxyJump=bastion host`, false, false},
			{`ssh -J bastion host`, false, false},
			{`ssh -o PermitLocalCommand=yes host`, false, false},
			{`ssh -o 'Match host x' host`, false, false},
			{`ssh -o 'Match host exechost' host`, false, false},
			{`ssh -o StrictHostKeyChecking=yes -o "BatchMode=$B" host`, false, false},
			{`ssh -o ControlMaster=auto host`, false, false},
			{`ssh -F none host`, false, false},
			{`ssh -F NONE host`, false, false},
			{`ssh -F /dev/null host`, false, false},
			{`scp -F none a b:c`, false, false},
			{`ssh -- "$HOST" true`, false, false},
			{`ssh host echo "$X"`, false, false},
			{`ssh -i "$KEY" host`, false, false},
			{`scp -- "$X" host:b`, false, false},
			{`ssh host ProxyCommand=x`, false, false},
			{`ssh host -- -o ProxyCommand=x`, false, false},
			{`echo -o ProxyCommand=x`, false, false},
			{`ssh-keygen -O ProxyCommand=x -f /tmp/k`, false, false},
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
