package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// git's subcommands that change the work tree at paths their arguments
// name are checked as cp's and rm's are: the protected and denied paths,
// and a directory that holds one, through -C, wrappers and xargs; a
// pathspec the guard cannot read is unreadable (docs/design/guard.md
// §14, As built for git's paths).
func TestDecideGitFileArguments(t *testing.T) {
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
	for _, d := range []string{"internal", "docs"} {
		if err := os.MkdirAll(filepath.Join(top, d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(top, d, "x.go"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	builtin := BuiltinPolicy()
	const unreadable = "unreadable"
	for _, tc := range []struct {
		cmd    string
		policy *Policy
		answer Answer
		rule   string
	}{
		// git rm.
		{"git rm .mcp.json", p, Deny, "deny 11"},
		{"git rm -f -- .aries/guard.yaml", p, Deny, "deny 11"},
		{"git rm -r .claude", p, Deny, "deny 11"},
		{"git rm -r .aries", builtin, Deny, "builtin"},
		{"git rm -rq internal", p, Deny, "deny 11"},
		{"git rm --cached .mcp.json", p, Allow, ""},
		{"git rm -n .mcp.json", p, Allow, ""},
		{"git rm --dry-run .mcp.json", p, Allow, ""},
		{"git rm x.go", p, Allow, ""},
		{"git rm -r docs", p, Allow, ""},
		{"git -C SNAP rm s.yaml", builtin, Deny, "builtin"},
		{"git -C DATA -C guard rm s.yaml", builtin, Deny, "builtin"},
		{"git -C internal rm ../.mcp.json", p, Deny, "deny 11"},
		{"git -C internal rm x.go", p, Allow, ""},

		// git mv: the sources and the destination, as mv's.
		{"git mv .mcp.json x", p, Deny, "deny 11"},
		{"git mv x .mcp.json", p, Deny, "deny 11"},
		{"git mv -f evil .aries", p, Deny, "deny 11"},
		{"git mv x internal/release/keys.go", p, Deny, "deny 11"},
		{"git mv -n .mcp.json x", p, Allow, ""},
		{"git mv a.go b.go", p, Allow, ""},
		{"git mv a.go docs", p, Allow, ""},

		// git checkout with paths, and with a word that may be a branch.
		{"git checkout -- .aries/guard.yaml", p, Deny, "deny 11"},
		{"git checkout HEAD~3 -- .mcp.json", p, Deny, "deny 11"},
		{"git checkout HEAD~3 .mcp.json", p, Deny, "deny 11"},
		{"git checkout .", p, Deny, "deny 11"},
		{"git checkout -- .", p, Deny, "deny 11"},
		{"git checkout -f -- .claude", p, Deny, "deny 11"},
		{"git checkout -p -- .mcp.json", p, Deny, "deny 11"},
		{"git checkout main -- internal/x.go", p, Allow, ""},
		{"git checkout main", p, Allow, ""},
		{"git checkout -b feature/x origin/main", p, Allow, ""},
		{"git checkout -B .mcp.json", p, Allow, ""},
		{"git checkout --orphan .mcp.json", p, Allow, ""},
		{"git checkout -- docs", p, Allow, ""},

		// git restore.
		{"git restore .aries/guard.yaml", p, Deny, "deny 11"},
		{"git restore --source=HEAD~2 -- .mcp.json", p, Deny, "deny 11"},
		{"git restore -s HEAD~2 .mcp.json", p, Deny, "deny 11"},
		{"git restore -W -S .mcp.json", p, Deny, "deny 11"},
		{"git restore --staged --worktree .mcp.json", p, Deny, "deny 11"},
		{"git restore .", p, Deny, "deny 11"},
		{"git restore --staged .mcp.json", p, Allow, ""},
		{"git restore -S .mcp.json", p, Allow, ""},
		{"git restore internal/x.go", p, Allow, ""},
		{"git restore --source main docs", p, Allow, ""},

		// git clean, with no pathspec the directory git runs in.
		{"git clean -fdx", p, Deny, "deny 11"},
		{"git clean -fd -- .claude", p, Deny, "deny 11"},
		{"git clean -f -e '*.go' .mcp.json", p, Deny, "deny 11"},
		{"git clean -fdx -n", p, Allow, ""},
		{"git clean -fd docs", p, Allow, ""},
		{"git -C docs clean -fd", p, Allow, ""},
		{"git -C SNAP clean -f", builtin, Deny, "builtin"},

		// git checkout-index, git merge-file, git worktree remove and move.
		{"git checkout-index -f -- .mcp.json", p, Deny, "deny 11"},
		{"git checkout-index -a -f", p, Deny, "deny 11"},
		{"git checkout-index -f internal/x.go", p, Allow, ""},
		{"git merge-file .mcp.json base other", p, Deny, "deny 11"},
		{"git merge-file -p .mcp.json base other", p, Allow, ""},
		{"git merge-file a.go base other", p, Allow, ""},
		{"git worktree remove SNAP", builtin, Deny, "builtin"},
		{"git worktree remove --force DATA", builtin, Deny, "builtin"},
		{"git worktree move DATA /tmp/elsewhere", builtin, Deny, "builtin"},
		{"git worktree remove ../other", p, Allow, ""},
		{"git worktree add ../other", p, Allow, ""},

		// git apply and git am: the patch names its paths.
		{"git apply x.patch", p, Deny, unreadable},
		{"git apply --index x.patch", p, Deny, unreadable},
		{"git apply --directory=sub x.patch", p, Deny, unreadable},
		{"git am x.mbox", p, Deny, unreadable},
		{"git apply -R x.patch", p, Deny, unreadable},
		{"git apply --check --apply x.patch", p, Deny, unreadable},
		{"git apply --cached x.patch", p, Allow, ""},
		{"git apply --check x.patch", p, Allow, ""},
		{"git apply --stat --numstat x.patch", p, Allow, ""},
		{"git apply --summary x.patch", p, Allow, ""},

		// Pathspecs: magic and words not known are unreadable; a glob is its
		// leading directory.
		{"git rm ':(top).mcp.json'", p, Deny, unreadable},
		{"git checkout -- ':!x'", p, Deny, unreadable},
		{"git restore :/", p, Deny, unreadable},
		{"git rm --pathspec-from-file=list", p, Deny, unreadable},
		{"git restore --pathspec-from-file list", p, Deny, unreadable},
		{"git rm $F", p, Deny, unreadable},
		{"git --icase-pathspecs rm x.go", p, Deny, unreadable},
		{"git rm '*.json'", p, Deny, "deny 11"},
		{"git checkout -- '.c*'", p, Deny, "deny 11"},
		{"git checkout -- 'docs/*.go'", p, Allow, ""},
		{"git rm -r 'docs/x*'", p, Allow, ""},
		{"git rm -r 'internal/x*'", p, Deny, "deny 11"},
		{"git --literal-pathspecs rm 'x*.go'", p, Allow, ""},
		{"git --glob-pathspecs rm 'docs/**/*.go'", p, Allow, ""},
		{"git -c core.ignoreCase=true rm .MCP.JSON", p, Deny, unreadable},
		{"GIT_ICASE_PATHSPECS=1 git rm .MCP.JSON", p, Deny, unreadable},
		{"env GIT_ICASE_PATHSPECS=1 git rm .MCP.JSON", p, Deny, unreadable},
		{"export GIT_ICASE_PATHSPECS=1 && git rm .MCP.JSON", p, Deny, unreadable},
		{"GIT_WORK_TREE=/tmp git rm x.go", p, Deny, unreadable},
		{"GIT_DIR=/tmp/x/.git git checkout -- x.go", p, Deny, unreadable},

		// Through wrappers and xargs.
		{"env git rm .mcp.json", p, Deny, "deny 11"},
		{"sh -c 'git checkout -- .aries/guard.yaml'", p, Deny, "deny 11"},
		{"timeout 5 git -C SNAP rm s.yaml", builtin, Deny, "builtin"},
		{"git ls-files | xargs git rm", p, Deny, unreadable},
		{"cd internal && git rm ../.mcp.json", p, Deny, unreadable},

		// Out of scope: whole-tree changes from a commit, and the index.
		{"git switch main", p, Allow, ""},
		{"git reset --hard origin/main", p, Allow, ""},
		{"git reset HEAD .mcp.json", p, Allow, ""},
		{"git merge origin/main", p, Allow, ""},
		{"git stash pop", p, Allow, ""},
		{"git status", p, Allow, ""},
	} {
		cmd := strings.NewReplacer("SNAP", snaps, "DATA", data).Replace(tc.cmd)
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

// A denial of git's paths says what git would do to them.
func TestDecideGitFileArgumentsReason(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	for _, tc := range []struct{ cmd, says string }{
		{"git rm .mcp.json", "removing a file that matches `.mcp.json`"},
		{"git mv .mcp.json x", "moving a file that matches `.mcp.json`"},
		{"git checkout -- .mcp.json", "writing a file that matches `.mcp.json`"},
		{"git checkout .", "writing a directory that holds `"},
		{"git clean -fd", "removing a directory that holds `"},
	} {
		v := p.Decide(bash(top, tc.cmd), Headless)
		if !strings.Contains(v.Reason, tc.says) {
			t.Errorf("%q: %q; want it to say %q", tc.cmd, v.Reason, tc.says)
		}
	}
}
