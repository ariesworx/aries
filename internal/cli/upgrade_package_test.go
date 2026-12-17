package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakePackages stands in for pkgutil's receipts and the process's user.
type fakePackages struct {
	owners map[string][]string // path to the ids of the packages listing it
	root   bool
	asked  []string
}

func (p *fakePackages) PkgOwners(_ context.Context, path string) []string {
	p.asked = append(p.asked, path)
	return p.owners[path]
}

func (p *fakePackages) Root() bool { return p.root }

// newPackagedUpgrade is newUpgrade for goos, with the binary at dir/name
// under a temporary directory, the variables vars (each value a
// directory under that one, by its name relative to it) and the probe p.
func newPackagedUpgrade(t *testing.T, goos, dir string, vars map[string]string, p *fakePackages) *upgradeFixture {
	t.Helper()
	f := newUpgrade(t, "v0.2.0", "v0.3.0", nil)
	top := t.TempDir()
	name := "aries"
	if goos == "windows" {
		name = "aries.exe"
	}
	exe := filepath.Join(top, filepath.FromSlash(dir), name)
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil { //nolint:gosec // test temp dir
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("aries v0.2.0"), 0o755); err != nil { //nolint:gosec // an executable fixture
		t.Fatal(err)
	}
	f.exe = exe
	f.gh.AddBinary(t, "aries", goos, "amd64", []byte("aries v0.3.0"))
	env := map[string]string{}
	for k, v := range vars {
		env[k] = filepath.Join(top, filepath.FromSlash(v))
	}
	f.env.Getenv = func(k string) string { return env[k] }
	f.env.Upgrader.Exe = exe
	f.env.Upgrader.GOOS = goos
	f.env.Upgrader.Packages = p
	return f
}

func TestUpgradePackagedInstall(t *testing.T) {
	t.Parallel()
	const pkgFix = "fix: download the new .pkg from "
	const msiFix = "fix: download the new .msi from "
	tests := []struct {
		name   string
		goos   string
		dir    string
		vars   map[string]string
		owned  bool // a macOS receipt lists the binary
		root   bool
		args   []string
		code   int
		stderr []string // empty: the command succeeds
		stdout string
	}{
		{name: "macOS package", goos: "darwin", dir: "usr/local/bin", owned: true, args: []string{"upgrade"},
			code: ExitFailure, stderr: []string{"installed by the macOS package com.example.aries", pkgFix, "sudo aries upgrade"}},
		{name: "macOS package, rollback", goos: "darwin", dir: "usr/local/bin", owned: true, args: []string{"upgrade", "--rollback"},
			code: ExitFailure, stderr: []string{"installed by the macOS package", pkgFix}},
		{name: "macOS package as root", goos: "darwin", dir: "usr/local/bin", owned: true, root: true, args: []string{"upgrade"},
			stdout: "upgraded v0.2.0 -> v0.3.0"},
		{name: "macOS package, check", goos: "darwin", dir: "usr/local/bin", owned: true, args: []string{"upgrade", "--check"},
			stdout: "run aries upgrade"},
		{name: "macOS, no receipt", goos: "darwin", dir: "usr/local/bin", args: []string{"upgrade"},
			stdout: "upgraded v0.2.0 -> v0.3.0"},
		{name: "Windows per-user .msi", goos: "windows", dir: "Local/Programs/Aries", vars: map[string]string{"LOCALAPPDATA": "Local"},
			args: []string{"upgrade"}, code: ExitFailure, stderr: []string{"installed by the Windows Installer package", msiFix}},
		{name: "Windows per-machine .msi", goos: "windows", dir: "PF/Aries", vars: map[string]string{"ProgramFiles": "PF"},
			args: []string{"upgrade"}, code: ExitFailure, stderr: []string{"installed by the Windows Installer package", msiFix}},
		{name: "Windows .msi as administrator", goos: "windows", dir: "Local/Programs/Aries", vars: map[string]string{"LOCALAPPDATA": "Local"},
			root: true, args: []string{"upgrade"}, code: ExitFailure, stderr: []string{msiFix}},
		{name: "Windows .msi, rollback", goos: "windows", dir: "Local/Programs/Aries", vars: map[string]string{"LOCALAPPDATA": "Local"},
			args: []string{"upgrade", "--rollback"}, code: ExitFailure, stderr: []string{msiFix}},
		{name: "Windows, from the zip", goos: "windows", dir: "Users/alice/bin", vars: map[string]string{"LOCALAPPDATA": "Local", "ProgramFiles": "PF"},
			args: []string{"upgrade"}, stdout: "upgraded v0.2.0 -> v0.3.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := &fakePackages{root: tt.root, owners: map[string][]string{}}
			f := newPackagedUpgrade(t, tt.goos, tt.dir, tt.vars, p)
			if tt.owned {
				p.owners[f.exe] = []string{"com.example.aries"}
			}
			code, out, errb := f.run(tt.args...)
			if code != tt.code || !strings.Contains(out, tt.stdout) {
				t.Fatalf("exit %d (want %d), stdout %q (want %q), stderr %q", code, tt.code, out, tt.stdout, errb)
			}
			for _, want := range tt.stderr {
				if !strings.Contains(errb, want) {
					t.Errorf("stderr %q, want %q", errb, want)
				}
			}
			if len(tt.stderr) == 0 {
				return
			}
			if got := f.exeHolds(t); got != "aries v0.2.0" {
				t.Errorf("refused upgrade left %q", got)
			}
			if _, err := os.Stat(f.exe + ".prev"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("refused upgrade left a .prev: %v", err)
			}
			if tt.goos != "darwin" && len(p.asked) > 0 {
				t.Errorf("pkgutil asked about %v off macOS", p.asked)
			}
		})
	}
}

