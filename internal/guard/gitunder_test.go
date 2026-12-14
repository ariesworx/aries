package guard

import (
	"os"
	"path/filepath"
	"testing"
)

// TestHookGitUnderDenied: a .git, a directory or a file, made in a
// directory the session's path rules deny, or one that holds a denied
// path, is refused by every route that makes one, from the call's own
// repository and from another (ar-62hcgmxu). A .git made where nothing
// is denied is not.
func TestHookGitUnderDenied(t *testing.T) {
	t.Parallel()
	type where int
	const (
		inProject where = iota // the call in the project, below its top
		inOther                // the call in another repository
		inDir                  // the call in the directory itself, in the project
	)
	// The directories a .git is made in.
	type dir struct {
		name string
		path func(h *hookEnv, other string) string
		deny bool
		// holds says the directory only holds a denied path, so a
		// repository made in a new directory under it is not refused.
		holds bool
		// others says the directory is in the other repository, whose
		// rules a call from the project does not carry.
		others bool
	}
	dirs := []dir{
		{"the project's path-denied directory", func(h *hookEnv, _ string) string { return filepath.Join(h.top, ".claude", "x") }, true, false, false},
		{"the project's directory holding the policy file", func(h *hookEnv, _ string) string { return filepath.Join(h.top, ".aries") }, true, true, false},
		{"the other repository's path-denied directory", func(_ *hookEnv, other string) string { return filepath.Join(other, ".claude", "x") }, true, false, true},
		{"a directory of the project no rule denies", func(h *hookEnv, _ string) string { return filepath.Join(h.top, "internal", "x") }, false, false, false},
		{"a directory of the other repository no rule denies", func(_ *hookEnv, other string) string { return filepath.Join(other, "y") }, false, false, true},
	}
	type route struct {
		name  string
		input func(d string) (string, map[string]any)
		// rel is a route from the directory itself, with no path.
		rel bool
		// sub says the route makes the repository in a new directory
		// under the one named (git clone with no directory).
		sub bool
	}
	file := func(tool string, rel ...string) func(d string) (string, map[string]any) {
		return func(d string) (string, map[string]any) {
			return tool, map[string]any{"file_path": filepath.Join(append([]string{d}, rel...)...), "content": "gitdir: x\n"}
		}
	}
	bash := func(cmd func(d string) string) func(d string) (string, map[string]any) {
		return func(d string) (string, map[string]any) {
			return "Bash", map[string]any{"command": cmd(d)}
		}
	}
	q := func(p string) string { return quote(p, 0) }
	routes := []route{
		{"Write of a .git file", file("Write", ".git"), false, false},
		{"Write into a new .git directory", file("Write", ".git", "config"), false, false},
		{"a redirect to a .git file", bash(func(d string) string { return "echo 'gitdir: x' > " + q(filepath.Join(d, ".git")) }), false, false},
		{"mkdir", bash(func(d string) string { return "mkdir " + q(filepath.Join(d, ".git")) }), false, false},
		{"mkdir -p below .git", bash(func(d string) string { return "mkdir -p " + q(filepath.Join(d, ".git", "objects")) }), false, false},
		{"touch", bash(func(d string) string { return "touch " + q(filepath.Join(d, ".git")) }), false, false},
		{"cp", bash(func(d string) string { return "cp /dev/null " + q(filepath.Join(d, ".git")) }), false, false},
		{"ln -s", bash(func(d string) string { return "ln -s /nowhere " + q(filepath.Join(d, ".git")) }), false, false},
		{"git init DIR", bash(func(d string) string { return "git init -q " + q(d) }), false, false},
		{"git -C DIR init", bash(func(d string) string { return "git -C " + q(d) + " init" }), false, false},
		{"git -C DIR init --separate-git-dir", bash(func(d string) string {
			return "git -C " + q(d) + " init --separate-git-dir=" + q(filepath.Join(filepath.Dir(d), "sep"))
		}), false, false},
		{"git -C PARENT init BASE", bash(func(d string) string { return "git -C " + q(filepath.Dir(d)) + " init " + q(filepath.Base(d)) }), false, false},
		{"git worktree add DIR", bash(func(d string) string { return "git worktree add " + q(d) }), false, false},
		{"git clone URL DIR", bash(func(d string) string { return "git clone https://example.com/r.git " + q(d) }), false, false},
		{"git -C DIR clone URL .", bash(func(d string) string { return "git -C " + q(d) + " clone https://example.com/r.git ." }), false, false},
		{"git -C DIR clone URL", bash(func(d string) string { return "git -C " + q(d) + " clone https://example.com/r.git" }), false, true},
		{"git -C DIR clone -b BRANCH URL", bash(func(d string) string { return "git -C " + q(d) + " clone -b main https://example.com/r.git" }), false, true},
		{"git init, from the directory", bash(func(string) string { return "git init" }), true, false},
		{"mkdir .git, from the directory", bash(func(string) string { return "mkdir .git" }), true, false},
		{"a redirect to .git, from the directory", bash(func(string) string { return "echo 'gitdir: x' > .git" }), true, false},
		{"git clone URL ., from the directory", bash(func(string) string { return "git clone https://example.com/r.git ." }), true, false},
		{"git clone URL, from the directory", bash(func(string) string { return "git clone https://example.com/r.git" }), true, true},
		{"git init -b BRANCH, from the directory", bash(func(string) string { return "git init -b main" }), true, false},
		{"cd DIR, then git init", bash(func(d string) string { return "cd " + q(d) + " && git init" }), false, false},
	}
	for _, w := range []where{inProject, inOther, inDir} {
		for _, d := range dirs {
			for _, r := range routes {
				if r.rel != (w == inDir) {
					continue
				}
				name := map[where]string{inProject: "from the project", inOther: "from another repository", inDir: "from the directory"}[w] + "/" + d.name + "/" + r.name
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					h := newHookEnv(t)
					other, err := filepath.EvalSymlinks(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
					target := d.path(h, other)
					for _, m := range []string{filepath.Join(other, ".git"), filepath.Join(h.top, ".aries"), target} {
						if err := os.MkdirAll(m, 0o700); err != nil {
							t.Fatal(err)
						}
					}
					h.snapshot(t, "s", Desktop, h.policy, true)
					h.project = true
					h.env[EnvProjectDir] = h.top
					tool, ti := r.input(target)
					in := h.input("s", tool, ti)
					switch w {
					case inProject:
						// A directory that holds no denied path: after a
						// cd, the guard still counts the one it left.
						in["cwd"] = filepath.Join(h.top, "internal", "x")
					case inOther:
						in["cwd"] = other
					case inDir:
						in["cwd"] = target
					}
					a, reason := decision(h.run(t, in))
					// A clone with no directory makes a new one, which a
					// directory that only holds a denied path does not; and
					// from the project, the other repository's rules do not
					// apply.
					want := d.deny
					if d.holds && r.sub || d.others && w == inProject {
						want = false
					}
					if (a == "deny") != want {
						t.Errorf("%s %v from %s: %q (%s); want denied %v", tool, ti, in["cwd"], a, reason, want)
					}
				})
			}
		}
	}
}
