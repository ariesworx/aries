package clienttest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestEveryConnectingPackageIsIsolated reads the module's tests: a
// package whose tests can make aries choose a key (they import the client,
// or something that connects with it) must call Isolate, which is what
// keeps them from the developer's ~/.ssh and ssh-agent.
func TestEveryConnectingPackageIsIsolated(t *testing.T) {
	t.Parallel()
	const module = `"github.com/ariesworx/aries/internal/`
	connects := []string{module + `client"`, module + `cli"`, module + `mcpserver"`, module + `board"`, module + `offline"`, module + `sextant"`}
	needs, has := map[string]string{}, map[string]bool{}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDir(root, path, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path) //nolint:gosec // this module's own tests
		if err != nil {
			return err
		}
		src, dir := string(b), filepath.Dir(path)
		// A package's own tests count too: client, cli, mcpserver, board.
		own := `"github.com/ariesworx/aries/` + filepath.ToSlash(strings.TrimPrefix(dir, root+string(filepath.Separator))) + `"`
		for _, imp := range connects {
			if strings.Contains(src, imp) || own == imp {
				needs[dir] = path
			}
		}
		if strings.Contains(src, "func TestMain(") && strings.Contains(src, "clienttest.Isolate()") {
			has[dir] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) < 5 {
		t.Fatalf("found %d packages whose tests connect (%v), want at least client, cli, mcpserver, board and e2e: the search is broken", len(needs), needs)
	}
	for dir, file := range needs {
		if !has[dir] {
			t.Errorf("%s has tests that can sign in (%s) and no TestMain that calls clienttest.Isolate: they could offer the developer's own keys", dir, filepath.Base(file))
		}
	}
}

// TestEveryTestIsParallelOrSaysWhyNot reads the module's tests: each
// begins with t.Parallel(), or with a comment that starts "Serial:" and
// gives the reason it cannot run beside another (CONTRIBUTING.md, "Tests
// run in parallel"). A test that says nothing is one nobody decided
// about.
func TestEveryTestIsParallelOrSaysWhyNot(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	parallel, serial := 0, 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDir(root, path, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Name.Name == "TestMain" {
				continue
			}
			params := fn.Type.Params.List
			if len(params) != 1 || len(params[0].Names) != 1 {
				continue // not a test: go vet says so
			}
			switch {
			case startsParallel(fn, params[0].Names[0].Name):
				parallel++
			case saysSerial(f, fn):
				serial++
			default:
				t.Errorf("%s: %s neither begins with %s.Parallel() nor says why not: begin it with a comment \"// Serial: the reason.\"",
					fset.Position(fn.Pos()), fn.Name.Name, params[0].Names[0].Name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if parallel < 500 || serial < 10 {
		t.Fatalf("found %d parallel tests and %d serial ones, want hundreds and tens: the search is broken", parallel, serial)
	}
}

// skipDir reports whether the walks of the module's tests leave out the
// directory at path, named name: git's, the spikes, test data, and at
// the top wt, where agents' worktrees of a main checkout are, whose
// tests are another branch's.
func skipDir(root, path, name string) bool {
	return name == ".git" || name == "spike" || name == "testdata" || path == filepath.Join(root, "wt")
}

// startsParallel reports whether fn's first statement is t.Parallel().
func startsParallel(fn *ast.FuncDecl, t string) bool {
	if len(fn.Body.List) == 0 {
		return false
	}
	stmt, ok := fn.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := stmt.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Parallel" {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == t
}

// saysSerial reports whether fn's body begins with a comment that starts
// "Serial:" and goes on to a reason.
func saysSerial(f *ast.File, fn *ast.FuncDecl) bool {
	end := fn.Body.Rbrace
	if len(fn.Body.List) > 0 {
		end = fn.Body.List[0].Pos()
	}
	for _, group := range f.Comments {
		if group.Pos() < fn.Body.Lbrace || group.Pos() > end {
			continue
		}
		reason, ok := strings.CutPrefix(group.Text(), "Serial:")
		return ok && len(strings.TrimSpace(reason)) >= 10
	}
	return false
}

func TestIsolate(t *testing.T) {
	// Serial: sets the process's environment (t.Setenv, Isolate).
	t.Setenv("HOME", "/somebody/else")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/somebody.sock")
	t.Setenv("ARIES_KEY_FILE", "/somebody/else/.ssh/id_ed25519")
	t.Setenv("ARIES_PRIVATE_KEY", "not a key, but set")
	t.Setenv("ARIES_DATA_DIR", "/somebody/else/data")
	t.Setenv("ARIES_NO_QUEUE", "1")
	restore := Isolate()
	home, err := os.UserHomeDir()
	if err != nil || home == "/somebody/else" {
		t.Fatalf("os.UserHomeDir() under Isolate = %q, %v; want a directory of the test's own", home, err)
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Errorf("the isolated home holds %v (%v), want it empty", entries, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".ssh")); !os.IsNotExist(err) {
		t.Errorf("the isolated home has a .ssh: %v", err)
	}
	// What a test queues goes to a directory of the test binary's own,
	// never to the outbox of whoever runs the tests.
	data := os.Getenv("ARIES_DATA_DIR")
	if st, err := os.Stat(data); err != nil || !st.IsDir() || data == "/somebody/else/data" || data == home { //nolint:gosec // the directory Isolate just made
		t.Errorf("ARIES_DATA_DIR under Isolate = %q (%v), want a directory of the test's own, apart from its home", data, err)
	}
	for _, k := range []string{"SSH_AUTH_SOCK", "ARIES_KEY_FILE", "ARIES_PRIVATE_KEY", "ARIES_KEY", "ARIES_NO_QUEUE", "CURSOR_CONVERSATION_ID", "CURSOR_AGENT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_REMOTE"} {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s = %q under Isolate, want it unset", k, v)
		}
	}
	restore()
	if got := os.Getenv("HOME"); got != "/somebody/else" {
		t.Errorf("HOME after restore = %q, want what it was", got)
	}
	if got := os.Getenv("SSH_AUTH_SOCK"); got != "/tmp/somebody.sock" {
		t.Errorf("SSH_AUTH_SOCK after restore = %q, want what it was", got)
	}
	if got := os.Getenv("ARIES_DATA_DIR"); got != "/somebody/else/data" {
		t.Errorf("ARIES_DATA_DIR after restore = %q, want what it was", got)
	}
	for _, dir := range []string{home, data} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) { //nolint:gosec // the directories Isolate made
			t.Errorf("%s is still there after restore: %v", dir, err)
		}
	}
}

