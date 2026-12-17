package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rsync runs its remote shell, -e, --rsh or RSYNC_RSH, as a program and
// its arguments, which need not be ssh (ar-7io7d2gx): only a plain ssh,
// with options ssh's own rules allow, is let through, under both
// policies. Anything else, and a value not known before it runs, is
// denied built in.
func TestDecideRsyncShell(t *testing.T) {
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
	_, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, tc := range []struct {
			cmd       string
			deny      bool
			uncertain bool
		}{
			// The issue's three.
			{`rsync -e 'sh -c "gh pr merge 1"' a host:b`, true, false},
			{`rsync --rsh='sh -c "gh pr merge 1"' a host:b`, true, false},
			{`RSYNC_RSH='sh -c "gh pr merge 1"' rsync a host:b`, true, false},
			// Every form of the option.
			{`rsync -e 'git push --force origin main' a host:b`, true, false},
			{`rsync -e sh a host:b`, true, false},
			{`rsync -esh a host:b`, true, false},
			{`rsync -avz -e sh a host:b`, true, false},
			{`rsync -avze sh a host:b`, true, false},
			{`rsync -avzesh a host:b`, true, false},
			{`rsync --rsh sh a host:b`, true, false},
			{`rsync a host:b --rsh=sh`, true, false},
			{`rsync a host:b -e sh`, true, false},
			{`rsync -e ssh -e sh a host:b`, true, false},
			// Only ssh by its bare name: a path names any program.
			{`rsync -e /usr/bin/ssh a host:b`, true, false},
			{`rsync -e ./ssh a host:b`, true, false},
			{`rsync -e SSH a host:b`, true, false},
			{`rsync -e 'ssh2 -p 1' a host:b`, true, false},
			{`rsync -e '' a host:b`, true, false},
			{`rsync -e ' ' a host:b`, true, false},
			{`rsync -e 'env ssh' a host:b`, true, false},
			// rsync splits on spaces alone, with its own quotes: a tab is
			// part of the word, and quotes join.
			{"rsync -e 'ssh\t-oProxyCommand=x' a host:b", true, false},
			{`rsync -e '"s"sh -oProxyCommand=x' a host:b`, true, false},
			{`rsync -e 's"s"h -o "ProxyCommand x"' a host:b`, true, false},
			{`rsync -e "ssh -o 'ProxyCommand x'" a host:b`, true, false},
			// ssh's own rules on the rest.
			{`rsync -e 'ssh -o ProxyCommand=x' a host:b`, true, false},
			{`rsync -e 'ssh -oLocalCommand=x -oPermitLocalCommand=yes' a host:b`, true, false},
			{`rsync -e 'ssh -F /tmp/cfg' a host:b`, true, false},
			{`rsync --rsh='ssh -o KnownHostsCommand=x' a host:b`, true, false},
			{`rsync -e 'ssh -S /home/alice/.ssh/cm' a host:b`, true, false},
			{`RSYNC_RSH='ssh -o ProxyCommand=x' rsync a host:b`, true, false},
			// RSYNC_RSH set in front, through env, or for the rest of the
			// line.
			{`env RSYNC_RSH=sh rsync a host:b`, true, false},
			{`export RSYNC_RSH=sh; rsync a host:b`, true, false},
			{`RSYNC_RSH=sh; rsync a host:b`, true, false},
			{`declare -x RSYNC_RSH='sh -c x'`, true, false},
			{`RSYNC_RSH=/usr/bin/ssh rsync a host:b`, true, false},
			// RSYNC_CONNECT_PROG, which rsync runs for an rsync://
			// daemon, is denied whatever its value.
			{`RSYNC_CONNECT_PROG='ssh host nc %H 873' rsync rsync://h/m/ d`, true, false},
			{`RSYNC_CONNECT_PROG=ssh rsync rsync://h/m/ d`, true, false},
			{`env RSYNC_CONNECT_PROG=x rsync rsync://h/m/ d`, true, false},
			{`export RSYNC_CONNECT_PROG=x`, true, false},
			{`declare -x RSYNC_CONNECT_PROG='sh -c x'`, true, false},
			{`RSYNC_CONNECT_PROG="$X" rsync rsync://h/m/ d`, true, false},
			// Words xargs may append may be -e, or a host ssh reads as
			// an option, -- or not.
			{`echo -e 'sh -c x' a h:b | xargs rsync`, true, true},
			{`echo a h:b | xargs rsync -a`, true, true},
			{`echo a | xargs rsync -a -- `, true, true},
			{`printf '%s\0' a | xargs -0 rsync -e ssh -a -- h:b`, true, true},
			// rsync runs `ssh … HOST rsync --server …` with no -- before
			// the host: a host that begins with a dash is an option of
			// ssh, -- or not (the coordinator's review of #595).
			{`rsync x 'u@-oProxyCommand=touch pwn:y'`, true, false},
			{`rsync -e 'ssh' x 'u@-oProxyCommand=touch pwn:y'`, true, false},
			{`rsync -- x '-oProxyCommand=touch pwn:y'`, true, false},
			{`rsync -a -- '-oProxyCommand=x::m' d`, true, false},
			{`rsync -a 'u@v@-oProxyCommand=x:y' d`, true, false},
			{`rsync -a 'rsync://-oProxyCommand=x/m/' d`, true, false},
			{`rsync -a 'rsync://u@-oProxyCommand=x:873/m/' d`, true, false},
			{`rsync -a -- x u@"$H":y`, true, true},
			{`rsync -a -- x "$H":y`, true, true},
			{`rsync -a -- x "$DST"`, true, true},
			{`rsync -a -- "$SRC" h:d`, true, true},
			{`rsync -a -- "$SRC" "$DEST"`, true, true},
			{`rsync -e ssh -a -- "$SRC" host:b`, true, true},
			{`rsync -a -- x u@*:y`, true, true},
			// rsync's parse_hostspec takes [...] for the host and drops
			// the brackets, and matches rsync:// without case (the
			// coordinator's re-review of #595).
			{`rsync -e ssh src '[-oX]:y'`, true, false},
			{`rsync -e ssh -- src '[-oX]:y'`, true, false},
			{`rsync -e ssh src 'u@[-oX]:y'`, true, false},
			{`rsync -e ssh x 'RSYNC://-oX/m/'`, true, false},
			{`rsync -e ssh x 'Rsync://u@-oX:873/m/'`, true, false},
			{`rsync -e ssh x 'rsync://[-oX]/m/'`, true, false},
			{`rsync -e ssh x 'rsync://[-oX]:873/m/'`, true, false},
			{`rsync -a x "[$H]:y"`, true, true},
			// rsync's start_client splits the host it read at its last @,
			// brackets or not (the coordinator's third review).
			{`rsync -e ssh x '[a@-oX]:y'`, true, false},
			{`rsync -e ssh x 'u@[a@-oX]:y'`, true, false},
			{`rsync -e ssh x '[a@-oX]::m'`, true, false},
			{`rsync -e ssh x 'rsync://[a@-oX]/m/'`, true, false},
			{`rsync -e ssh x 'RSYNC://u@[a@-oX]:1/m/'`, true, false},
			// A user part not known may hold the colon itself:
			// U='-oX:' makes the host -oX.
			{`rsync -a -- x "$U"@h:y`, true, true},
			{`rsync -a x u"$V"@h:y`, true, true},
			// A host or a command in the remote shell's value: ssh would
			// read the words rsync appends after it as options.
			{`rsync -e 'ssh h' x 'u@-oProxyCommand=touch pwn:y'`, true, false},
			{`rsync -e 'ssh h' a b:c`, true, false},
			{`rsync -e 'ssh -p 22 h' a b:c`, true, false},
			{`rsync --rsh='ssh h true' a b:c`, true, false},
			{`RSYNC_RSH='ssh h' rsync a b:c`, true, false},
			// Through a wrapper or a shell.
			{`env rsync -e sh a host:b`, true, false},
			{`timeout 5 rsync -e sh a host:b`, true, false},
			{`sh -c "rsync -e sh a host:b"`, true, false},
			{`/usr/bin/rsync -e sh a host:b`, true, false},
			// A value not known before it runs.
			{`rsync -e "$RSH" a host:b`, true, true},
			{`rsync -e"$RSH" a host:b`, true, true},
			{`rsync --rsh="$RSH" a host:b`, true, true},
			{`rsync -e "ssh $OPTS" a host:b`, true, true},
			{`rsync -e $(which ssh) a host:b`, true, true},
			{`RSYNC_RSH="$X" rsync a host:b`, true, true},
			{`export RSYNC_RSH`, true, true},
			{`read RSYNC_RSH`, true, true},
			{`for RSYNC_RSH in sh; do rsync a host:b; done`, true, true},
			{`export RSYNC_RSH+=ssh`, true, true},
			// A word not known before it runs may be -e itself, before
			// --: rsync's popt reads options among the other words.
			{`rsync -a "$SRC" host:b`, true, true},
			{`rsync -a a "$DEST"`, true, true},
			{`rsync $OPTS a host:b`, true, true},
			{`rsync -a a$X host:b`, true, true},
			{`rsync -av"$F" a host:b`, true, true},
			{`rsync --"$OPT" a host:b`, true, true},
			// Unlike scp, rsync passes no -- before a host: HOST='-esh x'
			// is an option.
			{`rsync -a a "$HOST":b`, true, true},
			{`rsync -a a "$HOST:b"`, true, true},
			// Plain ssh, with options ssh's rules allow.
			{`rsync -e ssh a host:b`, false, false},
			{`rsync -e 'ssh -p 2222' a host:b`, false, false},
			{`rsync -avz -e 'ssh -i /tmp/k -o StrictHostKeyChecking=yes' a host:b`, false, false},
			{`rsync -essh a host:b`, false, false},
			{`rsync -avessh a host:b`, false, false},
			{`rsync --rsh=ssh a host:b`, false, false},
			{`rsync --rsh 'ssh -J bastion' a host:b`, false, false},
			{`rsync -e "ssh -o 'BatchMode yes'" a host:b`, false, false},
			{`rsync -e '  ssh   -p 22 ' a host:b`, false, false},
			// A doubled quote is a literal one: the keyword is
			// Proxy'Command, which ssh refuses.
			{`rsync -e "ssh -o 'Proxy''Command x'" a host:b`, false, false},
			{`RSYNC_RSH=ssh rsync a host:b`, false, false},
			{`RSYNC_RSH='ssh -p 2222' rsync a host:b`, false, false},
			{`export RSYNC_RSH='ssh -p 2222'`, false, false},
			{`rsync -a a host:b`, false, false},
			{`rsync -a src/ /tmp/dst/`, false, false},
			// Words that are not -e: after --, -e's own value, another
			// option's value, and other programs.
			{`rsync -a -- -e host:b`, false, false},
			// A word whose known start is / or ./ never begins with a
			// dash, nor is it a host; a host written out is known.
			{`rsync -a ./*.go h:d`, false, false},
			{`rsync -a /tmp/*.go u@h:d/`, false, false},
			{`rsync -a -- ./"$SRC" h:"$D"`, false, false},
			{`rsync -a ./"$SRC" u@h:"$D"`, false, false},
			{`rsync -a h:"$D" ./`, false, false},
			{`rsync -a "rsync://h/$M/" ./d`, false, false},
			{`rsync -a src/ u@h:dst`, false, false},
			{`rsync -a h::mod/ d`, false, false},
			{`rsync -a 'rsync://u@h:873/m/' d`, false, false},
			{`rsync -a a '[::1]:b'`, false, false},
			{`rsync -a a 'u@[fe80::1]:b'`, false, false},
			{`rsync -a 'rsync://[::1]:873/m/' d`, false, false},
			{`rsync -a 'RSYNC://h/m/' d`, false, false},
			{`rsync -a '[-oX:y' d`, false, false},
			{`rsync -a '[-oX]z:y' d`, false, false},
			{`rsync -a -- -x h:y`, false, false},
			{`rsync -a a/b:c d`, false, false},
			{`rsync -e 'ssh -l alice' a h:b`, false, false},
			{`rsync -f '- -e sh' a host:b`, false, false},
			{`rsync -T -esh a host:b`, false, false},
			{`rsync --exclude=-esh a host:b`, false, false},
			{`echo rsync -e sh`, false, false},
			{`ssh host rsync -e sh a b:c`, false, false},
		} {
			c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
			v := p.Decide(c, Headless)
			denied := v.Answer == Deny && (strings.Contains(v.Reason, "rsync runs") || strings.Contains(v.Reason, "ssh runs") || strings.Contains(v.Reason, "~/.ssh"))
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

// rsyncHostspec reads an operand's host as rsync's parse_hostspec does.
func TestRsyncHostspec(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in     string
		url    bool
		host   string
		remote bool
	}{
		{"h:p", false, "h", true},
		{"u@h:p", false, "h", true},
		{"u@v@h:p", false, "h", true},
		{"h::mod", false, "h", true},
		{"[-oX]:y", false, "-oX", true},
		{"u@[-oX]:y", false, "-oX", true},
		{"[::1]:p", false, "::1", true},
		{"[h@-oX]:y", false, "-oX", true},
		{"u@[a@-oX]:y", false, "-oX", true},
		{"[a@b]:y", false, "b", true},
		{"[a@-oX]/m/", true, "-oX", true},
		{"a/b:c", false, "", false},
		{"p", false, "", false},
		{"[h]", false, "", false},
		{"[-oX:y", false, "", false},
		{"[-oX]z:y", false, "", false},
		{"x[h]:y", false, "", false},
		{"[]:y", false, "", false},
		{"h/m/", true, "h", true},
		{"h", true, "h", true},
		{"u@-oX:873/m/", true, "-oX", true},
		{"[-oX]/m/", true, "-oX", true},
		{"[::1]:873/m", true, "::1", true},
	} {
		host, _, remote := rsyncHostspec(tc.in, tc.url)
		if host != tc.host || remote != tc.remote {
			t.Errorf("rsyncHostspec(%q, %v) = %q, %v; want %q, %v", tc.in, tc.url, host, remote, tc.host, tc.remote)
		}
	}
}

// rsyncSplit splits a remote shell's value as rsync's do_cmd does:
// on spaces alone, with ' and " quoting, a doubled quote inside its own
// kind a literal one, and no backslash.
func TestRsyncSplit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in   string
		want []string
		ok   bool
	}{
		{"ssh", []string{"ssh"}, true},
		{"ssh -p 2222", []string{"ssh", "-p", "2222"}, true},
		{"  ssh   -p  1 ", []string{"ssh", "-p", "1"}, true},
		{"ssh\t-p", []string{"ssh\t-p"}, true},
		{`ssh -o "ProxyCommand x"`, []string{"ssh", "-o", "ProxyCommand x"}, true},
		{`ssh -o 'Proxy''Command x'`, []string{"ssh", "-o", "Proxy'Command x"}, true},
		{`"s"sh`, []string{"ssh"}, true},
		{`s'"'sh`, []string{`s"sh`}, true},
		{`ssh\ x`, []string{`ssh\`, "x"}, true},
		{`""`, []string{""}, true},
		{"", nil, true},
		{"   ", nil, true},
		{`ssh "x`, nil, false},
	} {
		got, ok := rsyncSplit(tc.in)
		if ok != tc.ok || strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") || len(got) != len(tc.want) {
			t.Errorf("rsyncSplit(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
