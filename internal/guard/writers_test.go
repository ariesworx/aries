package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The files rsync, sort -o, curl, wget, perl -i, patch, split, tar -x -C
// and unzip -d write are read as cp's are, so the path rules apply to
// them: a user's setting or a policy that allows `rsync *` must not let
// `rsync x ~/.ssh/authorized_keys` or `sort -o ~/.popt` through
// (ar-nt5m5f2e). Ordinary uses keep their decision.
func TestDecideWriterTargets(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, top := filepath.Join(base, "alice"), filepath.Join(base, "repo")
	for _, d := range []string{filepath.Join(home, ".ssh"), filepath.Join(top, ".git"), filepath.Join(top, "build")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(top, ".git", "config"), []byte(originConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		return map[string]string{"HOME": home, "GOTOOLCHAIN": "local", "GOFLAGS": "-mod=readonly"}[k]
	}
	_, policy := repo(t)
	// A policy that allows each of them outright, as a user's
	// `Bash(rsync *)` does.
	allowing, err := Load([]byte("version: 1\nallow:\n  - run: [rsync, sort, curl, wget, perl, patch, split, tar, unzip]\n"))
	if err != nil {
		t.Fatal(err)
	}
	// What each write rule's denial says: the secret rule's, which
	// denies a word naming ~/.ssh as a read, does not count.
	const (
		popt = "popt's alias files"
		ssh  = "never write under ~/.ssh"
	)
	for _, tc := range []struct {
		cmd, why string
	}{
		// rsync's last operand, when it is local, and a source's name
		// under it.
		{"rsync /tmp/a ~/.popt", popt},
		{"rsync /tmp/a /etc/popt", popt},
		{"rsync /tmp/a /etc/popt.d/", popt},
		{"rsync -av -- /tmp/a /etc/popt.d/rsync", popt},
		{"rsync /tmp/x/popt /etc", popt},
		{"rsync h.example:/x/popt.d /etc", popt},
		// A source's contents (a trailing slash) land in the destination
		// under names not known: one that holds a protected path is denied.
		{"rsync -a /tmp/x/ /etc", popt},
		{"rsync -a h.example: /etc/popt.d", popt},
		// The other files it writes.
		{"rsync -b --backup-dir=/etc/popt.d /tmp/a build/", popt},
		{"rsync --temp-dir=/etc/popt.d /tmp/a build/", popt},
		{"rsync -T /etc/popt.d /tmp/a build/", popt},
		{"rsync --log-file=/etc/popt /tmp/a build/", popt},
		{"rsync --write-batch=/etc/popt.d/b /tmp/a build/", popt},
		{"rsync --only-write-batch /etc/popt.d/b /tmp/a build/", popt},

		{"sort -o ~/.popt x", popt},
		{"sort --output=/etc/popt x", popt},
		{"sort --output /etc/popt.d/x x", popt},
		{"sort -uo /etc/popt x", popt},
		{"sort -o~/.popt x", popt},

		{"curl -o ~/.popt https://h.example/x", popt},
		{"curl -sSLo /etc/popt https://h.example/x", popt},
		{"curl --output ~/.ssh/authorized_keys https://h.example/k", ssh},
		{"curl --output=/etc/popt.d/x https://h.example/x", popt},
		{"curl -O https://h.example/.popt", popt},
		{"curl -sO 'https://h.example/a/.popt?x=1'", popt},
		{"curl -O 'https://h.example/{a,.popt}'", popt},
		{"curl -O --output-dir ~/.ssh https://h.example/authorized_keys", ssh},
		{"curl --output-dir /etc -o popt https://h.example/x", popt},
		{"curl -D ~/.popt https://h.example/x", popt},
		{"curl -c /etc/popt https://h.example/x", popt},
		{"curl --trace-ascii /etc/popt https://h.example/x", popt},

		{"wget -O /etc/popt https://h.example/x", popt},
		{"wget -qO ~/.popt https://h.example/x", popt},
		{"wget --output-document=/etc/popt.d/x https://h.example/x", popt},
		{"wget -P ~/.ssh https://h.example/authorized_keys", ssh},
		{"wget --directory-prefix=/etc/popt.d https://h.example/x", popt},
		{"wget -P /etc https://h.example/popt", popt},
		{"wget https://h.example/.popt", popt},
		{"wget -a ~/.popt https://h.example/x", popt},
		{"wget -o /etc/popt https://h.example/x", popt},

		{"perl -i -pe 's/a/b/' ~/.popt", popt},
		{"perl -pi -e 's/a/b/' /etc/popt", popt},
		{"perl -i.bak -pe 1 ~/.ssh/authorized_keys", ssh},
		{"perl -pi -e 1 notes.txt /etc/popt.d/x", popt},
		{"perl -lpi -e 1 /etc/popt", popt},
		{"perl -i -p x.pl /etc/popt", popt},

		{"patch ~/.popt x.diff", popt},
		{"patch /etc/popt < x.diff", popt},
		{"patch -o ~/.popt notes.txt x.diff", popt},
		{"patch --output=/etc/popt notes.txt x.diff", popt},
		{"patch -r ~/.ssh/x notes.txt x.diff", ssh},
		{"patch -p1 ~/.ssh/authorized_keys < x.diff", ssh},
		{"patch -d /etc popt x.diff", popt},

		{"split -l 1 x /etc/popt.d/x", popt},
		{"split x ~/.ssh/k", ssh},
		{"split -b 1k -- x /etc/popt.d/", popt},

		{"tar -xf a.tar -C /etc", popt},
		{"tar xf a.tar -C /etc/popt.d", popt},
		{"tar --extract --file=a.tar --directory=/etc", popt},
		{"tar --ext -f a.tar --dir /etc/popt.d", popt},
		{"tar xfC a.tar /etc", popt},
		{"tar -x -f a.tar -C/etc", popt},

		{"unzip -d ~ a.zip", ssh},
		{"unzip -d " + home + " a.zip", ssh},
		{"unzip -d / a.zip", ssh},
		{"unzip a.zip -d /etc", popt},
		{"unzip -o a.zip -d ~/.ssh", ssh},
		{"unzip -qd /etc/popt.d a.zip", popt},
	} {
		for _, p := range []*Policy{BuiltinPolicy(), policy, allowing} {
			for _, m := range []Mode{Headless, Desktop} {
				c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
				v := p.Decide(c, m)
				if v.Answer != Deny || v.Rule != "builtin" || !strings.Contains(v.Reason, tc.why) {
					t.Errorf("%s, %v: %q: %s (%s): %s; want denied by the built-in rule of %s", p.Source, m, tc.cmd, v.Answer, v.Rule, v.Reason, tc.why)
				}
			}
		}
	}

	// rsync, sort and tar read the files they are given, so a word naming
	// ~/.ssh, or a home they read whole, is denied as a read first, as
	// cp's is; TestWriterTargets holds their write targets.
	for _, cmd := range []string{
		"rsync -a /tmp/a ~/.ssh/authorized_keys",
		"rsync /tmp/a " + home + "/.ssh/authorized_keys",
		"rsync /tmp/x/authorized_keys ~/.ssh",
		"rsync -T ~/.ssh /tmp/a build/",
		"rsync -a /tmp/x/ ~",
		"rsync /tmp/x/.popt ~/",
		"sort -uo ~/.ssh/authorized_keys x",
		"tar -xf a.tar -C ~",
		"tar -xzf a.tgz --directory ~/.ssh",
	} {
		for _, p := range []*Policy{BuiltinPolicy(), policy, allowing} {
			c := Call{Tool: "Bash", Command: cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
			if v := p.Decide(c, Headless); v.Answer != Deny || v.Rule != "builtin" || !strings.Contains(v.Reason, "`~/.ssh`") {
				t.Errorf("%s: %q: %s (%s): %s; want denied by a built-in rule of ~/.ssh", p.Source, cmd, v.Answer, v.Rule, v.Reason)
			}
		}
	}

	// The policy's path rules apply too, and name the denial: these were
	// left to Claude Code before (TestDecideNone).
	for _, tc := range []struct {
		cmd      string
		policies []*Policy
	}{
		{"tar -C .claude -xf x.tar", []*Policy{policy}},
		{"sort -o .claude/settings.json x", []*Policy{policy}},
		{"curl -o .claude/settings.json https://h.example/x", []*Policy{policy}},
		{"rsync -a /tmp/x/ .claude", []*Policy{policy}},
		{"unzip -d .claude/x x.zip", []*Policy{policy}},
		// A directory below the top that holds the policy file.
		{"unzip -d .aries x.zip", []*Policy{policy, allowing}},
		{"tar -xf a.tar -C .aries", []*Policy{policy, allowing}},
		{"rsync -a src/ .aries", []*Policy{policy, allowing}},
		// A flag that begins as an option that takes a value does not take
		// the next word: the target is still read.
		{"rsync -a --partial /tmp/a .git/config", []*Policy{policy, allowing}},
		{"rsync --checksum --compress /tmp/a .git/config", []*Policy{policy, allowing}},
		{"curl --netrc -o .git/config https://h.example/x", []*Policy{policy, allowing}},
		{"curl --head -o .git/config https://h.example/x", []*Policy{policy, allowing}},
		{"curl --parallel -o .git/config https://h.example/x", []*Policy{policy, allowing}},
	} {
		for _, p := range tc.policies {
			c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
			if v := p.Decide(c, Headless); v.Answer != Deny || v.Rule == "unreadable" {
				t.Errorf("%s: %q: %s (%s): %s; want denied by a path rule", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason)
			}
		}
	}

	// Ordinary uses keep their decision: allowed where a policy allows
	// the program, and no decision with the built-in rules.
	for _, cmd := range []string{
		"rsync -a src/ build/",
		"rsync -a src build/",
		"rsync -a src build/out",
		"rsync -a src h.example:/tmp/y",
		"rsync -a h.example:/x build/",
		"rsync -a src/ rsync://h.example/m/",
		"rsync -n src",
		"sort -o out.txt x",
		"sort -u x",
		"curl -o out.txt https://h.example/x",
		"curl -sSL https://h.example/x",
		"curl -O https://h.example/x.tar.gz",
		"wget -O out.txt https://h.example/x",
		"wget -q https://h.example/x.tar.gz",
		"perl -i -pe 's/a/b/' notes.txt",
		"perl -e 'print 1'",
		"patch -p1 < x.diff",
		"patch notes.txt x.diff",
		"split -l 1 x build/part",
		"tar -xf a.tar -C build/",
		// The top holds .git deeper down, which no rule denies a name
		// in: an extract or a copy of contents there keeps its decision.
		"tar -xf a.tar -C .",
		"unzip -d . a.zip",
		"rsync -a src/ .",
		`rsync -a h.example:"$D" ./`,
		"tar -czf a.tgz -C build .",
		"tar -tf a.tar",
		"unzip -d build a.zip",
		"unzip -l a.zip",
	} {
		c := Call{Tool: "Bash", Command: cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
		if v := allowing.Decide(c, Headless); v.Answer != Allow {
			t.Errorf("allowing: %q: %s (%s): %s; want allowed", cmd, v.Answer, v.Rule, v.Reason)
		}
		if v := BuiltinPolicy().Decide(c, Headless); v.Answer != None {
			t.Errorf("built in: %q: %s (%s): %s; want no decision", cmd, v.Answer, v.Rule, v.Reason)
		}
	}
}

// The files each program's arguments say it writes: a word not known
// before it runs is marked ?, a directory that receives names not known
// "holds", and a destination that may be a directory holding files
// "into" (fileTarget).
func TestWriterTargets(t *testing.T) {
	t.Parallel()
	const optionWhy = "an option it is given is not known before it runs, and may name a file it writes"
	for _, tc := range []struct {
		cmd, targets, why string
	}{
		{"rsync -a /tmp/a ~/.ssh/authorized_keys", "~/.ssh/authorized_keys? holds into, ~/.ssh/authorized_keys/a? holds", ""},
		{"rsync -T ~/.ssh /tmp/a build/", "build/ into, build/a, ~/.ssh?", ""},
		{"rsync -a /tmp/x/ ~", "~? names", ""},
		{"rsync /tmp/x/.popt ~/", "~/? into, ~/.popt?", ""},
		{"rsync -a src build/", "build/ holds into, build/src holds", ""},
		{"rsync -a src/ build", "build names", ""},
		{"rsync -a h.example:/x/y build", "build holds into, build/y holds", ""},
		{"rsync -a h.example::m/x build", "build holds into, build/x holds", ""},
		{"rsync -a rsync://h.example/m/x build", "build holds into, build/x holds", ""},
		{"rsync -a h.example: build", "build names", ""},
		{"rsync -a x h.example:/y", "", ""},
		{"rsync -a x rsync://h.example/m", "", ""},
		{"rsync -aR a/b build", "build names", ""},
		{"rsync --backup-dir=old -b x build", "build into, build/x, build/old", ""},
		{"rsync --partial-dir /tmp/p x build", "build into, build/x, /tmp/p", ""},
		{"rsync --write-batch=b x build", "b, b.sh, build into, build/x", ""},
		{"rsync --only-write-batch=b x build", "b, b.sh", ""},
		{"rsync --log-file=l x build", "l, build into, build/x", ""},
		{"rsync --read-batch=b build", "build names", ""},
		{"rsync x", "", ""},
		{"rsync --partial x build", "build into, build/x", ""},
		{"rsync --partial-dir=p x build", "build into, build/x, build/p", ""},
		{"rsync --backup --group x build", "build into, build/x", ""},
		{"rsync --part=p x build", "build into, build/x", ""},
		{`rsync -a ./"$S" build`, "build names", ""},
		{`rsync -a x ./"$D"`, "./? holds into, ./x? holds", ""},

		{"sort -uo ~/.ssh/authorized_keys x", "~/.ssh/authorized_keys?", ""},
		{"sort -o out.txt -k 2 x", "out.txt", ""},
		{"sort --out=out.txt x", "out.txt", ""},
		{"sort -k -o x", "", ""},
		{"sort --out out.txt x", "out.txt", ""},
		{"sort --s out.txt x", "", ""},
		{"curl --netrc -o out https://h.example/x", "out", ""},
		{"curl --out out https://h.example/x", "", ""},
		{"sort -u x", "", ""},

		{"curl -sSLo out https://h.example/x", "out", ""},
		{"curl -o - https://h.example/x", "", ""},
		{"curl -O https://h.example/a/b.tgz https://h.example/", "b.tgz", ""},
		{"curl -O 'https://h.example/{a,b}.tgz'", "a.tgz, b.tgz", ""},
		{"curl --output-dir dl -o x https://h.example/x", "dl, dl/x", ""},
		{`curl -o "$F" https://h.example/x`, "?", ""},
		{`curl "$URL" -o out`, "out", ""},
		{`curl -"$X" https://h.example/x`, "", optionWhy},
		{`curl --"$X"=y https://h.example/x`, "", optionWhy},

		{"wget https://h.example/a/b.tgz", "b.tgz", ""},
		{"wget https://h.example/", "", ""},
		{"wget -P dl https://h.example/a/b.tgz", "dl, dl/b.tgz", ""},
		{"wget -O - https://h.example/x", "", ""},
		{"wget -nv -O out https://h.example/x", "out", ""},
		{"wget -q -o log -O out https://h.example/x", "out, log", ""},

		{"perl -pi -e s/a/b/ a b", "a, b", ""},
		{"perl -i -p x.pl a", "a", ""},
		{"perl -lane 1 a", "", ""},
		{"perl -e 1 a", "", ""},
		{"perl -0777 -pi -e 1 a", "a", ""},
		{"perl -le'print 1' a b", "", ""},
		{"perl -l -ne 1 a", "", ""},
		{"perl -0x1F -pi -e 1 a", "a", ""},
		{"perl -00 -ni -e 1 a", "a", ""},
		{"perl -I lib -pi -e 1 a", "a", ""},
		{"perl -pi -- x.pl a", "a", ""},
		{`perl -"$O" -e 1 a`, "", optionWhy},
		{`perl "$S" a`, "", ""},

		{"patch -p1 < x.diff", "", ""},
		{"patch a x.diff", "a", ""},
		{"patch -d sub -p1 a x.diff", "sub/a", ""},
		{"patch -o out -r rej a x.diff", "a, out, rej", ""},
		{"patch -o - a x.diff", "a", ""},

		{"split -l 1 x part", "part", ""},
		{"split x", "", ""},

		{"tar -xf a.tar -C ~", "~? names", ""},
		{"tar xzvfC a.tgz out", "out names", ""},
		{"tar -cf a.tar -C build .", "", ""},
		{"tar -tf a.tar -C build", "", ""},
		{"tar -x -C a -C b -f a.tar", "a names, b names", ""},
		{"tar --extract --directory=out -f a.tar", "out names", ""},
		{"tar --ext --dir out -f a.tar", "out names", ""},
		{"tar -x --exclude-vcs -C out -f a.tar", "out names", ""},
		{"tar -x --exclude x -C out -f a.tar", "out names", ""},

		{"unzip -d out a.zip", "out names", ""},
		{"unzip -dout a.zip", "out names", ""},
		{"unzip -l -d out a.zip", "", ""},
		{"unzip a.zip -x skip -d out", "out names", ""},
	} {
		ws := Parse(tc.cmd).Commands[0].Words
		ts, why := fileTargets(ws[0].Text, ws[1:], false)
		var got []string
		for _, x := range ts {
			s := x.w.Text
			if !x.w.Known {
				s += "?"
			}
			if x.holds {
				s += " holds"
			}
			if x.intoDir {
				s += " into"
			}
			if x.names {
				s += " names"
			}
			got = append(got, s)
		}
		if g := strings.Join(got, ", "); g != tc.targets || why != tc.why {
			t.Errorf("%q: targets %q (%q), want %q (%q)", tc.cmd, g, why, tc.targets, tc.why)
		}
	}
	// Where the files come later (xargs), they are not known.
	for _, cmd := range []string{"rsync -a", "curl -O", "wget -q", "perl -pi -e 1", "patch -p1", "split -l 1"} {
		ws := Parse(cmd).Commands[0].Words
		if _, why := fileTargets(ws[0].Text, ws[1:], true); why == "" {
			t.Errorf("%q with words appended: no reason it cannot be read", cmd)
		}
	}
	for _, cmd := range []string{"curl -s", "wget -O out", "perl -p", "sort -u", "tar -xf a.tar", "unzip -o"} {
		ws := Parse(cmd).Commands[0].Words
		if _, why := fileTargets(ws[0].Text, ws[1:], true); why != "" {
			t.Errorf("%q with words appended: %s; want it read", cmd, why)
		}
	}
}