// Under IsolateGit the git a test starts reads no configuration but the
// repository's own: not the one in the home directory of whoever runs the
// tests, and not one GIT_CONFIG_GLOBAL already named.
func TestIsolateGit(t *testing.T) {
	// Serial: sets the process's environment (t.Setenv, IsolateGit).
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	home := t.TempDir()
	theirs := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(theirs, []byte("[user]\n\tname = Somebody Else\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GIT_CONFIG_GLOBAL", theirs)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "")
	name := func() string {
		// git config exits 1 when the key is not set.
		cmd := exec.CommandContext(t.Context(), "git", "config", "--global", "--get", "user.name")
		cmd.Dir = home // not the checkout, whose own repository git would read first
		out, _ := cmd.Output()
		return strings.TrimSpace(string(out))
	}
	if got := name(); got != "Somebody Else" {
		t.Fatalf("git config --global user.name before IsolateGit = %q, want Somebody Else: the test's own setup is wrong", got)
	}
	restore := IsolateGit()
	if got := name(); got != "" {
		t.Errorf("git config --global user.name under IsolateGit = %q, want none", got)
	}
	if got := os.Getenv("GIT_CONFIG_NOSYSTEM"); got != "1" {
		t.Errorf("GIT_CONFIG_NOSYSTEM under IsolateGit = %q, want 1", got)
	}
	restore()
	if got := name(); got != "Somebody Else" {
		t.Errorf("git config --global user.name after restore = %q, want what it was", got)
	}
	if got := os.Getenv("GIT_CONFIG_NOSYSTEM"); got != "" {
		t.Errorf("GIT_CONFIG_NOSYSTEM after restore = %q, want what it was", got)
	}
}

