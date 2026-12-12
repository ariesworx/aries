package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A program's file arguments are checked as a redirection's target is:
// writing, removing, moving, linking or changing the mode of a protected
// path, or of a directory that holds one, is denied, through wrappers and
// after a cd; reading one is not (docs/design/guard.md §14, As built for
// file arguments).
func TestDecideFileArguments(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	data := filepath.Join(t.TempDir(), "data")
	snaps := filepath.Join(data, "guard")
	if err := os.MkdirAll(snaps, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snaps, "s.yaml"), []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// internal/ is a directory that holds files, as in a checkout; .aries/
	// and .claude/ are not there yet.
	if err := os.MkdirAll(filepath.Join(top, "internal"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(top, "internal", "x.go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(top, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	builtin := BuiltinPolicy()
	empty, err := Load([]byte("version: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := Load([]byte("version: 1\ndeny:\n  - path: [\"**/secrets/*\"]\n    fix: \"secrets are not to be changed\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	const unreadable = "unreadable"
	for _, tc := range []struct {
		cmd    string
		policy *Policy
		answer Answer
		rule   string
	}{
		// The snapshot, by every program whose arguments are read.
		{"cp x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"cp x SNAP", builtin, Deny, "builtin"},
		{"cp x SNAP/", builtin, Deny, "builtin"},
		{"cp -t SNAP x", builtin, Deny, "builtin"},
		{"cp -tSNAP x", builtin, Deny, "builtin"},
		{"cp --target-directory=SNAP x", builtin, Deny, "builtin"},
		{"cp --target SNAP x", builtin, Deny, "builtin"},
		{"cp -f -- x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"cp -S .bak x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"mv x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"mv SNAP/s.yaml x", builtin, Deny, "builtin"},
		{"mv DATA /tmp/elsewhere", builtin, Deny, "builtin"},
		{"rm SNAP/s.yaml", builtin, Deny, "builtin"},
		{"rm -rf SNAP", builtin, Deny, "builtin"},
		{"rm -rf DATA", builtin, Deny, "builtin"},
		{"rm -rf -- SNAP", builtin, Deny, "builtin"},
		{"rmdir SNAP", builtin, Deny, "builtin"},
		{"unlink SNAP/s.yaml", builtin, Deny, "builtin"},
		{"shred -n 1 -u SNAP/s.yaml", builtin, Deny, "builtin"},
		{"tee SNAP/s.yaml", builtin, Deny, "builtin"},
		{"tee -a SNAP/s.yaml", builtin, Deny, "builtin"},
		{"dd if=x of=SNAP/s.yaml", builtin, Deny, "builtin"},
		{"install x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"install -m 600 x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"install -d SNAP/sub", builtin, Deny, "builtin"},
		{"ln -s x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"ln SNAP/s.yaml x", builtin, Deny, "builtin"},
		{"ln -s SNAP linked", builtin, Deny, "builtin"},
		{"cp -l SNAP/s.yaml x", builtin, Deny, "builtin"},
		{"cp -rs DATA x", builtin, Deny, "builtin"},
		{"touch SNAP/s.yaml", builtin, Deny, "builtin"},
		{"touch -d 2026-01-01 SNAP/s.yaml", builtin, Deny, "builtin"},
		{"truncate -s 0 SNAP/s.yaml", builtin, Deny, "builtin"},
		{"chmod 644 SNAP/s.yaml", builtin, Deny, "builtin"},
		{"chmod -w SNAP/s.yaml", builtin, Deny, "builtin"},
		{"chmod -R u+w DATA", builtin, Deny, "builtin"},
		{"chmod --reference=x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"chown alice SNAP", builtin, Deny, "builtin"},
		{"chown -R alice:staff DATA", builtin, Deny, "builtin"},
		{"chgrp staff SNAP/s.yaml", builtin, Deny, "builtin"},
		{"sed -i s/a/b/ SNAP/s.yaml", builtin, Deny, "builtin"},
		{"sed -i.bak -e s/a/b/ SNAP/s.yaml", builtin, Deny, "builtin"},
		{"sed --in-place=.bak s/a/b/ SNAP/s.yaml", builtin, Deny, "builtin"},
		{"sed -ni p SNAP/s.yaml", builtin, Deny, "builtin"},
		{"find SNAP -delete", builtin, Deny, "builtin"},
		{"find DATA -name '*.yaml' -delete", builtin, Deny, "builtin"},
		{"find . -fprint SNAP/s.yaml", builtin, Deny, "builtin"},
		{"find . -name '*.tmp' -delete", builtin, Deny, "builtin"},
		{"find -name '*.tmp' -delete", builtin, Deny, "builtin"},
		{"find build -name '*.tmp' -delete", builtin, None, ""},
		{"find . -name '*.go'", builtin, None, ""},

		// Through wrappers, and after a cd.
		{"timeout 5 rm SNAP/s.yaml", builtin, Deny, "builtin"},
		{"env cp x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"command rm -f SNAP/s.yaml", builtin, Deny, "builtin"},
		{"nice -n 5 mv x SNAP/s.yaml", builtin, Deny, "builtin"},
		{"/bin/rm SNAP/s.yaml", builtin, Deny, "builtin"},
		{"sh -c 'mv x SNAP/s.yaml'", builtin, Deny, "builtin"},
		{"bash -c 'cp x SNAP/s.yaml'", builtin, Deny, "builtin"},
		{"xargs cp -t SNAP < list", builtin, Deny, "builtin"},
		{"find . -name x -exec cp {} SNAP/s.yaml \\;", builtin, Deny, "builtin"},
		{"scripts/leftovers.sh rm SNAP/s.yaml", p, Deny, "builtin"},
		{"go vet ./... && rm SNAP/s.yaml", p, Deny, "builtin"},
		{"cd /tmp && rm SNAP/s.yaml", builtin, Deny, "builtin"},
		{"cd /tmp && cp x SNAP/s.yaml", p, Deny, "builtin"},
		{"cd SNAP && rm s.yaml", p, Deny, unreadable},
		{"cd SNAP && cp x .", p, Deny, unreadable},
		{"cd /tmp && chmod 644 s.yaml", p, Deny, unreadable},

		// The policy file and the policy's path rules.
		{"cp x .aries/guard.yaml", builtin, Deny, "builtin"},
		{"cp x .aries/guard.yaml", p, Deny, "deny 11"},
		{"mv .aries/guard.yaml x", p, Deny, "deny 11"},
		{"rm .mcp.json", p, Deny, "deny 11"},
		{"rm -rf .claude", p, Deny, "deny 11"},
		{"rm -rf .aries", p, Deny, "deny 11"},
		{"rm -rf .aries", builtin, Deny, "builtin"},
		{"rm -rf TOP", p, Deny, "deny 11"},
		{"cp x .claude/", p, Deny, "deny 11"},
		{"cp -r x/.aries .", p, Deny, "deny 11"},
		{"cp -r x/. .", p, Deny, "deny 11"},
		{"cp -rT x .claude", p, Deny, "deny 11"},
		{"touch internal/release/keys.go", p, Deny, "deny 11"},
		{"chmod 600 .aries/guard.yaml", p, Deny, "deny 11"},
		{"ln -sf .aries/guard.yaml x", p, Deny, "deny 11"},
		{"ln -s x .mcp.json", p, Deny, "deny 11"},
		{"ln -s ../.aries/guard.yaml internal/x", p, Deny, "deny 11"},
		{"ln -s -t internal ../.mcp.json", p, Deny, "deny 11"},
		{"cp -s ../.aries/guard.yaml internal/x", p, Deny, "deny 11"},
		{"dd of=.mcp.json", p, Deny, "deny 11"},
		{"sh -c 'rm .mcp.json'", p, Deny, "deny 11"},
		{"cd internal && mv ../.mcp.json x", p, Deny, unreadable},

		// Reads of a protected path, and writes elsewhere, are as before.
		{"cat SNAP/s.yaml", p, Allow, ""},
		{"diff .aries/guard.yaml SNAP/s.yaml", p, Allow, ""},
		{"grep -n deny .claude/settings.json", p, Allow, ""},
		{"sed -n 1,20p .aries/guard.yaml", p, Allow, ""},
		{"cp .aries/guard.yaml /tmp/x", p, None, ""},
		{"cp SNAP/s.yaml x", p, Allow, ""},
		{"cp -r .claude x", p, Allow, ""},
		{"dd if=.aries/guard.yaml of=/dev/null", p, None, ""},
		{"ln -s x y", p, None, ""},
		{"rm -rf build", p, Allow, ""},
		{"rm -f x.go y.go", p, Allow, ""},
		{"mv a b", p, Allow, ""},
		{"mv x internal/", p, Allow, ""},
		{"cp -r foo .", p, None, ""},
		{"chmod +x scripts/x.sh", p, None, ""},
		{"chmod -R u+w scripts", p, None, ""},
		{"chmod -R u+w internal", p, Deny, "deny 11"},
		{"rm -rf internal/release", p, Deny, "deny 11"},
		{"touch x.go", p, Allow, ""},
		{"truncate -r .aries/guard.yaml x", p, None, ""},
		{"touch -r .aries/guard.yaml x", p, Allow, ""},
		{"install -m 755 x bin/x", p, None, ""},
		{"tee out.txt", p, None, ""},
		{"go test ./... | tee out.txt", p, None, ""},
		{"rm -rf DATA/other", p, None, ""},
		{"mv .mcp.json x", builtin, None, ""},
		{"cd internal && rm -rf /tmp/x", p, None, ""},

		// sed's scripts that write or run a command, and BSD's -I.
		{"sed -n 'w .aries/guard.yaml' x", p, Deny, unreadable},
		{"sed -n 's/a/b/w .mcp.json' x", p, Deny, unreadable},
		{"sed -n 's/a/b/gw .mcp.json' x", p, Deny, unreadable},
		{"sed -n '1e rm -rf .claude' x", p, Deny, unreadable},
		{"sed -n 's/a/rm x/e' x", p, Deny, unreadable},
		{"sed -n '/x/W out' x", p, Deny, unreadable},
		{"sed -n '/x/{p;w out\n}' x", p, Deny, unreadable},
		{"sed -n -e p -e 'w out' x", p, Deny, unreadable},
		{"sed -n --expression='w out' x", p, Deny, unreadable},
		{"sed -n -f script.sed x", p, Deny, unreadable},
		{"sed -n --file=script.sed x", p, Deny, unreadable},
		{"sed -n 'k' x", p, Deny, unreadable},
		{"sed -n 's/a/b' x", p, Deny, unreadable},
		{"sed -n -I.bak s/a/b/ .aries/guard.yaml", p, Deny, "deny 7"},
		{"sed -I.bak s/a/b/ SNAP/s.yaml", builtin, Deny, "builtin"},
		{"sed -I .bak s/a/b/ SNAP/s.yaml", builtin, Deny, "builtin"},
		{"sed -n '/error/p' x", p, Allow, ""},
		{"sed -n '1,/^$/p;$!N' x", p, Allow, ""},
		{"sed -n -e '/x/{p;q}' -e '$=' x", p, Allow, ""},
		{"sed -n 's/a/b/gp;s|c|d|2' x", p, Allow, ""},
		{"sed -n '\\,x,Ip' x", p, Allow, ""},
		{"sed -n '1r other' x", p, Allow, ""},
		{"sed -n '/^#/!{/x/b end\np}\n:end' x", p, Allow, ""},
		{"sed -n '$a\\\nwrite' x", p, Allow, ""},
		{"sed -n --sandbox 'w out' x", p, Allow, ""},

		// A destination a tree, a move or a symbolic link becomes.
		{"mv evil .aries", p, Deny, "deny 11"},
		{"cp -r evil .aries", p, Deny, "deny 11"},
		{"ln -s evil .aries", p, Deny, "deny 11"},
		{"ln -s evil/.aries .", p, Deny, "deny 11"},
		{"mv evil .claude", builtin, None, ""},
		{"mv evil DATA", builtin, None, ""},
		{"mv -T evil DATA", builtin, Deny, "builtin"},
		{"mv evil DATA/guard", builtin, Deny, "builtin"},
		{"mv evil empty", secrets, None, ""},
		{"mv x internal", p, Allow, ""},
		{"mv x .", p, None, ""},
		{"ln -s ../x internal", p, None, ""},
		{"cp -rT evil internal", p, Deny, "deny 11"},

		// find's options before its starting points, and -execdir.
		{"find -L SNAP -delete", builtin, Deny, "builtin"},
		{"find -H -O3 SNAP -delete", builtin, Deny, "builtin"},
		{"find -D tree SNAP -delete", builtin, Deny, "builtin"},
		{"cd / && find -L SNAP -delete", builtin, Deny, "builtin"},
		{"find SNAP -execdir rm s.yaml \\;", empty, Deny, unreadable},
		{"find SNAP -okdir rm s.yaml \\;", empty, Deny, unreadable},
		{"find . -exec rm {}.bak \\;", empty, Deny, unreadable},
		{"find SNAP -execdir rm SNAP/s.yaml \\;", builtin, Deny, "builtin"},
		{"find . -name x -execdir cat {} \\; && rm x", empty, None, ""},

		// A path rule that starts with a wildcard is held by the top alone.
		{"rm internal/a/secrets/b", secrets, Deny, "deny 1"},
		{"rm -rf internal", secrets, None, ""},
		{"rm -rf TOP", secrets, Deny, "deny 1"},

		// A file argument the guard cannot know before the command runs.
		{"rm $F", p, Deny, unreadable},
		{"cp x $D", p, Deny, unreadable},
		{"cp $OPTS x y", p, Deny, unreadable},
		{"rm *.tmp", p, Deny, unreadable},
		{"dd if=x of=$OUT", p, Deny, unreadable},
		{"git ls-files | xargs rm", p, Deny, unreadable},
		{"rm $F", builtin, None, ""},
	} {
		cmd := strings.NewReplacer("SNAP", snaps, "DATA", data, "TOP", top).Replace(tc.cmd)
		c := Call{Tool: "Bash", Command: cmd, Cwd: top, Top: top, Getenv: session, Protected: []string{snaps}}
		v := tc.policy.Decide(c, Headless)
		if v.Answer != tc.answer || v.Rule != tc.rule {
			t.Errorf("%q: %s (%s): %s; want %s (%s)", tc.cmd, v.Answer, v.Rule, v.Reason, tc.answer, tc.rule)
			continue
		}
		if v.Answer == Deny {
			checkReason(t, tc.cmd, v.Reason)
			if strings.Contains(v.Reason, snaps) || strings.Contains(v.Reason, top) {
				t.Errorf("%q: reason quotes a path of the command: %q", tc.cmd, v.Reason)
			}
		}
		if tc.rule == unreadable {
			if d := tc.policy.Decide(c, Desktop); d.Answer != Ask {
				t.Errorf("Desktop %q: %s (%s); want ask", tc.cmd, d.Answer, d.Rule)
			}
		}
	}
}

// A denial names what was refused: a removal is not called a write.
func TestDecideFileArgumentsReason(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	for _, tc := range []struct{ cmd, says string }{
		{"rm .mcp.json", "removing a file that matches `.mcp.json`"},
		{"rm -rf .aries", "removing a directory that holds `.aries/guard.yaml`"},
		{"rm -rf .aries", "fix: name the other files in it instead; "},
		{"mv .mcp.json x", "moving a file that matches `.mcp.json`"},
		{"cp x .mcp.json", "writing a file that matches `.mcp.json`"},
		{"ln -s .mcp.json x", "linking a file that matches `.mcp.json`"},
		{"chmod 600 .mcp.json", "changing the mode or owner of a file that matches `.mcp.json`"},
	} {
		v := p.Decide(bash(top, tc.cmd), Headless)
		if !strings.Contains(v.Reason, tc.says) {
			t.Errorf("%q: %q; want it to say %q", tc.cmd, v.Reason, tc.says)
		}
	}
}
