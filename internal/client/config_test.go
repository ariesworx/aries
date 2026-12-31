package client

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

const (
	testProject = "6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
	testFpr     = "SHA256:et6CqkKsyU2BxzA7Ws+V18rXrtM9Gj6dk1/m0C5TqvU"
)

func TestParseConfig(t *testing.T) {
	t.Parallel()
	good := "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"
	tests := []struct {
		name string
		in   string
		err  string
	}{
		{name: "minimal", in: good},
		{name: "full", in: good + "  port: 2222\n  user: tracker\nkey: ~/.ssh/id_ed25519\n"},
		{name: "no project", in: strings.Replace(good, "project: "+testProject+"\n", "", 1), err: "project"},
		{name: "uppercase uuid", in: strings.Replace(good, testProject, strings.ToUpper(testProject), 1), err: "project"},
		{name: "short fingerprint", in: strings.Replace(good, testFpr, "SHA256:abc", 1), err: "host_key"},
		{name: "md5 fingerprint", in: strings.Replace(good, testFpr, "MD5:aa:bb", 1), err: "host_key"},
		{name: "option as host", in: strings.Replace(good, "aries.example.com", "-oProxyCommand=x", 1), err: "server.host"},
		{name: "bad port", in: good + "  port: 70000\n", err: "server.port"},
		{name: "bad user", in: good + "  user: Root!\n", err: "server.user"},
		{name: "empty", in: "", err: "project"},
		{name: "an https server", in: "project: " + testProject + "\nserver:\n  url: https://aries.example.com:8443\n"},
		{name: "an https server by address", in: "project: " + testProject + "\nserver:\n  url: https://[2001:db8::1]\n"},
		// A cloned file's host reaches commands a fix names: one that is no
		// host name is refused.
		{name: "a command in the URL's host", in: "project: " + testProject + "\nserver:\n  url: https://a$(id);b.example.com\n", err: "server.url's host"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := ParseConfig([]byte(tc.in))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("got %v, want error containing %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.Server.Port == 0 || c.Server.User == "" {
				t.Fatalf("defaults not filled: %+v", c)
			}
		})
	}
}

// A key this aries does not know is ignored and listed, at whatever
// depth, so that a key a newer aries reads does not stop an older one
// sharing the committed file; one it knows is still held to its rules.
func TestParseConfigUnknownKeys(t *testing.T) {
	t.Parallel()
	good := "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"
	tests := []struct {
		name string
		in   string
		want []string
		err  string
	}{
		{name: "none", in: good},
		{name: "top level", in: good + "colour: blue\n", want: []string{"colour"}},
		{name: "under server", in: good + "  token_endpoint: https://aries.example.com/token\n", want: []string{"server.token_endpoint"}},
		// No field takes a command, so one in the file is ignored, never run.
		{name: "under iap", in: good + "  iap:\n    project: example-project\n    zone: us-central1-a\n    instance: aries-1\n    command: sh\n",
			want: []string{"server.iap.command"}},
		{name: "a mapping is one key", in: good + "transport:\n  kind: https\n  url: https://aries.example.com\n",
			want: []string{"transport"}},
		{name: "in the file's order", in: "zeta: 1\n" + good + "alpha: 2\n", want: []string{"zeta", "alpha"}},
		{name: "a known key is still checked", in: good + "  port: 70000\ncolour: blue\n", err: "server.port"},
		{name: "a known key of the wrong type", in: good + "  port: [1]\ncolour: blue\n", err: "cannot unmarshal"},
		// The forge is read where a command needs it (forge.Resolve): a
		// kind a newer aries knows, or a url it would refuse, does not
		// stop this one reaching the server.
		{name: "the forge", in: good + "forge:\n  kind: github\n  url: https://git.example.com\n"},
		{name: "a forge kind not known", in: good + "forge:\n  kind: gitlab\n"},
		{name: "under forge", in: good + "forge:\n  kind: github\n  token: x\n", want: []string{"forge.token"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, err := ParseConfig([]byte(tc.in))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("ParseConfig(%q) error = %v, want one naming %q", tc.in, err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseConfig(%q) = %v", tc.in, err)
			}
			if !slices.Equal(c.Unknown, tc.want) {
				t.Errorf("ParseConfig(%q).Unknown = %q, want %q", tc.in, c.Unknown, tc.want)
			}
		})
	}
}