// Under Isolate and IsolateGit the git a test starts still trusts the
// directories the user's own git trusts (safe.directory), and nothing
// else of that configuration: a checkout owned by another user, as a
// cloud worker's tests run as a user of their own, stays readable. The
// entries go after those already in GIT_CONFIG_COUNT, an empty value
// first, which resets what git reads from the files, then the list as
// git would read it from them; restore takes them away again. Each case
// runs under both functions.
func TestIsolateKeepsSafeDirectory(t *testing.T) {
	// Serial: sets the process's environment (t.Setenv, Isolate, IsolateGit).
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	const user = "[user]\n\tname = Somebody Else\n"
	for _, tc := range []struct {
		name     string
		global   string            // ~/.gitconfig, after user
		system   string            // the system file; none when empty
		files    map[string]string // more files in the home, by name
		noSystem string            // GIT_CONFIG_NOSYSTEM
		count    string            // GIT_CONFIG_COUNT before, with core.abbrev as entry 0 when "1"
		cmd      []string          // safe.directory values already in the command scope, after core.abbrev
		noGit    bool              // PATH holds no git
		// want is what is carried: nil for nothing, so GIT_CONFIG_COUNT
		// stays as it was, and otherwise the list after the reset, which
		// raises it by one more than the list's length.
		want func(home string) []string
	}{
		{name: "the command scope's own, after the files'",
			cmd: []string{"/srv/cmd"}, global: "[safe]\n\tdirectory = /srv/global\n",
			want: func(string) []string { return []string{"/srv/global", "/srv/cmd"} }},
		{name: "a reset in the command scope leaves none",
			cmd: []string{""}, global: "[safe]\n\tdirectory = /srv/global\n",
			want: func(string) []string { return []string{} }},
		{name: "a global list ending in a reset leaves none",
			system: "[safe]\n\tdirectory = /srv/system\n", global: "[safe]\n\tdirectory = /srv/global\n\tdirectory =\n",
			want: func(string) []string { return []string{} }},
		{name: "GIT_CONFIG_COUNT past its keys", count: "5",
			global: "[safe]\n\tdirectory = /srv/global\n", want: func(string) []string { return nil }},
		{name: "global, after a reset", count: "1",
			global: "[safe]\n\tdirectory = /dropped/by/the/reset\n\tdirectory =\n\tdirectory = /srv/checkout\n\tdirectory = *\n",
			want:   func(string) []string { return []string{"/srv/checkout", "*"} }},
		{name: "system, then global",
			system: "[safe]\n\tdirectory = /srv/system\n", global: "[safe]\n\tdirectory = /srv/global\n",
			want: func(string) []string { return []string{"/srv/system", "/srv/global"} }},
		{name: "GIT_CONFIG_NOSYSTEM leaves out the system's", noSystem: "yes",
			system: "[safe]\n\tdirectory = /srv/system\n", global: "[safe]\n\tdirectory = /srv/global\n",
			want: func(string) []string { return []string{"/srv/global"} }},
		{name: "a global reset drops the system's",
			system: "[safe]\n\tdirectory = /srv/system\n", global: "[safe]\n\tdirectory =\n\tdirectory = /srv/global\n",
			want: func(string) []string { return []string{"/srv/global"} }},
		{name: "an included file",
			global: "[include]\n\tpath = more.gitconfig\n", files: map[string]string{"more.gitconfig": "[safe]\n\tdirectory = /srv/included\n"},
			want: func(string) []string { return []string{"/srv/included"} }},
		{name: "a ~/ value, against the home it was read under",
			global: "[safe]\n\tdirectory = ~/src/app\n\tdirectory = ~\n",
			want:   func(home string) []string { return []string{home + "/src/app", home} }},
		{name: "a value with a newline stays one",
			global: "[safe]\n\tdirectory = \"/srv/a\\nb\"\n",
			want:   func(string) []string { return []string{"/srv/a\nb"} }},
		{name: "nothing trusted", want: func(string) []string { return nil }},
		{name: "GIT_CONFIG_COUNT not a count", count: "x",
			global: "[safe]\n\tdirectory = /srv/global\n", want: func(string) []string { return nil }},
		{name: "no git on PATH", noGit: true,
			global: "[safe]\n\tdirectory = /srv/global\n", want: func(string) []string { return nil }},
	} {
		for _, iso := range []struct {
			name string
			fn   func() func()
		}{{"Isolate", Isolate}, {"IsolateGit", IsolateGit}} {
			t.Run(tc.name+"/"+iso.name, func(t *testing.T) {
				// Serial: sets the process's environment, as its parent does.
				home := gitHome(t, user+tc.global, tc.system, tc.files, tc.noSystem, tc.count, tc.cmd)
				if tc.noGit {
					t.Setenv("PATH", t.TempDir())
				}
				before := os.Getenv("GIT_CONFIG_COUNT")
				restore := once(iso.fn())
				t.Cleanup(restore) // a failure or panic below still restores
				want := tc.want(home)
				rise := 0
				if want != nil {
					rise = 1 + len(want)
				}
				if b, _ := strconv.Atoi(before); before != "x" {
					if got := os.Getenv("GIT_CONFIG_COUNT"); got != strconv.Itoa(b+rise) && (rise > 0 || got != before) {
						t.Errorf("GIT_CONFIG_COUNT under %s = %q, want %d (it was %q)", iso.name, got, b+rise, before)
					}
				}
				got := carried(t, before)
				if strings.Join(got, "\x00") != strings.Join(want, "\x00") || len(got) != len(want) {
					t.Errorf("safe.directory entries under %s = %q, want %q", iso.name, got, want)
				}
				if want != nil {
					if got := gitTrusts(t, home); strings.Join(got, "\x00") != strings.Join(want, "\x00") {
						t.Errorf("git trusts %q under %s, want %q", got, iso.name, want)
					}
				}
				if !tc.noGit {
					if got := gitGet(t, home, "user.name"); got != "" {
						t.Errorf("user.name under %s = %q, want none of the user's own configuration", iso.name, got)
					}
				}
				if tc.count == "1" && !tc.noGit {
					if got := gitGet(t, home, "core.abbrev"); got != "12" {
						t.Errorf("core.abbrev under %s = %q, want the GIT_CONFIG_COUNT entry already there kept", iso.name, got)
					}
				}
				restore()
				if got := os.Getenv("GIT_CONFIG_COUNT"); got != before {
					t.Errorf("GIT_CONFIG_COUNT after restore = %q, want %q", got, before)
				}
				for i := 1 + len(tc.cmd); i < 8; i++ {
					for _, k := range []string{"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"} {
						if v, ok := os.LookupEnv(k + strconv.Itoa(i)); ok {
							t.Errorf("%s%d = %q after restore, want it unset", k, i, v)
						}
					}
				}
				if isolations != 0 {
					t.Errorf("isolations = %d after restore, want 0", isolations)
				}
			})
		}
	}
}