// A Linux binary is never looked up in a receipt.
func TestUpgradeLinuxAsksNoReceipt(t *testing.T) {
	t.Parallel()
	p := &fakePackages{}
	f := newPackagedUpgrade(t, "linux", "usr/local/bin", nil, p)
	if code, _, errb := f.run("upgrade"); code != ExitOK {
		t.Fatalf("exit %d, %q", code, errb)
	}
	if len(p.asked) > 0 {
		t.Errorf("asked pkgutil about %v", p.asked)
	}
}

func TestMSIInstalled(t *testing.T) {
	t.Parallel()
	vars := map[string]string{
		"LOCALAPPDATA":      `C:\Users\alice\AppData\Local`,
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
	}
	getenv := func(k string) string { return vars[k] }
	tests := []struct {
		exe  string
		want bool
	}{
		{`C:\Users\alice\AppData\Local\Programs\Aries\aries.exe`, true},
		{`c:\users\ALICE\appdata\local\programs\aries\ARIES.EXE`, true},
		{`C:\Program Files\Aries\aries.exe`, true},
		{`C:\Program Files (x86)\Aries\aries.exe`, true},
		{`C:\Program Files\Aries\bin\aries.exe`, false},
		{`C:\Users\alice\AppData\Local\Programs\Aries2\aries.exe`, false},
		{`C:\Users\alice\bin\aries.exe`, false},
		{`C:\Users\alice\AppData\Local\aries.exe`, false},
	}
	for _, tt := range tests {
		if got := msiInstalled(getenv, tt.exe); got != tt.want {
			t.Errorf("msiInstalled(%q) = %v, want %v", tt.exe, got, tt.want)
		}
	}
	// An unset variable names no directory, so nothing is under it.
	if msiInstalled(func(string) string { return "" }, `\Programs\Aries\aries.exe`) {
		t.Error("an unset LOCALAPPDATA matched")
	}
}

func TestPkgIDs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		out  string
		want []string
	}{
		{"volume: /\npath: /usr/local/bin/aries\n", nil},
		{"volume: /\npath: /usr/local/bin/aries\n\npkgid: com.example.aries\npkg-version: 0.13.0\ninstall-time: 1700000000\nuid: 0\ngid: 0\nmode: 755\n",
			[]string{"com.example.aries"}},
		{"pkgid: a.b\npkg-version: 1\n\npkgid: c.d\n", []string{"a.b", "c.d"}},
		{"pkgid: \n", nil},
	}
	for _, tt := range tests {
		got := pkgIDs(tt.out)
		if strings.Join(got, ",") != strings.Join(tt.want, ",") {
			t.Errorf("pkgIDs(%q) = %q, want %q", tt.out, got, tt.want)
		}
	}
}
