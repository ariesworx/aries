package guard

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// sftp's batch mode runs a line that begins with ! as a local shell
// command, and lls with the rest of its line through the shell too:
// `sftp -b - h <<< '!gh pr merge 1'` ran a command the guard never read
// through an allowed sftp (ar-jp3adv6x). A batch file is allowed only
// when the guard reads it in full and it holds no such line; commands
// from standard input, -b - or sftp with none, are denied where the
// line feeds it.
func TestDecideSFTPBatch(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, top := filepath.Join(base, "alice"), filepath.Join(base, "repo")
	for _, d := range []string{filepath.Join(home, ".ssh"), filepath.Join(top, ".git"), filepath.Join(top, "d")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"batch.txt":   "get a\nput b c\n# a comment\n\n  ls -l\nlcd /tmp\nlls\n",
		"bang.txt":    "get a\n!gh pr merge 1\n",
		"blank.txt":   "get a\n   \t!gh pr merge 1\n",
		"ignore.txt":  "-!gh pr merge 1\n",
		"quiet.txt":   "@ !gh pr merge 1\n",
		"both.txt":    "-@!x\n",
		"quoted.txt":  "\"!\"gh pr merge 1\n",
		"lls.txt":     "lls ; gh pr merge 1\n",
		"llsup.txt":   "LLS -l; x\n",
		"llsq.txt":    "'lls' x\n",
		"crlf.txt":    "get a\r\n!x\r\n",
		"last.txt":    "get a\n!x",
		"long.txt":    "get " + strings.Repeat("a", 2100) + "!x\n",
		"big.txt":     strings.Repeat("get a\n", 12000),
		"d/inner.txt": "get a\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(top, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(top, "stdin.txt")
	if err := os.Symlink("/dev/stdin", link); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	if err := os.Symlink("/proc/self/cmdline", filepath.Join(top, "proc.txt")); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		return map[string]string{"HOME": home, "GOTOOLCHAIN": "local", "GOFLAGS": "-mod=readonly"}[k]
	}
	const why = "sftp's batch commands"
	_, policy := repo(t)
	for _, p := range []*Policy{BuiltinPolicy(), policy} {
		for _, tc := range []struct {
			cmd       string
			deny      bool
			uncertain bool
		}{
			// The issue's.
			{`sftp -b - h <<< '!gh pr merge 1'`, true, false},
			// Commands from standard input, with -b - or with no -b.
			{`sftp -b - h`, true, false},
			{`sftp -b- h`, true, false},
			{`sftp -qb - h`, true, false},
			{`sftp h <<< '!x'`, true, false},
			{`echo '!x' | sftp h`, true, false},
			{`echo '!x' |& sftp h`, true, false},
			{"sftp h <<EOF\n!x\nEOF", true, false},
			{"sftp h <<-'EOF'\n!x\nEOF", true, false},
			{`sftp h < cmds`, true, false},
			{`sftp h 0<cmds`, true, false},
			{`sftp h <&3`, true, false},
			{`sftp h <> cmds`, true, false},
			{`{ sftp h; } < cmds`, true, false},
			{`(sftp h) <<< '!x'`, true, false},
			{`while true; do sftp h; done < cmds`, true, false},
			{`exec < cmds; sftp h`, true, false},
			{`cat cmds | timeout 9 sftp h`, true, false},
			{`echo '!x' | env sftp h`, true, false},
			{`echo '!x' | sh -c 'sftp h'`, true, false},
			{`sh -c "echo '!x' | sftp h"`, true, false},
			{`echo h | xargs -a hosts sftp --`, true, false},
			{`echo h | xargs --arg-file=hosts sftp --`, true, false},
			{`echo h | xargs -o sftp --`, true, false},
			{`xargs -a hosts sftp -- < cmds`, true, false},
			{`echo '!x' | sftp -b - h`, true, false},
			{`timeout 5 sftp -b - h`, true, false},
			// A batch file that runs a local command, by every prefix.
			{`sftp -b bang.txt h`, true, false},
			{`sftp -bbang.txt h`, true, false},
			{`sftp -q -b bang.txt h`, true, false},
			{`sftp -b ` + filepath.Join(top, "bang.txt") + ` h`, true, false},
			{`sftp -b blank.txt h`, true, false},
			{`sftp -b ignore.txt h`, true, false},
			{`sftp -b quiet.txt h`, true, false},
			{`sftp -b both.txt h`, true, false},
			{`sftp -b quoted.txt h`, true, false},
			{`sftp -b crlf.txt h`, true, false},
			{`sftp -b last.txt h`, true, false},
			{`sftp -b lls.txt h`, true, false},
			{`sftp -b llsup.txt h`, true, false},
			{`sftp -b llsq.txt h`, true, false},
			// The last -b is the one sftp reads; each is checked.
			{`sftp -b batch.txt -b bang.txt h`, true, false},
			{`sftp -b bang.txt -b batch.txt h`, true, false},
			// Through a wrapper.
			{`env sftp -b bang.txt h`, true, false},
			{`timeout 5 sftp -b bang.txt h`, true, false},
			{`sh -c 'sftp -b bang.txt h'`, true, false},
			{`echo h | xargs sftp -b bang.txt --`, true, false},
			// A file not read in full: a line sftp would split, too
			// large, missing, or not a regular file.
			{`sftp -b long.txt h`, true, false},
			{`sftp -b big.txt h`, true, false},
			{`sftp -b missing.txt h`, true, false},
			{`sftp -b d h`, true, false},
			{`sftp -b /dev/stdin h`, true, false},
			{`sftp -b stdin.txt h`, true, false},
			{`sftp -b /dev/fd/0 h`, true, false},
			// A path the guard would read in its own process, not
			// sftp's: /proc's self names the guard, and procfs reports
			// a size of 0 (the review of #599).
			{`sftp -b /proc/self/cmdline h`, true, false},
			{`sftp -b /proc/self/environ h`, true, false},
			{`sftp -b /proc/thread-self/cmdline h`, true, false},
			{`sftp -b /proc/1/cmdline h`, true, false},
			{`sftp -b /dev/fd/3 h`, true, false},
			{`sftp -b /sys/kernel/hostname h`, true, false},
			{`sftp -b proc.txt h`, true, false},
			{`exec -a -x sftp -i $'\n!gh pr merge 1\n' -b /proc/self/cmdline h`, true, false},
			{`(exec -a -x sftp -b /proc/1/cmdline h)`, true, false},
			{`env -i X=$'\n!x' sftp -b /proc/self/environ h`, true, false},
			// A file an earlier command in the line may have written,
			// or one whose directory changed.
			{`printf '!x\n' > batch.txt; sftp -b batch.txt h`, true, false},
			{`true && sftp -b batch.txt h`, true, false},
			{`echo x | sftp -b batch.txt h`, true, false},
			// Or a later one: sftp opens the file at its start and reads
			// its lines once connected (the review of #599).
			{`sftp -b batch.txt h & sleep 2; printf '!gh pr merge 1\n' > batch.txt; wait`, true, false},
			{`sftp -b batch.txt h | { sleep 2; printf '!x\n' > batch.txt; }`, true, false},
			{`sftp -b batch.txt h; true`, true, false},
			{`sftp -b batch.txt h || true`, true, false},
			{`sftp -b batch.txt h && true`, true, false},
			{`sftp -b batch.txt h &`, true, false},
			{`sftp -b batch.txt h | cat`, true, false},
			{`sftp -b batch.txt h $(true)`, true, false},
			{`sh -c 'sftp -b batch.txt h; true'`, true, false},
			{`sh -c 'sftp -b batch.txt h &'`, true, false},
			{`sh -c 'sftp -b batch.txt h' && true`, true, false},
			{`timeout 9 sftp -b batch.txt h & wait`, true, false},
			// Or one in a part of the line the guard cannot read, which
			// is not among its commands (the second review of #599).
			{`sftp -b batch.txt h < <(sleep 2; printf "!x\n" > batch.txt)`, true, false},
			{`sftp -b batch.txt h 3> >(sleep 2; printf "!x\n" > batch.txt)`, true, false},
			{`sftp -b batch.txt h > >(sleep 2; printf "!x\n" > batch.txt)`, true, false},
			{`sftp -b batch.txt h 2> >(sleep 2; printf "!x\n" > batch.txt)`, true, false},
			{"sftp -b batch.txt h <<EOF\n$(printf '!x\\n' > batch.txt)\nEOF", true, false},
			{`coproc { sleep 2; printf "!x\n" > batch.txt; }; sftp -b batch.txt h`, true, false},
			{`sh -c 'coproc { true; }; sftp -b batch.txt h'`, true, false},
			// Or another action of the find that runs it.
			{`find . -maxdepth 0 -exec sh -c 'printf "!x\n" > batch.txt' \; -exec sftp -b batch.txt h \;`, true, false},
			{`find . -maxdepth 0 -exec sftp -b batch.txt h \; -execdir true \;`, true, false},
			{`find . -maxdepth 0 -ok sftp -b batch.txt h \; -okdir true \;`, true, false},
			{`cd d && sftp -b inner.txt h`, true, true},
			// A file not known before it runs.
			{`sftp -b "$F" h`, true, true},
			{`sftp -b"$F" h`, true, true},
			{`sftp -b ~/batch.txt h`, true, true},
			{`sftp -b <(echo '!x') h`, true, true},
			{`sftp -b $(mktemp) h`, true, true},
			// What reads no batch command that runs a local one.
			{`sftp h`, false, false},
			{`sftp -q -P 2222 h`, false, false},
			{`sftp h > out.txt`, false, false},
			{`sftp h 2>&1`, false, false},
			{`sftp -b batch.txt h`, false, false},
			{`sftp -bbatch.txt h`, false, false},
			{`sftp -b ` + filepath.Join(top, "batch.txt") + ` h`, false, false},
			{`sftp -b d/inner.txt h`, false, false},
			{`timeout 5 sftp -b batch.txt h`, false, false},
			{`env sftp -b batch.txt h`, false, false},
			{`sftp -b batch.txt h < /dev/null`, false, false},
			{`sftp -b batch.txt h > out.txt 2>&1`, false, false},
			{`sh -c 'sftp -b batch.txt h'`, false, false},
			{`{ sftp -b batch.txt h; }`, false, false},
			{`find . -maxdepth 0 -exec sftp -b batch.txt h \;`, false, false},
			{`ssh h sftp -b - x`, false, false},
			// xargs gives the command /dev/null for standard input.
			{`echo h | xargs sftp --`, false, false},
			{`echo x | xargs -i sftp h`, false, false},
			{`xargs sftp -- < hosts`, false, false},
			{`echo sftp -b - h`, false, false},
		} {
			c := Call{Tool: "Bash", Command: tc.cmd, Cwd: top, Top: top, Getenv: getenv, Push: originURLForTests, PushDefault: true}
			v := p.Decide(c, Headless)
			if p.Source != Builtin && strings.HasPrefix(tc.cmd, "find ") && v.Answer == Deny && v.Rule != "builtin" {
				continue // the repository's own rule of find's -exec comes first
			}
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