// Isolate then IsolateGit, as several packages' TestMain call them, add
// the entries once: the second reads none, so the system's are not put
// again after a global reset that dropped them.
func TestIsolateThenIsolateGitCarryOnce(t *testing.T) {
	// Serial: sets the process's environment (t.Setenv, Isolate, IsolateGit).
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	gitHome(t, "[safe]\n\tdirectory =\n\tdirectory = /srv/global\n", "[safe]\n\tdirectory = /srv/system\n", nil, "", "", nil)
	restore := once(Isolate())
	t.Cleanup(restore)
	restoreGit := once(IsolateGit())
	t.Cleanup(restoreGit)
	if got := carried(t, ""); len(got) != 1 || got[0] != "/srv/global" {
		t.Errorf("safe.directory entries under Isolate and IsolateGit = %q, want only /srv/global", got)
	}
	restoreGit()
	restore()
	if v, ok := os.LookupEnv("GIT_CONFIG_COUNT"); ok || isolations != 0 {
		t.Errorf("after both restores GIT_CONFIG_COUNT = %q (set %v), isolations %d; want unset and 0", v, ok, isolations)
	}
}

// once is restore, run the first time it is called only, so that a
// test can both call it and leave it to t.Cleanup.
func once(restore func()) func() {
	var done bool
	return func() {
		if !done {
			done = true
			restore()
		}
	}
}