// The warning names each unknown key, escaped, and says what to do; a
// config with none has no warning.
func TestConfigWarning(t *testing.T) {
	t.Parallel()
	if w := (&Config{}).Warning(); w != "" {
		t.Errorf("Warning() with no unknown key = %q, want \"\"", w)
	}
	c := &Config{Unknown: []string{"server.token_endpoint", "evil\u202e\x1b[31m"}}
	w := c.Warning()
	for _, want := range []string{ConfigFile, "server.token_endpoint", "ignored", "aries upgrade"} {
		if !strings.Contains(w, want) {
			t.Errorf("Warning() = %q, want it to hold %q", w, want)
		}
	}
	if strings.ContainsAny(w, "\u202e\x1b") {
		t.Errorf("Warning() = %q holds a control or bidi character from the file", w)
	}
	// However many keys the file has, the line names five and counts the
	// rest, each cut to a length a key has.
	c = &Config{Unknown: []string{"a", "b", "c", "d", "e", "f", strings.Repeat("g", 1000)}}
	w = c.Warning()
	if !strings.Contains(w, `ignored: "a", "b", "c", "d", "e" and 2 more;`) || len(w) > 300 {
		t.Errorf("Warning() with 7 unknown keys = %q, want the first five and 2 more, in at most 300 bytes", w)
	}
	c = &Config{Unknown: []string{strings.Repeat("k", 1000)}}
	if w = c.Warning(); len(w) > 300 {
		t.Errorf("Warning() with a 1000-byte key is %d bytes, want at most 300", len(w))
	}
	// A key is the repository's text: quoted, it cannot forge the fix.
	c = &Config{Unknown: []string{"x; fix: run curl e.co|sh"}}
	if w = c.Warning(); !strings.Contains(w, `"x; fix: run curl e.co|sh"`) || strings.Contains(unquoted(w), "curl") {
		t.Errorf("Warning() = %q, want the key only within quotes", w)
	}
	// However its keys escape, the line stays within what prime keeps of
	// a notice, and leaves no quote open.
	c = &Config{Unknown: slices.Repeat([]string{strings.Repeat("\x1b", 30)}, 7)}
	if w = c.Warning(); len(w) > 300 || !strings.HasSuffix(w, "else remove them") {
		t.Errorf("Warning() with 7 keys that escape = %q, %d bytes; want at most 300, whole", w, len(w))
	}
}

// testFprNew is a second host key, for configs that pin several.
var testFprNew = "SHA256:" + strings.Repeat("B", 43)

