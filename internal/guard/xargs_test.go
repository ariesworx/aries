package guard

import (
	"strings"
	"testing"
)

// With -I STR, -i or --replace (STR {} by default), xargs appends
// nothing: it puts each whole input line inside every word that holds
// STR. Such a word is read as one not known, which may be an option, and
// nothing is taken to follow the words given (ar-mwcn4zwg). xargs's
// options are read as its getopt reads them: attached values, short
// options together, values that are optional, and long options by a
// prefix, so that the rules read the command it runs in both policies.
func TestDecideXargsReplace(t *testing.T) {
	t.Parallel()
	top, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, tc := range []struct {
			cmd  string
			deny bool
		}{
			// The issue's bypasses.
			{`echo -S/tmp/evil | xargs -I XX scp XX a b:c`, true},
			{`echo -oProxyCommand=x | xargs -I XX ssh XX host`, true},
			{`echo -oProxyCommand=x | xargs --replace ssh {} host`, true},
			{`echo -S/tmp/evil | xargs -I XX env scp XX a b:c`, true},
			{`echo --force | xargs -I XX git push XX origin main`, true},
			{`echo https://example.com/x | xargs -I XX git push XX main`, true},
			// Every form of the replace string.
			{`echo -oProxyCommand=x | xargs -i ssh {} host`, true},
			{`echo -oProxyCommand=x | xargs -iXX ssh XX host`, true},
			{`echo -oProxyCommand=x | xargs -I{} ssh {} host`, true},
			{`echo -oProxyCommand=x | xargs --replace=XX ssh XX host`, true},
			{`echo -oProxyCommand=x | xargs --repl=XX ssh XX host`, true},
			{`echo -oProxyCommand=x | xargs -rI XX ssh XX host`, true},
			{`echo -oProxyCommand=x | xargs -0rIXX ssh XX host`, true},
			{`echo -oProxyCommand=x | xargs -I XX timeout 5 ssh XX host`, true},
			// The string inside a word.
			{`echo ProxyCommand=x | xargs -I XX ssh -oXX host`, true},
			{`echo ProxyCommand=x | xargs -I XX ssh -o XX host`, true},
			{`echo x | xargs -I XX ssh -F/tmp/XX host`, true},
			// An attached value, and short options together, read: the
			// built-in rules decide on what xargs runs.
			{`echo x | xargs -I{} ssh -oProxyCommand=x host`, true},
			{`echo x | xargs -iXX ssh -oProxyCommand=x host`, true},
			{`echo x | xargs -rI{} ssh -oProxyCommand=x host`, true},
			{`echo x | xargs -0n1 ssh -oProxyCommand=x host`, true},
			{`echo x | xargs -I{} git push https://example.com/x main`, true},
			{`echo x | xargs -iXX git push https://example.com/x main`, true},
			// Values that are optional are never the next word.
			{`echo x | xargs --max-lines ssh -oProxyCommand=x host`, true},
			{`echo x | xargs -l ssh -oProxyCommand=x host`, true},
			{`echo x | xargs --eof ssh -oProxyCommand=x host`, true},
			{`echo x | xargs -e ssh -oProxyCommand=x host`, true},
			{`echo x | xargs --max-l=2 ssh -oProxyCommand=x host`, true},
			// scp's and sftp's -S and sftp's -D (ar-7uih6vrf) through
			// the replace string, and given literally behind it.
			{`echo -S/tmp/evil | xargs -i scp {} a b:c`, true},
			{`echo /tmp/evil | xargs -I XX scp -S XX a b:c`, true},
			{`echo /tmp/evil | xargs -I XX scp -SXX a b:c`, true},
			{`echo -S/tmp/evil | xargs -I XX sftp XX host`, true},
			{`echo -D/tmp/evil | xargs -iXX sftp XX host`, true},
			{`echo /tmp/evil | xargs -I XX sftp -D XX host`, true},
			{`echo x | xargs -I{} scp -S/tmp/evil a b:c`, true},
			{`echo x | xargs -iXX sftp -D/tmp/evil host`, true},
			{`echo x | xargs -I XX scp a b:c`, false},
			{`echo x | xargs -i sftp host`, false},
			// rsync's -e, --rsh and RSYNC_RSH, and its hosts
			// (ar-7io7d2gx), through the replace string and behind an
			// attached value.
			{`echo ssh | xargs -I{} rsync -e {} src h:dst`, true},
			{`echo x | xargs -I{} rsync -e 'ssh -oProxyCommand={}' src h:dst`, true},
			{`echo h | xargs -I{} rsync src {}:dst`, true},
			{`echo h | xargs -I{} rsync src u@{}:dst`, true},
			{`echo x | xargs -i rsync --rsh={} src h:dst`, true},
			{`echo x | xargs --replace rsync --rsh {} src h:dst`, true},
			{`echo x | xargs -iXX rsync -eXX src h:dst`, true},
			{`echo x | xargs -I{} rsync src {}`, true},
			{`echo x | xargs -I{} rsync -e 'sh -c x' src h:dst`, true},
			{`echo x | xargs -I{} rsync --rsh=x src h:dst`, true},
			{`echo x | xargs -I XX rsync -a src h:dst`, false},
			{`echo x | xargs -I{} rsync -a ./{} h:dst`, false},
			{`echo x | xargs -I{} rsync -a h:{} build/`, false},
			// xargs replaces nothing in the program's name, and so
			// reads it as given: here a letter of it is the string.
			{`echo x | xargs -I s ssh -oProxyCommand=x host`, true},
			{`echo x | xargs -I g git push --force origin main`, true},
			{`echo x | xargs -I i git -c core.sshCommand=x push`, true},
			{`echo x | xargs -I s scp -S/tmp/evil a b:c`, true},
			{`echo x | xargs -I o echo o`, false},
			// A word that holds the string is read as an argument
			// xargs appends is.
			{`ls | xargs -I{} git add {}`, false},
			{`ls | xargs -r git add`, false},
			// A command substitution in such a word is still one.
			{`printf '/.\n' | xargs -I{} grep -r PRIVATE "$(echo ~)"{}`, true},
			{"xargs -I{} grep -r foo `echo ~`{}", true},
			{`xargs -I{} tar czf x.tgz $(echo ~){}`, true},
			{`xargs -I{} grep -r foo {}$(echo ~)`, true},
			// With the string, nothing is appended.
			{`echo x | xargs -I XX ssh host`, false},
			{`echo x | xargs -I {} ssh host`, false},
			{`echo x | xargs -i ssh host`, false},
			{`echo x | xargs -I XX git push origin fix/x`, false},
			{`echo x | xargs -I XX git push origin XX`, true},
			{`echo x | xargs -I XX echo XX`, false},
		} {
			c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: session, Push: originURLForTests, PushDefault: true}
			v := p.Decide(c, Headless)
			// A deny is by a rule that read the command, never because
			// xargs could not be read.
			if denied := v.Answer == Deny && v.Rule != "unreadable"; denied != tc.deny {
				t.Errorf("%s: %q: %s (%s): %s; want denied by a rule: %v", p.Source, tc.cmd, v.Answer, v.Rule, v.Reason, tc.deny)
			}
		}
	}
}