// gitHome gives the test a home whose .gitconfig is global, files beside
// it, a system file holding system (the null device when empty), and
// GIT_CONFIG_NOSYSTEM and GIT_CONFIG_COUNT as given, with core.abbrev=12
// as entry 0 when count is "1", then a safe.directory entry for each of
// cmd, with the count raised to match, and no other entry: a cloud
// session sets entries of its own. It returns the home.
func gitHome(t *testing.T, global, system string, files map[string]string, noSystem, count string, cmd []string) string {
	t.Helper()
	home := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if global != "" {
		write(".gitconfig", global)
	}
	for name, text := range files {
		write(name, text)
	}
	sys := os.DevNull
	if system != "" {
		write("system.gitconfig", system)
		sys = filepath.Join(home, "system.gitconfig")
	}
	set := func(k, v string) {
		t.Setenv(k, v)
		if v == "" {
			_ = os.Unsetenv(k)
		}
	}
	set("HOME", home)
	set("USERPROFILE", home)
	set("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	set("GIT_CONFIG_GLOBAL", "") // ~/.gitconfig, as a person has it
	set("GIT_CONFIG_SYSTEM", sys)
	set("GIT_CONFIG_NOSYSTEM", noSystem)
	base := 0
	if count == "1" {
		base = 1
	}
	if len(cmd) > 0 {
		count = strconv.Itoa(base + len(cmd))
	}
	set("GIT_CONFIG_COUNT", count)
	for i := range 8 {
		key, value := "", ""
		if i == 0 && base == 1 {
			key, value = "core.abbrev", "12"
		}
		set("GIT_CONFIG_KEY_"+strconv.Itoa(i), key)
		set("GIT_CONFIG_VALUE_"+strconv.Itoa(i), value)
	}
	for j, v := range cmd {
		t.Setenv("GIT_CONFIG_KEY_"+strconv.Itoa(base+j), "safe.directory")
		t.Setenv("GIT_CONFIG_VALUE_"+strconv.Itoa(base+j), v) // an empty value too: a reset
	}
	return home
}

// carried is the safe.directory values in the environment's
// GIT_CONFIG_COUNT entries past the count the test began with, after the
// empty value that must come first; nil when there are none.
func carried(t *testing.T, before string) []string {
	t.Helper()
	from, _ := strconv.Atoi(before)
	n, err := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	if err != nil || n <= from {
		return nil
	}
	var got []string
	for i := from; i < n; i++ {
		if k := os.Getenv("GIT_CONFIG_KEY_" + strconv.Itoa(i)); k != "safe.directory" {
			t.Errorf("GIT_CONFIG_KEY_%d = %q, want safe.directory", i, k)
		}
		got = append(got, os.Getenv("GIT_CONFIG_VALUE_"+strconv.Itoa(i)))
	}
	if got[0] != "" {
		t.Errorf("the first entry carried is %q, want the empty value that resets the files' list", got[0])
	}
	return got[1:]
}

// gitTrusts is the directories git trusts, as it reads safe.directory
// from home (not the checkout, whose own repository git would read
// first): every value in order, from the last empty one on.
func gitTrusts(t *testing.T, home string) []string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "config", "-z", "--get-all", "safe.directory")
	cmd.Dir = home
	out, _ := cmd.Output() // git config exits 1 when the key is not set
	if len(out) == 0 {
		return nil
	}
	vs := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := len(vs) - 1; i >= 0; i-- {
		if vs[i] == "" {
			return vs[i+1:]
		}
	}
	return vs
}

// gitGet is every value git reads for key, one a line, from home.
func gitGet(t *testing.T, home, key string) string {
	t.Helper()
	// git config exits 1 when the key is not set.
	cmd := exec.CommandContext(t.Context(), "git", "config", "--get-all", key) //nolint:gosec // key is one of the test's literals
	cmd.Dir = home
	out, _ := cmd.Output()
	return strings.TrimSuffix(string(out), "\n")
}

// DeadPort fails every connection and keeps its port to itself until the
// test ends: what a closed port does not do.
func TestDeadPort(t *testing.T) {
	t.Parallel()
	var addr string
	t.Run("held", func(t *testing.T) {
		addr = DeadPort(t)
		for range 3 {
			c, err := net.Dial("tcp", addr)
			if err != nil {
				continue // refused is a failure too
			}
			_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
			if n, err := c.Read(make([]byte, 1)); err == nil || n != 0 {
				t.Errorf("read %d bytes, err %v: want a failure", n, err)
			}
			_ = c.Close()
		}
		if l, err := net.Listen("tcp", addr); err == nil {
			_ = l.Close()
			t.Errorf("another listener took %s while the test ran", addr)
		}
	})
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the port is still held after the test: %v", err)
	}
	_ = l.Close()
}

// SilentPort accepts and never answers while the test runs, and resets
// the connections waiting in its backlog when it ends.
func TestSilentPort(t *testing.T) {
	t.Parallel()
	var c net.Conn
	t.Run("open", func(t *testing.T) {
		var err error
		if c, err = net.Dial("tcp", SilentPort(t)); err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		if n, err := c.Read(make([]byte, 1)); n != 0 || !isTimeout(err) {
			t.Fatalf("read %d bytes, err %v: want a timeout, as the port never answers", n, err)
		}
	})
	defer func() { _ = c.Close() }()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatalf("the connection was not ended when the test ended: %v", err)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}