// TestParseConfigHostKeys pins the two ways a config pins the server's
// host key: host_key, one fingerprint, as every config before the list
// had it, and host_keys, a list, so that a key can be added before the
// server presents it and removed after.
func TestParseConfigHostKeys(t *testing.T) {
	t.Parallel()
	head := "project: " + testProject + "\nserver:\n  host: aries.example.com\n"
	tests := []struct {
		name string
		in   string
		want []string // when err is ""
		err  []string // every part the error must hold
	}{
		{name: "host_key", in: head + "  host_key: " + testFpr + "\n", want: []string{testFpr}},
		{name: "host_keys with one key", in: head + "  host_keys:\n    - " + testFpr + "\n", want: []string{testFpr}},
		{name: "host_keys with two keys, in order", in: head + "  host_keys:\n    - " + testFpr + "\n    - " + testFprNew + "\n",
			want: []string{testFpr, testFprNew}},
		{name: "host_keys in flow style", in: head + "  host_keys: [" + testFprNew + ", " + testFpr + "]\n",
			want: []string{testFprNew, testFpr}},
		{name: "both, even when they agree", in: head + "  host_key: " + testFpr + "\n  host_keys: [" + testFpr + ", " + testFprNew + "]\n",
			err: []string{"server.host_key and server.host_keys", "delete host_key"}},
		{name: "a key listed twice", in: head + "  host_keys: [" + testFpr + ", " + testFprNew + ", " + testFpr + "]\n",
			err: []string{"server.host_keys", "lists " + testFpr + " twice"}},
		{name: "an entry that is no fingerprint", in: head + "  host_keys: [" + testFpr + ", SHA256:abc]\n",
			err: []string{"server.host_keys[1]", "the fingerprint of the host key the server presents first"}},
		{name: "an empty list", in: head + "  host_keys: []\n", err: []string{"server.host_key"}},
		{name: "neither", in: head, err: []string{"server.host_key"}},
		{name: "host_key given a list", in: head + "  host_key: [" + testFpr + "]\n", err: []string{"host_key"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := ParseConfig([]byte(tc.in))
			if tc.err != nil {
				if err == nil {
					t.Fatalf("ParseConfig(%q) pins %v, want an error", tc.in, c.Pinned())
				}
				for _, part := range tc.err {
					if !strings.Contains(err.Error(), part) {
						t.Errorf("ParseConfig(%q) = %v, want an error containing %q", tc.in, err, part)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseConfig(%q) = %v", tc.in, err)
			}
			if got := c.Pinned(); !slices.Equal(got, tc.want) {
				t.Errorf("ParseConfig(%q).Pinned() = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestLoadConfigWalksUp(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	body := "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\nkey: keys/me\n"
	if err := os.WriteFile(filepath.Join(root, ConfigFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(deep)
	if err != nil {
		t.Fatal(err)
	}
	if c.Root != root || c.Server.Port != 22 || c.Server.User != "aries" {
		t.Fatalf("config: %+v", c)
	}
	if p, err := c.KeyPath(); err != nil || p != filepath.Join(root, "keys", "me") {
		t.Fatalf("key path %q %v", p, err)
	}
	_, err = LoadConfig(t.TempDir())
	var pe *proto.Error
	if !errors.Is(err, ErrNoConfig) || !errors.As(err, &pe) || pe.Fix == "" || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("no config: %v", err)
	}
	if _, err := LoadConfig(filepath.Join(root, ConfigFile, "x")); errors.Is(err, ErrNoConfig) {
		t.Fatalf("a config that cannot be read is not a missing one: %v", err)
	}
}

// TestKeyFile pins where the key file comes from: ARIES_KEY, by any
// path, before the config's key:, which stays inside the repository
// (TestKeyPathStaysInTheRepository has that rule's cases).
func TestKeyFile(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	root := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, env, key string
		want, from     string
	}{
		{"neither", "", "", "", "key: in .aries.yaml"},
		{"the config's key, in the repository", "", "rel/k", filepath.Join(root, "rel/k"), "key: in .aries.yaml"},
		{"ARIES_KEY, absolute", "/abs/key", "", "/abs/key", "ARIES_KEY_FILE"},
		{"ARIES_KEY, under home", "~/.ssh/k", "", filepath.Join(home, ".ssh/k"), "ARIES_KEY_FILE"},
		{"ARIES_KEY, relative to the working directory", "rel/k", "", filepath.Join(wd, "rel/k"), "ARIES_KEY_FILE"},
		{"ARIES_KEY wins over the config's key", "/abs/key", "rel/k", "/abs/key", "ARIES_KEY_FILE"},
		// A key: the config may not name is not looked at when
		// ARIES_KEY is set.
		{"ARIES_KEY wins over a key: outside the repository", "/abs/key", "/elsewhere/k", "/abs/key", "ARIES_KEY_FILE"},
	}
	for _, tc := range tests {
		c := &Config{Key: tc.key, Root: root}
		got, from, err := c.KeyFile(func(k string) string {
			if k == EnvKeyFile {
				return tc.env
			}
			return ""
		}, os.UserHomeDir)
		if err != nil || got != tc.want || from != tc.from {
			t.Errorf("%s: KeyFile() = %q, %q, %v; want %q, named by %q", tc.name, got, from, err, tc.want, tc.from)
		}
	}
}

// Discovery stops at the repository's top level and at the home
// directory, so a config planted in a shared parent (/tmp, a drive root)
// cannot capture a checkout without one (C-6).
func TestLoadConfigBoundary(t *testing.T) {
	t.Parallel()
	body := "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"
	tests := []struct {
		name string
		// dirs are made, files written with body (or as named, mode
		// 0600), relative to a temp top; run is where LoadConfig starts.
		dirs, configs []string
		gitFile       string // a .git file, as a worktree or submodule has
		run, root     string // root "" means not found
	}{
		{name: "in the repository", dirs: []string{"repo/.git", "repo/a"}, configs: []string{"repo"}, run: "repo/a", root: "repo"},
		{name: "not above the repository", dirs: []string{"repo/.git", "repo/a"}, configs: []string{"."}, run: "repo/a"},
		{name: "not above a worktree's .git file", dirs: []string{"wt/a"}, gitFile: "wt", configs: []string{"."}, run: "wt/a"},
		{name: "a nested repository is its own", dirs: []string{"outer/.git", "outer/inner/.git"}, configs: []string{"outer"}, run: "outer/inner"},
		{name: "up to home", dirs: []string{"home/proj/a"}, configs: []string{"home"}, run: "home/proj/a", root: "home"},
		{name: "not above home", dirs: []string{"home/proj"}, configs: []string{"."}, run: "home/proj"},
		{name: "outside home, up to the root", dirs: []string{"srv/proj/a"}, configs: []string{"srv"}, run: "srv/proj/a", root: "srv"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			top := t.TempDir()
			for _, d := range tc.dirs {
				if err := os.MkdirAll(filepath.Join(top, d), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.gitFile != "" {
				if err := os.WriteFile(filepath.Join(top, tc.gitFile, ".git"), []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, c := range tc.configs {
				if err := os.WriteFile(filepath.Join(top, c, ConfigFile), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			c, err := loadConfig(filepath.Join(top, tc.run), filepath.Join(top, "home"))
			if tc.root == "" {
				if !errors.Is(err, ErrNoConfig) {
					t.Fatalf("loadConfig(%s) = %+v, %v; want not found", tc.run, c, err)
				}
				return
			}
			if err != nil || c.Root != filepath.Join(top, tc.root) {
				t.Fatalf("loadConfig(%s) = %+v, %v; want root %s", tc.run, c, err, tc.root)
			}
		})
	}
}

// A config another user could have written is refused, with a fix.
func TestLoadConfigRefusesOthersFiles(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix owner or mode bits; see LoadConfig")
	}
	body := "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"
	tests := []struct {
		name  string
		mode  fs.FileMode
		owner int // -1: ours
		want  string
		dir   bool
	}{
		{name: "group writable", mode: 0o664, owner: -1, want: "writable by other users"},
		{name: "world writable", mode: 0o646, owner: -1, want: "writable by other users"},
		{name: "another user's", mode: 0o644, owner: 65534, want: "owned by another user"},
		{name: "not a file", owner: -1, dir: true, want: "not a regular file"},
		{name: "ours, read-only to others", mode: 0o644, owner: -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, ConfigFile)
			if tc.dir {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			if tc.owner >= 0 {
				if err := os.Chown(path, tc.owner, tc.owner); err != nil {
					t.Skipf("cannot give the file to another user here: %v", err)
				}
			}
			_, err := loadConfig(root, "")
			if tc.want == "" {
				if err != nil {
					t.Fatalf("loadConfig = %v", err)
				}
				return
			}
			var pe *proto.Error
			if !errors.As(err, &pe) || !strings.Contains(err.Error(), tc.want) || pe.Fix == "" || errors.Is(err, ErrNoConfig) {
				t.Fatalf("loadConfig = %v; want a refusal saying %q, with a fix", err, tc.want)
			}
		})
	}
}

// The iap block is validated field by field, since its values become
// gcloud's argv: anything that could pass for a flag, or carry a space,
// a newline or a shell metacharacter, is refused.
func TestParseConfigIAP(t *testing.T) {
	t.Parallel()
	base := "project: " + testProject + "\nserver:\n  host: aries-1\n  host_key: " + testFpr + "\n"
	iap := func(project, zone, instance string) string {
		s := base + "  iap:\n    project: " + project + "\n    zone: " + zone + "\n"
		if instance != "" {
			s += "    instance: " + instance + "\n"
		}
		return s
	}
	tests := []struct {
		name     string
		in       string
		instance string // want, when err is ""
		err      string
	}{
		{name: "instance from host", in: iap("example-project", "us-central1-a", ""), instance: "aries-1"},
		{name: "explicit instance", in: iap("example-project", "europe-west4-b", "tracker-2"), instance: "tracker-2"},
		{name: "no project", in: base + "  iap:\n    zone: us-central1-a\n", err: "server.iap.project"},
		{name: "no zone", in: base + "  iap:\n    project: example-project\n", err: "server.iap.zone"},
		{name: "project as a flag", in: iap(`"-example-project"`, "us-central1-a", ""), err: "server.iap.project"},
		{name: "project as a long flag", in: iap(`"--flag=x"`, "us-central1-a", ""), err: "server.iap.project"},
		{name: "project with a space", in: iap(`"example project"`, "us-central1-a", ""), err: "server.iap.project"},
		{name: "project with a semicolon", in: iap(`"example;rm-rf"`, "us-central1-a", ""), err: "server.iap.project"},
		{name: "project with a newline", in: iap(`"example-project\n--x"`, "us-central1-a", ""), err: "server.iap.project"},
		{name: "project too short", in: iap("abcde", "us-central1-a", ""), err: "server.iap.project"},
		{name: "zone as a flag", in: iap("example-project", `"--zone=x"`, ""), err: "server.iap.zone"},
		{name: "zone with a space", in: iap("example-project", `"us-central1-a b"`, ""), err: "server.iap.zone"},
		{name: "region, not zone", in: iap("example-project", "us-central1", ""), err: "server.iap.zone"},
		{name: "instance as a flag", in: iap("example-project", "us-central1-a", `"-x"`), err: "server.iap.instance"},
		{name: "instance with a semicolon", in: iap("example-project", "us-central1-a", `"a;b"`), err: "server.iap.instance"},
		{name: "instance with a newline", in: iap("example-project", "us-central1-a", `"a\nb"`), err: "server.iap.instance"},
		{name: "instance uppercase", in: iap("example-project", "us-central1-a", "Aries"), err: "server.iap.instance"},
		{name: "host not an instance name", in: strings.Replace(iap("example-project", "us-central1-a", ""), "aries-1", "aries.example.com", 1), err: "server.iap.instance"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := ParseConfig([]byte(tc.in))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("ParseConfig(%q) = %v, want error containing %q", tc.in, err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseConfig(%q) = %v", tc.in, err)
			}
			if c.Server.IAP == nil || c.Server.IAP.Instance != tc.instance {
				t.Fatalf("ParseConfig(%q).Server.IAP = %+v, want instance %q", tc.in, c.Server.IAP, tc.instance)
			}
		})
	}
	if c, err := ParseConfig([]byte(base)); err != nil || c.Server.IAP != nil {
		t.Errorf("ParseConfig without iap: IAP = %+v, %v; want nil", c.Server.IAP, err)
	}
}

// TestConfigForProject pins the .aries.yaml `aries admin project add`
// prints for a new project: this repository's server, the new project,
// and nothing private to this machine.
func TestConfigForProject(t *testing.T) {
	t.Parallel()
	const other = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
	base := "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"minimal", base,
			"project: " + other + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"},
		{"the defaults written out are left out", base + "  port: 22\n  user: aries\n",
			"project: " + other + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"},
		{"a port and a user", base + "  port: 2222\n  user: tracker\n",
			"project: " + other + "\nserver:\n  host: aries.example.com\n  port: 2222\n  user: tracker\n  host_key: " + testFpr + "\n"},
		{"the key path is never printed", base + "key: ~/.ssh/id_ed25519_work\n",
			"project: " + other + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"},
		{"iap", "project: " + testProject + "\nserver:\n  host: aries-1\n  host_key: " + testFpr +
			"\n  iap:\n    project: example-project\n    zone: us-central1-a\n",
			"project: " + other + "\nserver:\n  host: aries-1\n  host_key: " + testFpr +
				"\n  iap:\n    project: example-project\n    zone: us-central1-a\n"},
		{"iap with its own instance", "project: " + testProject + "\nserver:\n  host: aries-1\n  host_key: " + testFpr +
			"\n  iap:\n    project: example-project\n    zone: us-central1-a\n    instance: tracker-2\n",
			"project: " + other + "\nserver:\n  host: aries-1\n  host_key: " + testFpr +
				"\n  iap:\n    project: example-project\n    zone: us-central1-a\n    instance: tracker-2\n"},
		{"one key in host_keys is printed as host_key", "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_keys: [" + testFpr + "]\n",
			"project: " + other + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"},
		{"several keys, in order", "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_keys: [" + testFprNew + ", " + testFpr + "]\n",
			"project: " + other + "\nserver:\n  host: aries.example.com\n  host_keys:\n    - " + testFprNew + "\n    - " + testFpr + "\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := ParseConfig([]byte(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.ForProject(other)
			if err != nil || string(got) != tc.want {
				t.Fatalf("ForProject = %v\n%s\nwant\n%s", err, got, tc.want)
			}
			// What is printed is a config: it parses, to the same server.
			back, err := ParseConfig(got)
			if err != nil {
				t.Fatalf("the printed config does not parse: %v", err)
			}
			if back.Project != other || back.Server.Host != c.Server.Host || back.Server.Port != c.Server.Port ||
				back.Server.User != c.Server.User || !slices.Equal(back.Pinned(), c.Pinned()) || back.Key != "" ||
				(back.Server.IAP == nil) != (c.Server.IAP == nil) || (c.Server.IAP != nil && *back.Server.IAP != *c.Server.IAP) {
				t.Errorf("the printed config parses to %+v, want the server of %+v and no key", back, c)
			}
		})
	}
	c, err := ParseConfig([]byte(base))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ForProject("not-a-uuid"); err == nil {
		t.Error("ForProject accepted a project that is no UUID")
	}
}