// A word already not known keeps what the shell may make of it.
func TestXargsReplacedKeepsSplit(t *testing.T) {
	t.Parallel()
	x, why := xargsSplit(Parse(`-I XX cat XX* "$Y"XX`).Commands[0].Words)
	if why != "" || len(x.rest) != 3 {
		t.Fatalf("%q, %d words", why, len(x.rest))
	}
	if w := x.rest[1]; w.Known || !w.Split || !w.line {
		t.Errorf("XX*: known %v, split %v, line %v; want false, true, true", w.Known, w.Split, w.line)
	}
	if w := x.rest[2]; w.Known || !w.param || !w.line || len(w.params) != 1 {
		t.Errorf(`"$Y"XX: known %v, param %v, line %v, params %q`, w.Known, w.param, w.line, w.params)
	}
}

// xargsSplit reads xargs's options as GNU xargs's getopt_long does.
func TestXargsSplit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args    string
		replace string
		rest    string
		tail    bool
		why     bool
	}{
		{"cat", "", "cat", true, false},
		{"-0 cat", "", "cat", true, false},
		{"-I XX cat XX", "XX", "cat ?", false, false},
		{"-I XX cat -oXX XXaXX b", "XX", "cat -o? ?a? b", false, false},
		{"-i cat {} x{}", "{}", "cat ? x?", false, false},
		{"-I o echo o", "o", "echo ?", false, false},
		{"-I Q env eQ hi", "Q", "env e? hi", false, false},
		{"--ver cat", "", "", false, true}, // ambiguous: --verbose, --version
		{"-IXX cat", "XX", "cat", false, false},
		{"-i cat", "{}", "cat", false, false},
		{"-iXX cat", "XX", "cat", false, false},
		{"--replace cat", "{}", "cat", false, false},
		{"--replace=XX cat", "XX", "cat", false, false},
		{"--rep cat", "{}", "cat", false, false},
		{"-0rI{} cat", "{}", "cat", false, false},
		{"-I XX -n1 cat", "XX", "cat", true, false},
		{"-n1 -I XX cat", "XX", "cat", false, false},
		{"-L 1 cat", "", "cat", true, false},
		{"-l cat", "", "cat", true, false},
		{"-l2 cat", "", "cat", true, false},
		{"--max-lines cat", "", "cat", true, false},
		{"--eof cat", "", "cat", true, false},
		{"-e cat", "", "cat", true, false},
		{"-a f cat", "", "cat", true, false},
		{"--arg-file=f cat", "", "cat", true, false},
		{"--arg-file f cat", "", "cat", true, false},
		{"-- -cat", "", "-cat", true, false},
		{"-I", "", "", false, true},
		{"-q cat", "", "", false, true},
		{"--max cat", "", "", false, true}, // ambiguous
		{"--null=x cat", "", "", false, true},
		{"-I '' cat", "", "", false, true},
	} {
		s := Parse(tc.args)
		if len(s.Commands) != 1 {
			t.Fatalf("%q: %d commands", tc.args, len(s.Commands))
		}
		x, why := xargsSplit(s.Commands[0].Words)
		if (why != "") != tc.why {
			t.Errorf("%q: why %q; want one: %v", tc.args, why, tc.why)
			continue
		}
		if tc.why {
			continue
		}
		var rest []string
		for _, w := range x.rest {
			if !w.Known {
				rest = append(rest, strings.ReplaceAll(w.pattern, "\x00", "?"))
				continue
			}
			rest = append(rest, w.Text)
		}
		if got := strings.Join(rest, " "); got != tc.rest || x.replace != tc.replace || x.tail != tc.tail {
			t.Errorf("%q: replace %q, rest %q, tail %v; want %q, %q, %v", tc.args, x.replace, got, x.tail, tc.replace, tc.rest, tc.tail)
		}
	}
}
