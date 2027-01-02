package scripts_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/version"
)

// The server installer sits beside install.sh, at the repository's root,
// and docs/server.md is what it follows.
const (
	installServer = "install-server.sh"
	serverGuide   = "docs/server.md"
)

// installStep is one numbered step: the installer's, or a row of the
// guide's table of them.
type installStep struct {
	n     string
	title string
}

func (s installStep) String() string { return s.n + ". " + s.title }

// scriptSteps returns the installer's steps, from its `step N 'TITLE'`
// lines, in the order they appear.
func scriptSteps(t *testing.T) []installStep {
	t.Helper()
	var steps []installStep
	for _, m := range regexp.MustCompile(`(?m)^\tstep ([0-9]+) '([^']+)'$`).FindAllStringSubmatch(read(t, installServer), -1) {
		steps = append(steps, installStep{m[1], m[2]})
	}
	return steps
}

// guideSection returns the text of the section of docs/server.md headed
// by heading, up to the next heading of its level or above.
func guideSection(t *testing.T, heading string) string {
	t.Helper()
	_, rest, ok := strings.Cut(read(t, serverGuide), "\n"+heading+"\n")
	if !ok {
		t.Fatalf("%s has no heading %q", serverGuide, heading)
	}
	level := strings.Index(heading, " ")
	if end := regexp.MustCompile(`(?m)^#{1,` + fmt.Sprint(level) + `} `).FindStringIndex(rest); end != nil {
		rest = rest[:end[0]]
	}
	return rest
}

// guideTable returns the rows of the table in the guide's "With the
// installer": each step's number and title, and the anchors its last
// column links to.
func guideTable(t *testing.T) ([]installStep, [][]string) {
	t.Helper()
	var steps []installStep
	var anchors [][]string
	link := regexp.MustCompile(`\]\(#([^)]+)\)`)
	for _, m := range regexp.MustCompile(`(?m)^\| ([0-9]+) \| ([^|]+?) \| (.+) \|$`).FindAllStringSubmatch(guideSection(t, "### With the installer"), -1) {
		steps = append(steps, installStep{m[1], m[2]})
		var as []string
		for _, l := range link.FindAllStringSubmatch(m[3], -1) {
			as = append(as, l[1])
		}
		anchors = append(anchors, as)
	}
	return steps, anchors
}

// guideAnchors returns the anchor GitHub gives each heading of the guide.
func guideAnchors(t *testing.T) map[string]bool {
	t.Helper()
	anchors := map[string]bool{}
	drop := regexp.MustCompile(`[^a-z0-9 _-]`)
	for _, m := range regexp.MustCompile(`(?m)^#+ (.+)$`).FindAllStringSubmatch(read(t, serverGuide), -1) {
		a := drop.ReplaceAllString(strings.ToLower(strings.ReplaceAll(m[1], "`", "")), "")
		anchors[strings.ReplaceAll(a, " ", "-")] = true
	}
	return anchors
}

// TestInstallServerPrintsTheGuidesAddCommand holds the command the
// installer's last step prints for adding someone to the guide's:
// --pubkey, never --key, its old name, which aries warns is deprecated.
func TestInstallServerPrintsTheGuidesAddCommand(t *testing.T) {
	t.Parallel()
	const add = "aries admin principal add NAME --pubkey FILE"
	if !strings.Contains(read(t, serverGuide), "`"+add+"`") {
		t.Fatalf("%s no longer names `%s`; change this test with it", serverGuide, add)
	}
	printed := regexp.MustCompile(`(?m)^\tsay ".*(aries admin principal add [^"]*)"$`).FindAllStringSubmatch(read(t, installServer), -1)
	if len(printed) == 0 {
		t.Fatalf("%s prints no `aries admin principal add` command", installServer)
	}
	for _, m := range printed {
		if !strings.HasPrefix(m[1], add+" ") && m[1] != add {
			t.Errorf("%s prints %q; print the guide's `%s`", installServer, m[1], add)
		}
	}
}

// TestInstallServerStepsMatchGuide keeps the installer's steps and the
// table in docs/server.md that maps each to the sections it follows the
// same list, in the same order, and holds the table to the guide: every
// section it names exists, and every section of the setup is named.
func TestInstallServerStepsMatchGuide(t *testing.T) {
	t.Parallel()
	got := scriptSteps(t)
	want, anchors := guideTable(t)
	if len(got) == 0 {
		t.Fatalf("%s has no `step N 'TITLE'` line", installServer)
	}
	for i, s := range got {
		if s.n != fmt.Sprint(i+1) {
			t.Errorf("%s's steps are numbered %v; number them 1 to %d in order", installServer, got, len(got))
			break
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s's steps are\n  %v\n%s's \"With the installer\" table lists\n  %v\nchange both together", installServer, got, serverGuide, want)
	}

	exists := guideAnchors(t)
	named := map[string]bool{}
	for i, as := range anchors {
		if len(as) == 0 {
			t.Errorf("%s's \"With the installer\" table: step %s links to no section of the guide", serverGuide, want[i].n)
		}
		for _, a := range as {
			named[a] = true
			if !exists[a] {
				t.Errorf("%s's \"With the installer\" table: step %s links to #%s, which is no heading of the guide", serverGuide, want[i].n, a)
			}
		}
	}
	// Every step of "Set up a server", and the two sections that make it a
	// server of many projects, is what some step of the installer does.
	setup := []string{"opt-in", "keys-from-the-store"}
	for _, m := range regexp.MustCompile(`(?m)^### ([0-9]+\. .+)$`).FindAllStringSubmatch(guideSection(t, "## Set up a server"), -1) {
		setup = append(setup, regexp.MustCompile(`[^a-z0-9 -]`).ReplaceAllString(strings.ReplaceAll(strings.ToLower(m[1]), " ", "-"), ""))
	}
	if len(setup) < 4 {
		t.Fatalf("%s's \"Set up a server\" has no numbered steps (### N. TITLE)", serverGuide)
	}
	for _, a := range setup {
		if !named[a] {
			t.Errorf("%s's section #%s is not linked from its \"With the installer\" table: make %s do it, and name it there", serverGuide, a, installServer)
		}
	}
}

// scriptFiles returns the files the installer writes whose text it
// holds, by path: each function after a `# file: PATH` line that prints
// a here-document.
func scriptFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, m := range regexp.MustCompile("(?s)# file: (\\S+)\n\\w+\\(\\) \\{\n\tcat <<'EOF'\n(.*?\n)EOF\n\\}").FindAllStringSubmatch(read(t, installServer), -1) {
		files[m[1]] = m[2]
	}
	return files
}

// match returns the first submatch of pattern in s, or fails the test.
func match(t *testing.T, s, what, pattern string) string {
	t.Helper()
	m := regexp.MustCompile(pattern).FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("%s: cannot find %s (%s)", serverGuide, what, pattern)
	}
	return m[1]
}

// guideFiles returns the text docs/server.md gives each file the
// installer writes, as the guide's commands would write it.
func guideFiles(t *testing.T) map[string]string {
	t.Helper()
	g := read(t, serverGuide)
	saved := func(path, lang string) string {
		return match(t, g, path, "(?s)Save this as\\s+`"+regexp.QuoteMeta(path)+"`:\\s+```"+lang+"\n(.*?\n)```")
	}
	printed := func(path string) string {
		return strings.ReplaceAll(match(t, g, path, `printf '([^']*)' > `+regexp.QuoteMeta(path)+"\n"), `\n`, "\n")
	}
	// sshd's drop-in is step 6's, with the line of "Keys from the store"
	// that names the keys file in its Match block.
	step6 := saved("/etc/ssh/sshd_config.d/00-aries.conf", "text")
	global, _, ok := strings.Cut(step6, "Match User aries\n")
	if !ok {
		t.Fatalf("%s: step 6's sshd drop-in has no Match User aries", serverGuide)
	}
	block := match(t, g, "Keys from the store's Match block", "(?s)\n   ```text\n(   Match User aries\n.*?\n)   ```\n")
	block = regexp.MustCompile(`(?m)^   `).ReplaceAllString(block, "")
	return map[string]string{
		"/etc/systemd/system/ariesd.service":                  saved("/etc/systemd/system/ariesd.service", "ini"),
		"/etc/systemd/system/ariesd.service.d/keys.conf":      printed("/etc/systemd/system/ariesd.service.d/keys.conf"),
		"/etc/systemd/system/ariesd.service.d/apparmor.conf":  printed("/etc/systemd/system/ariesd.service.d/apparmor.conf"),
		"/etc/systemd/system/ariesd.service.d/https.conf":     printed("/etc/systemd/system/ariesd.service.d/https.conf"),
		"/etc/systemd/system/ariesd.service.d/acme.conf":      printed("/etc/systemd/system/ariesd.service.d/acme.conf"),
		"/etc/systemd/system/ariesd.service.d/stand-ins.conf": printed("/etc/systemd/system/ariesd.service.d/stand-ins.conf"),
		"/etc/sudoers.d/aries":                                match(t, g, "the sudo rule", `echo '([^']*)' > /etc/sudoers\.d/aries`) + "\n",
		"/etc/ssh/sshd_config.d/00-aries.conf":                global + block,
		"/etc/ssh/sshd_config.d/00-aries-kex.conf":            saved("/etc/ssh/sshd_config.d/00-aries-kex.conf", "text"),
	}
}

// TestInstallServerFilesMatchGuide holds each file the installer writes
// to the text docs/server.md gives it, byte for byte.
func TestInstallServerFilesMatchGuide(t *testing.T) {
	t.Parallel()
	got, want := scriptFiles(t), guideFiles(t)
	if paths := slices.Sorted(maps.Keys(got)); !slices.Equal(paths, slices.Sorted(maps.Keys(want))) {
		t.Errorf("%s holds the text of\n  %s\nthe test compares\n  %s\nwith %s; a file the installer writes needs its text from the guide",
			installServer, strings.Join(paths, "\n  "), strings.Join(slices.Sorted(maps.Keys(want)), "\n  "), serverGuide)
	}
	for _, path := range slices.Sorted(maps.Keys(want)) {
		if g, ok := got[path]; ok && g != want[path] {
			t.Errorf("%s writes %s as\n%s\n%s gives\n%s\nchange both together", installServer, path, g, serverGuide, want[path])
		}
	}
}

// testKey is an invented public key, for a test file only: P-384,
// which ariesd takes by default (docs/design/pqc.md §5.4).
const testKey = "ecdsa-sha2-nistp384 AAAAE2VjZHNhLXNoYTItbmlzdHAzODQAAAAIbmlzdHAzODQAAABhBGmumgu+6G6rISfMFwpZQFLFgDlQb+eIrycY3JVs57EMdrwo26QX+/RF4bzDQpIlSLrWKJJhPTjtfXua9+81fVk5CInsPKr9EN0aslhJ76IoiM4BCnUlw7nGUkFb4/8rVw== alice@example.com\n"

// testEd25519Key is an invented Ed25519 public key, which ariesd refuses
// unless crypto: legacy_signing: allow is set.
const testEd25519Key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOyGBeIkKjClj7gv3HsjrdMuX6oyXTezqG45dBodBNvL alice@example.com\n"

// runInstallServer runs the installer with args, in a directory that
// holds key files the arguments may name, and returns its exit code and
// what it printed to stderr.
func runInstallServer(t *testing.T, args ...string) (int, string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"alice.pub": testKey,
		"ed.pub":    testEd25519Key,
		"two.pub":   testKey + testKey,
		"alice":     "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n",
		"junk.pub":  "not a key\n",
		"db.pass":   "an invented password\n",
		// Not a working pair: the options' checks read only their PEM
		// armor.
		"cert.pem": "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n",
		"key.pem":  "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script, err := filepath.Abs(filepath.Join("..", installServer))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", append([]string{script}, args...)...) //nolint:gosec // the repository's script
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode(), stderr.String()
	}
	if err != nil {
		t.Fatalf("sh %s %s: %v", installServer, strings.Join(args, " "), err)
	}
	return 0, stderr.String()
}

// ariesOwned is what the aries user may replace: the binaries in
// /opt/aries/bin (which `ariesd upgrade`, running as aries, swaps), the
// link to them in /usr/local/bin, and anything under aries's home.
var ariesOwned = `(?:/opt/aries/bin/[A-Za-z0-9._-]+|/usr/local/bin/ariesd|\$home/[A-Za-z0-9._/-]+|/var/lib/aries/[A-Za-z0-9._/-]+)`

// TestInstallServerNeverRunsAriesOwnedFilesAsRoot holds the installer, which
// runs as root, to one rule: it executes nothing the aries user may
// replace. /opt/aries/bin is aries's, so that `ariesd upgrade` can swap
// the binary, which makes `/opt/aries/bin/ariesd version` run as root a
// way for anything running as aries to become root at the next run. Such a
// file runs as aries (`sudo -u aries -H`) or not at all. A path that is
// only named (a test, a link, a unit's ExecStart, a message) is not a
// command; /usr/local/bin/aries, which root installs into a directory root
// owns, is not covered.
func TestInstallServerNeverRunsAriesOwnedFilesAsRoot(t *testing.T) {
	t.Parallel()
	// A path is run where a command can start: the line's start, or after
	// $(, ( , | , ; , & , ` or then, do, else, exec, env and the like, with
	// VAR=value words between.
	run := regexp.MustCompile("(?:^|[$(|;&`]|\\b(?:then|do|else|exec|command|env|nohup|time|xargs)\\b)\\s*(?:[A-Za-z_][A-Za-z0-9_]*=\\S*\\s+)*(" + ariesOwned + ")")
	sudo := regexp.MustCompile(`\bsudo\b[^|;&)]*?\s-u\s+(\S+)`)
	owned := regexp.MustCompile(ariesOwned)
	script := read(t, installServer)
	for i, line := range strings.Split(script, "\n") {
		code := strings.TrimSpace(line)
		if strings.HasPrefix(code, "#") {
			continue
		}
		if m := run.FindStringSubmatch(code); m != nil {
			t.Errorf("%s:%d runs %s as root: %s\nrun it as aries (sudo -u aries -H ...), or not at all", installServer, i+1, m[1], code)
		}
		for _, sm := range sudo.FindAllStringSubmatchIndex(code, -1) {
			if user := code[sm[2]:sm[3]]; user != "aries" && owned.MatchString(code[sm[1]:]) {
				t.Errorf("%s:%d runs an aries-owned file as %s, not aries: %s", installServer, i+1, user, code)
			}
		}
	}
	// Step 4 still reports the installed version, as aries.
	if !strings.Contains(script, "sudo -u aries -H /opt/aries/bin/ariesd version") {
		t.Errorf("%s has no `sudo -u aries -H /opt/aries/bin/ariesd version`: step 4 reports the installed ariesd's version, as aries", installServer)
	}
}

// TestServerGuideRunsAriesdAsAries holds the guide's step 3 to the same
// rule: the guide's steps run as root, so its check of the new binary
// runs as aries.
func TestServerGuideRunsAriesdAsAries(t *testing.T) {
	t.Parallel()
	step := guideSection(t, "### 3. Install ariesd")
	inBlock := false
	for _, line := range strings.Split(step, "\n") {
		if strings.HasPrefix(line, "```") {
			inBlock = !inBlock
			continue
		}
		if inBlock && regexp.MustCompile(`^(?:/usr/local/bin/|/opt/aries/bin/)?ariesd\s`).MatchString(strings.TrimSpace(line)) {
			t.Errorf("%s, step 3, runs %q as root, from a file the aries user may replace; run it as `sudo -u aries -H ariesd ...`", serverGuide, line)
		}
	}
	if !strings.Contains(step, "sudo -u aries -H ariesd version") {
		t.Errorf("%s, step 3, does not check the install with `sudo -u aries -H ariesd version`", serverGuide)
	}
}

// homeDirInstall is a root `install -d` (with -o or -g) whose path is
// aries's home or under it, which GNU install would follow a link
// through. /var/lib/aries-releases is not aries's home.
var homeDirInstall = regexp.MustCompile(`(?m)^[ \t]*install[ \t]+-d\b[^\n]*[ \t]-(o|g)\b[^\n]*(?:\$home|/var/lib/aries)(?:/|"|'|\s|$)`)

// TestInstallServerAndGuideCreateAriesHomeDirsAsAries holds the installer
// and the guide to the same rule: a directory under aries's home is
// made or adjusted as aries, never with install -d -o as root, which
// follows a link. The installer does this in ensure_dir; the guide's
// commands for .ssh and the ACME cache do it the same way.
func TestInstallServerAndGuideCreateAriesHomeDirsAsAries(t *testing.T) {
	t.Parallel()
	script := read(t, installServer)
	_, fn := ensureDirFunc(t)
	if !strings.Contains(fn, `[ -L "$1" ]`) {
		t.Errorf("%s's ensure_dir does not refuse a symbolic link", installServer)
	}
	if !strings.Contains(fn, `sudo -u aries -H install -d`) {
		t.Errorf("%s's ensure_dir does not run install -d as aries for a path under aries's home", installServer)
	}
	if homeDirInstall.MatchString(fn) {
		t.Errorf("%s's ensure_dir still runs install -d as root with -o or -g on a path that may be under aries's home:\n%s", installServer, fn)
	}
	if loc := homeDirInstall.FindStringIndex(script); loc != nil {
		line := strings.Count(script[:loc[0]], "\n") + 1
		t.Errorf("%s:%d runs install -d as root with -o or -g on a path in aries's home: %s\nrun it as aries (sudo -u aries -H install -d ...)", installServer, line, strings.Split(script[loc[0]:], "\n")[0])
	}
	guide := read(t, serverGuide)
	for _, want := range []string{"/var/lib/aries/.ssh", "/var/lib/aries/acme", "/var/lib/aries/telemetry"} {
		if !strings.Contains(guide, "sudo -u aries -H install -d -m 0700 "+want) {
			t.Errorf("%s does not create %s as aries with `sudo -u aries -H install -d -m 0700 %s`", serverGuide, want, want)
		}
	}
}

// ensureDirFunc returns the installer line where ensure_dir is defined
// and the function's source, from its leading comment through its
// closing brace.
func ensureDirFunc(t *testing.T) (int, string) {
	t.Helper()
	script := read(t, installServer)
	const begin = "# ensure_dir PATH OWNER GROUP MODE makes a directory, or sets what differs.\n"
	i := strings.Index(script, begin)
	if i < 0 {
		t.Fatalf("%s has no ensure_dir comment: the test looks for the line %q", installServer, strings.TrimSuffix(begin, "\n"))
	}
	rest := script[i:]
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		t.Fatalf("%s: cannot find the end of ensure_dir", installServer)
	}
	return strings.Count(script[:i], "\n") + 1, rest[:end+2]
}

// TestEnsureDirDoesNotFollowSymlinks runs the installer's ensure_dir in
// a throwaway tree: a link at the path is refused and its target is
// left as it was, and a missing path under aries's home is created
// with install -d as aries (sudo is stubbed). It failed on the old
// function, which followed the link and changed the target's mode.
func TestEnsureDirDoesNotFollowSymlinks(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	_, fn := ensureDirFunc(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o750); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".ssh")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	harness := `set -eu
say() { printf '%s\n' "$*"; }
die() { printf 'install-server.sh: %s\n' "$1" >&2; if [ -n "${2:-}" ]; then printf 'fix: %s\n' "$2" >&2; fi; exit 1; }
ok() { printf '   ok: %s\n' "$*"; }
note() { printf '   %s\n' "$*"; }
dry=0
changes=0
act() { printf '   run: %s\n' "$*"; "$@"; }
sudo() {
	if [ "$1" = -u ] && [ "$2" = aries ] && [ "$3" = -H ]; then
		shift 3
		"$@"
	else
		printf 'unexpected sudo: %s\n' "$*" >&2
		exit 99
	fi
}
` + fn + `
case $1 in
refuse)
	ensure_dir "$2" aries aries 700
	;;
create)
	ensure_dir "$2" aries aries 700
	;;
esac
`
	script := filepath.Join(dir, "ensure-dir-harness.sh")
	if err := os.WriteFile(script, []byte(harness), 0o700); err != nil { //nolint:gosec // an executable fixture in a test directory
		t.Fatal(err)
	}

	cmd := exec.Command("sh", script, "refuse", link) //nolint:gosec // a test harness that wraps the repository's ensure_dir
	cmd.Env = append(os.Environ(), "home="+home)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("ensure_dir on a symlink = exit 0, output:\n%s\nwant a refusal, and the target left alone", out)
	}
	if !strings.Contains(string(out), "is a symbolic link") {
		t.Errorf("ensure_dir on a symlink printed:\n%s\nwant it to say the path is a symbolic link", out)
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o750 {
		t.Errorf("symlink target mode is %o, not 0750: ensure_dir followed the link and changed it", info.Mode().Perm())
	}
	if info, err = os.Lstat(link); err != nil {
		t.Fatal(err)
	} else if info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("%s is no longer a symlink", link)
	}

	fresh := filepath.Join(home, "acme")
	cmd = exec.Command("sh", script, "create", fresh) //nolint:gosec // a test harness that wraps the repository's ensure_dir
	cmd.Env = append(os.Environ(), "home="+home)
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ensure_dir creating %s: %v\n%s", fresh, err, out)
	}
	if !strings.Contains(string(out), "sudo -u aries -H install -d") {
		t.Errorf("creating a path under aries's home ran:\n%s\nwant sudo -u aries -H install -d", out)
	}
	info, err = os.Lstat(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		t.Errorf("%s is not a directory: %s", fresh, info.Mode())
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("%s mode is %o, not 0700", fresh, info.Mode().Perm())
	}
}

// TestInstallServerAndGuideKeepOptAriesRootOwned holds the installer
// and the guide to one rule: /opt/aries is root:root before
// /opt/aries/bin is created as aries. GNU install -d -o aries on the
// bin path would also create the parent as aries, and aries could then
// replace bin with a link that a later root install -d would follow.
func TestInstallServerAndGuideKeepOptAriesRootOwned(t *testing.T) {
	t.Parallel()
	script := read(t, installServer)
	parent := "ensure_dir /opt/aries root root 755"
	child := "ensure_dir /opt/aries/bin aries aries 755"
	pi, ci := strings.Index(script, parent), strings.Index(script, child)
	if pi < 0 {
		t.Errorf("%s does not make /opt/aries root:root before /opt/aries/bin: want %q", installServer, parent)
	}
	if ci < 0 {
		t.Errorf("%s has no %q", installServer, child)
	}
	if pi >= 0 && ci >= 0 && pi > ci {
		t.Errorf("%s makes /opt/aries/bin before /opt/aries is root:root; aries could then replace bin with a link", installServer)
	}
	guide := read(t, serverGuide)
	gParent, gChild := "install -d -o root -g root -m 0755 /opt/aries\n", "install -d -o aries -g aries -m 0755 /opt/aries/bin"
	gi, gj := strings.Index(guide, gParent), strings.Index(guide, gChild)
	if gi < 0 {
		t.Errorf("%s does not create /opt/aries as root with `install -d -o root -g root -m 0755 /opt/aries`", serverGuide)
	}
	if gj < 0 {
		t.Errorf("%s does not create /opt/aries/bin as aries with `install -d -o aries -g aries -m 0755 /opt/aries/bin`", serverGuide)
	}
	if gi >= 0 && gj >= 0 && gi > gj {
		t.Errorf("%s creates /opt/aries/bin before /opt/aries is root:root", serverGuide)
	}
}

// TestEnsureDirRefusesSymlinkOutsideHome is the /opt/aries/bin case: a
// path not under aries's home takes ensure_dir's root install -d -o
// branch, which must still refuse a planted link and leave the target
// alone.
func TestEnsureDirRefusesSymlinkOutsideHome(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	_, fn := ensureDirFunc(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o750); err != nil {
		t.Fatal(err)
	}
	opt := filepath.Join(dir, "opt", "aries")
	if err := os.MkdirAll(opt, 0o750); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(opt, "bin")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	harness := `set -eu
say() { printf '%s\n' "$*"; }
die() { printf 'install-server.sh: %s\n' "$1" >&2; if [ -n "${2:-}" ]; then printf 'fix: %s\n' "$2" >&2; fi; exit 1; }
ok() { printf '   ok: %s\n' "$*"; }
note() { printf '   %s\n' "$*"; }
dry=0
changes=0
act() { printf '   run: %s\n' "$*"; "$@"; }
` + fn + `
ensure_dir "$1" aries aries 755
`
	script := filepath.Join(dir, "ensure-dir-harness.sh")
	if err := os.WriteFile(script, []byte(harness), 0o700); err != nil { //nolint:gosec // an executable fixture in a test directory
		t.Fatal(err)
	}
	cmd := exec.Command("sh", script, link) //nolint:gosec // a test harness that wraps the repository's ensure_dir
	cmd.Env = append(os.Environ(), "home="+home)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("ensure_dir on a symlink outside aries's home = exit 0, output:\n%s\nwant a refusal, and the target left alone", out)
	}
	if !strings.Contains(string(out), "is a symbolic link") {
		t.Errorf("ensure_dir on a symlink outside aries's home printed:\n%s\nwant it to say the path is a symbolic link", out)
	}
	if strings.Contains(string(out), "install -d") {
		t.Errorf("ensure_dir followed a link and ran install -d:\n%s", out)
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o750 {
		t.Errorf("symlink target mode is %o, not 0750: ensure_dir followed the link and changed it", info.Mode().Perm())
	}
	if info, err = os.Lstat(link); err != nil {
		t.Fatal(err)
	} else if info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("%s is no longer a symlink", link)
	}
}

// TestEnsureDirRefusesHomeDirNotOwnedByAries runs the installer's
// ensure_dir on a directory under aries's home that root owns, as when
// an operator made it with mkdir: install -d as aries cannot change it,
// so ensure_dir refuses before acting, with a fix naming the chown. The
// harness's stat reports the test's own user and group as root's, so
// the test holds as any user. It failed on the old function, which ran
// install -d as aries and died with only "read the error above".
func TestEnsureDirRefusesHomeDirNotOwnedByAries(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	_, fn := ensureDirFunc(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".ssh", "acme", "telemetry"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(home, name)
			if err := os.Mkdir(path, 0o750); err != nil {
				t.Fatal(err)
			}
			harness := `set -eu
say() { printf '%s\n' "$*"; }
die() { printf 'install-server.sh: %s\n' "$1" >&2; if [ -n "${2:-}" ]; then printf 'fix: %s\n' "$2" >&2; fi; exit 1; }
ok() { printf '   ok: %s\n' "$*"; }
note() { printf '   %s\n' "$*"; }
quote() { printf '%s' "$*"; }
dry=0
changes=0
act() { printf '   run: %s\n' "$*"; "$@"; }
sudo() { printf 'unexpected sudo: %s\n' "$*" >&2; exit 99; }
me=$(id -un)
mine=$(id -gn)
stat() { command stat "$@" | sed "s/^$me $mine /root root /"; }
` + fn + `
ensure_dir "$1" aries aries 700
`
			script := filepath.Join(dir, "ensure-dir-owner-"+name+".sh")
			if err := os.WriteFile(script, []byte(harness), 0o700); err != nil { //nolint:gosec // an executable fixture in a test directory
				t.Fatal(err)
			}
			cmd := exec.Command("sh", script, path) //nolint:gosec // a test harness that wraps the repository's ensure_dir
			cmd.Env = append(os.Environ(), "home="+home)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("ensure_dir on a root-owned %s = exit 0, output:\n%s\nwant a refusal", path, out)
			}
			if strings.Contains(string(out), "unexpected sudo") || strings.Contains(string(out), "run:") {
				t.Errorf("ensure_dir acted on a root-owned directory before refusing:\n%s", out)
			}
			if !strings.Contains(string(out), "owned by root") {
				t.Errorf("ensure_dir on a root-owned directory printed:\n%s\nwant it to say root owns it", out)
			}
			if want := "fix: chown aries:aries " + path; !strings.Contains(string(out), want) {
				t.Errorf("ensure_dir on a root-owned directory printed:\n%s\nwant a line starting %q", out, want)
			}
			info, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o750 {
				t.Errorf("%s mode is %o, not 0750: ensure_dir changed it", path, info.Mode().Perm())
			}
		})
	}
}

// TestInstallServerOptions checks the refusals that come before the
// installer looks at the machine, so they hold on any system: each exits
// 2 and says what to do instead.
func TestInstallServerOptions(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	ok := []string{"--admin", "alice", "--admin-key", "alice.pub"}
	// files is ok with the certificate the default profile needs.
	files := append(slices.Clone(ok), "--cert", "cert.pem", "--key", "key.pem")
	remote := append(slices.Clone(ok), "--dsn", "postgres://aries@db.example.com/aries?sslmode=verify-full")
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no admin", []string{"--admin-key", "alice.pub"}, "--admin is required"},
		{"no key", []string{"--admin", "alice"}, "--admin-key is required"},
		{"bad admin", []string{"--admin", "Alice", "--admin-key", "alice.pub"}, "is not a principal name"},
		{"reserved admin", []string{"--admin", "import", "--admin-key", "alice.pub"}, "a name the server uses itself"},
		{"missing key file", []string{"--admin", "alice", "--admin-key", "nobody.pub"}, "cannot read --admin-key"},
		{"private key", []string{"--admin", "alice", "--admin-key", "alice"}, "is a private key"},
		{"two keys", []string{"--admin", "alice", "--admin-key", "two.pub"}, "more than one key"},
		{"not a key", []string{"--admin", "alice", "--admin-key", "junk.pub"}, "is not an SSH public key line"},
		{"bad project", append(slices.Clone(ok), "--project", "Acme Corp"), "is not a code name"},
		{"bad prefix", append(slices.Clone(ok), "--prefix", "Acme"), "--prefix Acme is not an issue-id prefix"},
		{"prefix of a digit", append(slices.Clone(ok), "--prefix", "1st"), "--prefix 1st is not an issue-id prefix"},
		{"prefix too long", append(slices.Clone(ok), "--prefix", strings.Repeat("a", 33)), "is not an issue-id prefix"},
		{"prefix without a value", append(slices.Clone(ok), "--prefix"), "--prefix needs a value"},
		{"bad host", append(slices.Clone(ok), "--host", "a b"), "is not a host name"},
		{"bad port", append(slices.Clone(ok), "--port", "70000"), "is not a port"},
		{"bad version", append(slices.Clone(ok), "--version", "latest"), "is not a release version"},
		{"bad releases", append(slices.Clone(ok), "--releases", "ftp://example.com"), "--releases is not"},
		{"unknown option", append(slices.Clone(ok), "--yes"), "unknown option --yes"},
		{"flag with a value", append(slices.Clone(ok), "--dry-run=no"), "unknown option --dry-run=no"},
		{"no value", []string{"--admin"}, "--admin needs a value"},
		{"dsn not postgres", append(slices.Clone(ok), "--dsn", "mysql://aries@db.example.com/aries"), "--dsn is not a postgres:// URL"},
		{"dsn with a password", append(slices.Clone(ok), "--dsn", "postgres://aries:hunter2@db.example.com/aries"), "--dsn holds a password"},
		{"dsn with a password parameter", append(slices.Clone(ok), "--dsn", "postgres://aries@db.example.com/aries?password=hunter2"), "--dsn holds a password"},
		{"dsn with a space", append(slices.Clone(ok), "--dsn", "postgres://aries@db.example.com/aries?application_name=a b"), "--dsn holds a space or a quote"},
		{"password file without dsn", append(slices.Clone(ok), "--db-password-file", "db.pass"), "--db-password-file is for the Postgres --dsn names"},
		{"missing password file", append(slices.Clone(remote), "--db-password-file", "nobody.pass"), "cannot read --db-password-file"},
		{"password file of two lines", append(slices.Clone(remote), "--db-password-file", "two.pub"), "holds more than one line"},
		{"unknown profile", append(slices.Clone(ok), "--profile", "cloud"), "--profile cloud is not internet, private, airgapped or ssh-only"},
		{"HTTPS's option with ssh-only", append(slices.Clone(ok), "--profile", "ssh-only", "--url", "https://aries.example.com"), "--profile ssh-only serves none"},
		{"unknown TLS mode", append(slices.Clone(ok), "--tls", "selfsigned"), "--tls selfsigned is not acme, files or proxy"},
		{"files without a key", append(slices.Clone(ok), "--profile", "private", "--cert", "cert.pem"), "--tls files needs --cert and --key"},
		{"a cert that is a key", append(slices.Clone(ok), "--profile", "private", "--cert", "key.pem", "--key", "key.pem"), "is not a certificate in PEM"},
		{"a key that is a cert", append(slices.Clone(ok), "--profile", "private", "--cert", "cert.pem", "--key", "cert.pem"), "is not a private key in PEM"},
		{"a cert with ACME", append(slices.Clone(files), "--tls", "acme", "--legacy-signing"), "--cert and --key are for --tls files"},
		{"ACME's email with files", append(slices.Clone(ok), "--profile", "private", "--cert", "cert.pem", "--key", "key.pem", "--acme-email", "ops@example.com"), "are for --tls acme"},
		{"trusted without a proxy", append(slices.Clone(ok), "--trusted", "10.0.0.5"), "--trusted is for --tls proxy"},
		{"airgapped with Let's Encrypt", append(slices.Clone(ok), "--profile", "airgapped", "--tls", "acme", "--legacy-signing"), "reaches nothing outside"},
		{"bad ACME email", append(slices.Clone(ok), "--tls", "acme", "--legacy-signing", "--acme-email", "ops at example"), "--acme-email ops at example is not an address"},
		{"ACME directory not https", append(slices.Clone(ok), "--tls", "acme", "--legacy-signing", "--acme-directory", "http://ca.example.com/directory"), "is not an https:// URL"},
		// docs/design/pqc.md §5.4, P3 R2: what ariesd refuses by default,
		// the installer refuses before it writes anything, --dry-run
		// included, unless --legacy-signing is given.
		{"ACME without --legacy-signing", append(slices.Clone(ok), "--tls", "acme"), "--tls acme is refused: ACME's certificates are P-256"},
		{"ACME without --legacy-signing, dry", append(slices.Clone(ok), "--tls", "acme", "--dry-run"), "--tls acme is refused"},
		{"an Ed25519 admin key", []string{"--admin", "alice", "--admin-key", "ed.pub"}, "is ssh-ed25519, which ariesd refuses"},
		{"an Ed25519 host key alone", append(slices.Clone(files), "--enable-ssh", "--host-key", "ed25519"), "--host-key ed25519 serves Ed25519 alone, which this release's aries refuses"},
		{"an Ed25519 admin key, dry", []string{"--admin", "alice", "--admin-key", "ed.pub", "--dry-run"}, "is ssh-ed25519, which ariesd refuses"},
		{"the default profile without a certificate", slices.Clone(ok), "--tls files needs --cert and --key"},
		{"bad trusted", append(slices.Clone(ok), "--tls", "proxy", "--trusted", "proxy.example.com"), "--trusted proxy.example.com is not an address"},
		{"bad listen", append(slices.Clone(files), "--listen", "443"), "--listen 443 is not HOST:PORT"},
		{"bad url", append(slices.Clone(files), "--url", "http://aries.example.com"), "is not an https:// URL of the server"},
		{"sshd's port with SSH off", append(slices.Clone(files), "--port", "2222"), "--port is sshd's, and SSH is off"},
		{"an unknown host key type", append(slices.Clone(files), "--enable-ssh", "--host-key", "rsa"), "--host-key rsa is not p384 or ed25519"},
		{"a host key with SSH off", append(slices.Clone(files), "--host-key", "p384"), "--host-key is sshd's, and SSH is off"},
		{"SSH on and off at once", append(slices.Clone(ok), "--enable-ssh", "--disable-ssh"), "--enable-ssh and --disable-ssh"},
		{"SSH off with SSH alone", append(slices.Clone(ok), "--profile", "ssh-only", "--disable-ssh"), "--profile ssh-only serves SSH alone"},
		{"sshd's port while turning SSH off", append(slices.Clone(files), "--disable-ssh", "--port", "2222"), "--port is sshd's, and SSH is off"},
		{"an IPv6 host without a URL", append(slices.Clone(files), "--host", "2001:db8::5"), "needs in brackets"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, stderr := runInstallServer(t, tc.args...)
			if code != 2 || !strings.Contains(stderr, tc.want) || !strings.Contains(stderr, "\nfix: ") {
				t.Errorf("install-server.sh %s = exit %d, stderr:\n%s\nwant exit 2, %q and a fix: line", strings.Join(tc.args, " "), code, stderr, tc.want)
			}
			// A refused --dsn may hold a password: it is never repeated.
			if strings.Contains(stderr, "hunter2") {
				t.Errorf("install-server.sh %s printed the password it was given:\n%s", strings.Join(tc.args, " "), stderr)
			}
		})
	}
	if code, stderr := runInstallServer(t, "-h"); code != 0 || stderr != "" {
		t.Errorf("install-server.sh -h = exit %d, stderr %q; want exit 0 and nothing on stderr", code, stderr)
	}
}

// TestInstallServerCommandsInDocs runs every install-server.sh command
// the guides and the operations skill give, as --plan, which checks the
// options alone: a command that a default or a refusal of the installer
// has left behind (a profile's required --cert, an Ed25519 key without
// --legacy-signing) then fails here, naming its file.
func TestInstallServerCommandsInDocs(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	files := []string{serverGuide, "docs/install.md", "docs/upgrade-to-0.5.md", "docs/deploy/gcp.md"}
	for p := range opsSkillFiles(t) {
		files = append(files, p)
	}
	n := 0
	for _, f := range files {
		for _, line := range strings.Split(read(t, f), "\n") {
			_, rest, ok := strings.Cut(line, "install-server.sh --admin ")
			if !ok {
				continue
			}
			n++
			var args []string
			for _, a := range strings.Fields("--admin " + rest) {
				switch {
				case a == "--dry-run" || a == "--plan":
				case a == "vX.Y.Z":
					args = append(args, "v1.2.3")
				case strings.HasPrefix(a, "`") || a == "|" || a == "&&":
				default:
					args = append(args, strings.TrimSuffix(a, "`"))
				}
			}
			args = append(args, "--plan")
			if code, stderr := runInstallServer(t, args...); code != 0 {
				t.Errorf("%s: install-server.sh %s = exit %d:\n%s", f, strings.Join(args, " "), code, stderr)
			}
		}
	}
	if n < 6 {
		t.Errorf("found %d install-server.sh commands in the guides and the skill, fewer than they give", n)
	}
}

// The installer warns of a --cert whose key is P-256, which ariesd
// serves and warns of at start too (docs/design/pqc.md §5.4), and not of
// a P-384 one, nor of either under --legacy-signing. It reads the key by
// openssl, and the test skips without it.
func TestInstallServerWarnsOfALegacyCert(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("no openssl on PATH")
	}
	write := func(t *testing.T, curve elliptic.Curve) (cert, key string) {
		t.Helper()
		k, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "aries.example.com"}, DNSNames: []string{"aries.example.com"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
		if err != nil {
			t.Fatal(err)
		}
		kb, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		cert, key = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
		if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
			t.Fatal(err)
		}
		return cert, key
	}
	for _, tc := range []struct {
		name   string
		curve  elliptic.Curve
		legacy bool
		warned bool
	}{
		{"P-256", elliptic.P256(), false, true},
		{"P-256 under --legacy-signing", elliptic.P256(), true, false},
		{"P-384", elliptic.P384(), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cert, key := write(t, tc.curve)
			args := []string{"--admin", "alice", "--admin-key", "alice.pub", "--cert", cert, "--key", key, "--plan"}
			if tc.legacy {
				args = append(args, "--legacy-signing")
			}
			code, stderr := runInstallServer(t, args...)
			if got := strings.Contains(stderr, "has a P-256 or Ed25519 key"); code != 0 || got != tc.warned {
				t.Errorf("install-server.sh with a %s certificate = exit %d, warned %v, want exit 0 and warned %v:\n%s", tc.name, code, got, tc.warned, stderr)
			}
		})
	}
}

// plan runs the installer with --plan and args, and returns what it
// printed, failing the test unless it exits 0.
func plan(t *testing.T, args ...string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"alice.pub": testKey, "ed.pub": testEd25519Key,
		"cert.pem": "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n",
		"key.pem":  "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script, err := filepath.Abs(filepath.Join("..", installServer))
	if err != nil {
		t.Fatal(err)
	}
	// The default profile serves a certificate from files, which needs
	// one (docs/design/pqc.md §5.4, PQ-9).
	if !slices.Contains(args, "--tls") && !slices.Contains(args, "--profile") && !slices.Contains(args, "--cert") {
		args = append([]string{"--cert", "cert.pem", "--key", "key.pem"}, args...)
	}
	args = append([]string{script, "--admin", "alice", "--admin-key", "alice.pub", "--host", "aries.example.com", "--plan"}, args...)
	cmd := exec.Command("sh", args...) //nolint:gosec // the repository's script
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("install-server.sh %s: %v\n%s", strings.Join(args[1:], " "), err, stderr.String())
	}
	return stdout.String()
}

// TestInstallServerProfiles holds each profile to what transport.md §3
// and §11.1 give it, by its plan, which comes from the options alone. A
// default install serves HTTPS and no SSH: no sshd drop-in, no
// authorized_keys, no keys file and no keys drop-in, and the first
// admin's key in a file no sshd reads (§12.4, item 10). SSH's files
// come with --enable-ssh, or alone with ssh-only.
func TestInstallServerProfiles(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	sshFiles := []string{"sshd_config.d/00-aries.conf", ".ssh/authorized_keys", ".ssh/aries_keys", "keys.conf"}
	tests := []struct {
		name    string
		args    []string
		want    []string // lines of the plan
		without []string // what the plan must not name
	}{
		{name: "the default", args: []string{"--cert", "cert.pem", "--key", "key.pem"},
			want: []string{"profile: internet", "transports: [https]", "https: https://aries.example.com, listening on :443, TLS by files",
				"  /etc/aries/tls/cert.pem", "  /etc/aries/tls/key.pem", "  /etc/systemd/system/ariesd.service.d/https.conf",
				"  /etc/aries/admin.keys", "  /etc/aries/first-project.aries.yaml", "opens, if ufw is active: 443/tcp"},
			without: append([]string{"acme", "legacy_signing"}, sshFiles...)},
		{name: "internet with ACME, under --legacy-signing", args: []string{"--tls", "acme", "--legacy-signing"},
			want: []string{"https: https://aries.example.com, listening on :443, TLS by acme", "crypto: legacy_signing: allow, warned: the setting goes in a release by 31 March 2027",
				"  /var/lib/aries/acme/", "  /etc/systemd/system/ariesd.service.d/acme.conf"},
			without: sshFiles},
		{name: "an Ed25519 admin key, under --legacy-signing", args: []string{"--cert", "cert.pem", "--key", "key.pem", "--admin-key", "ed.pub", "--legacy-signing"},
			want: []string{"crypto: legacy_signing: allow"}, without: sshFiles},
		{name: "internet with SSH", args: []string{"--enable-ssh", "--cert", "cert.pem", "--key", "key.pem"},
			want: []string{"transports: [https, ssh]", "  /var/lib/aries/.ssh/authorized_keys", "  /etc/ssh/sshd_config.d/00-aries.conf",
				"  /etc/systemd/system/ariesd.service.d/keys.conf", "  (/var/lib/aries/.ssh/aries_keys)",
				"  /etc/ssh/ssh_host_ecdsa384_key and /etc/ssh/sshd_config.d/00-aries-hostkeys.conf, which serves it with the default keys there are, on a machine this run installs first"},
			without: []string{"admin.keys"}},
		{name: "SSH with the P-384 host key asked for", args: []string{"--enable-ssh", "--host-key", "p384"},
			want:    []string{"  /etc/ssh/ssh_host_ecdsa384_key and /etc/ssh/sshd_config.d/00-aries-hostkeys.conf, which serves it"},
			without: []string{"on a machine this run installs first"}},
		{name: "SSH with Ed25519 alone", args: []string{"--enable-ssh", "--host-key", "ed25519", "--legacy-signing"},
			want: []string{"  /etc/ssh/sshd_config.d/00-aries.conf"}, without: []string{"00-aries-hostkeys.conf"}},
		{name: "private, the company CA's files", args: []string{"--profile", "private", "--cert", "cert.pem", "--key", "key.pem"},
			want:    []string{"profile: private", "transports: [https]", "https: https://aries.example.com, listening on :443, TLS by files", "  /etc/aries/tls/cert.pem", "  /etc/aries/tls/key.pem"},
			without: append([]string{"acme"}, sshFiles...)},
		{name: "private, behind a proxy", args: []string{"--profile", "private", "--tls", "proxy", "--trusted", "10.0.0.5,10.0.1.0/24"},
			want:    []string{"https: https://aries.example.com, listening on 127.0.0.1:8443, TLS by proxy"},
			without: append([]string{"https.conf", "acme", "ufw", "/etc/aries/tls"}, sshFiles...)},
		{name: "airgapped", args: []string{"--profile", "airgapped", "--cert", "cert.pem", "--key", "key.pem", "--listen", ":8443"},
			want:    []string{"profile: airgapped", "https: https://aries.example.com:8443, listening on :8443, TLS by files", "opens, if ufw is active: 8443/tcp"},
			without: append([]string{"https.conf", "acme"}, sshFiles...)},
		{name: "airgapped with an internal ACME server", args: []string{"--profile", "airgapped", "--tls", "acme", "--legacy-signing", "--acme-directory", "https://ca.example.com/acme/directory"},
			want: []string{"https: https://aries.example.com, listening on :443, TLS by acme", "  /etc/systemd/system/ariesd.service.d/acme.conf"}, without: sshFiles},
		{name: "SSH alone", args: []string{"--profile", "ssh-only"},
			want:    []string{"profile: ssh-only", "transports: [ssh]", "  /etc/ssh/sshd_config.d/00-aries.conf", "  /var/lib/aries/.ssh/authorized_keys"},
			without: []string{"https", "ufw", "admin.keys", "acme", "/etc/aries/tls"}},
		// The bridge's AppArmor profile is SSH's: with SSH off nothing runs
		// as sshd's forced command, and the operator's rules, ariesd-default,
		// take the binary's path instead.
		{name: "AppArmor without SSH", args: []string{"--apparmor"},
			want: []string{"  /etc/apparmor.d/ariesd", "  /etc/apparmor.d/ariesd-default", "  /etc/apparmor.d/abstractions/ariesd-admin",
				"  /etc/apparmor.d/tunables/ariesd", "  /etc/systemd/system/ariesd.service.d/apparmor.conf"},
			without: append([]string{"ariesd-stdio"}, sshFiles...)},
		{name: "AppArmor with SSH", args: []string{"--apparmor", "--enable-ssh"},
			want:    []string{"  /etc/apparmor.d/ariesd", "  /etc/apparmor.d/ariesd-stdio", "  /etc/apparmor.d/abstractions/ariesd-admin"},
			without: []string{"ariesd-default"}},
		// --disable-ssh writes what SSH off writes, and removes what SSH on
		// wrote: every SSH path.
		{name: "turning SSH off", args: []string{"--disable-ssh", "--apparmor"},
			want: []string{"transports: [https]", "  /etc/aries/admin.keys", "removes, where they are:", "  /etc/ssh/sshd_config.d/00-aries.conf",
				"  /var/lib/aries/.ssh/authorized_keys", "  /var/lib/aries/.ssh/aries_keys", "  /var/lib/aries/.ssh/", "  /etc/systemd/system/ariesd.service.d/keys.conf",
				"  /etc/apparmor.d/ariesd-stdio", "  /etc/apparmor.d/ariesd-default"},
			without: append([]string{"ariesd-stdio"}, sshFiles...)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := plan(t, tc.args...)
			lines := strings.Split(out, "\n")
			for _, w := range tc.want {
				if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, w) }) {
					t.Errorf("the plan of %s lacks %q:\n%s", tc.name, w, out)
				}
			}
			// What the plan removes may name SSH's files; what it writes and
			// serves may not.
			writes, _, _ := strings.Cut(out, "removes, where they are:")
			for _, w := range tc.without {
				if strings.Contains(writes, w) {
					t.Errorf("the plan of %s writes or serves %q, which it must not:\n%s", tc.name, w, out)
				}
			}
			if removes := strings.Contains(out, "removes"); removes != slices.Contains(tc.args, "--disable-ssh") {
				t.Errorf("the plan of %s removes files: %t; want that only of --disable-ssh:\n%s", tc.name, removes, out)
			}
		})
	}
}

// TestInstallServerDisableSSHMatchesGuide holds what `--disable-ssh`
// removes to the list docs/server.md's "SSH on and off" gives, in the
// same order: every SSH path a server with SSH on has.
func TestInstallServerDisableSSHMatchesGuide(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	_, removes, ok := strings.Cut(plan(t, "--disable-ssh", "--apparmor"), "removes, where they are:\n")
	if !ok {
		t.Fatal("the plan of --disable-ssh has no list of what it removes")
	}
	var got []string
	for line := range strings.Lines(removes) {
		if p, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "  "); ok {
			got = append(got, strings.Fields(p)[0])
		}
	}
	list := match(t, guideSection(t, "### SSH on and off"), "the list of what --disable-ssh removes",
		"(?s)`install-server.sh --disable-ssh` removes, each only where it is[^\n]*\n\n(.*?)\n\n")
	var want []string
	for _, m := range regexp.MustCompile("(?m)^- `([^`]+)`").FindAllStringSubmatch(list, -1) {
		want = append(want, m[1])
	}
	if !slices.Equal(got, want) {
		t.Errorf("install-server.sh --disable-ssh removes\n  %s\n%s's \"SSH on and off\" lists\n  %s\nchange both together",
			strings.Join(got, "\n  "), serverGuide, strings.Join(want, "\n  "))
	}
}

// standInKeyDir is the directory of the key ariesd makes principals'
// stand-ins with, by default (telemetry: principals_key:): ariesd makes
// the file, and never its directory.
const standInKeyDir = "/var/lib/aries/telemetry"

// TestInstallServerAndGuideMakeTheStandInKeysDirectory holds the
// installer and the guide's setup to making the stand-in key's directory,
// and the drop-in that lets ariesd write there, in every profile and
// before ariesd starts. ariesd makes the key at start for its journal,
// whatever telemetry is on; without the directory every principal in
// the journal, the audit stream included, is `unavailable`.
func TestInstallServerAndGuideMakeTheStandInKeysDirectory(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	// The AppArmor profile's rule names the file in that directory.
	if !strings.Contains(read(t, "deploy/apparmor/tunables/ariesd"), "\n@{ariesd_principals_key}=@{ariesd_home}/telemetry/principals.key\n") {
		t.Errorf("deploy/apparmor/tunables/ariesd does not put the stand-in key in %s; change the installer, the guide and this test with it", standInKeyDir)
	}
	const dropin = "/etc/systemd/system/ariesd.service.d/stand-ins.conf"
	for _, args := range [][]string{nil, {"--enable-ssh"}, {"--profile", "ssh-only"}, {"--profile", "private", "--tls", "proxy"}, {"--disable-ssh"}} {
		out := plan(t, args...)
		writes, _, _ := strings.Cut(out, "removes, where they are:")
		lines := strings.Split(writes, "\n")
		for _, w := range []string{"  " + standInKeyDir + "/", "  " + dropin} {
			if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, w) }) {
				t.Errorf("the plan of %q does not write %q:\n%s", args, strings.TrimSpace(w), out)
			}
		}
	}

	// The installer makes the directory before the drop-in names it:
	// systemd refuses to start a unit whose ReadWritePaths is not there.
	script := read(t, installServer)
	mkdir := strings.Index(script, "\tensure_dir \"$home/telemetry\" aries aries 700\n")
	put := strings.Index(script, "\tput "+dropin+" 644 root root stand_ins_dropin\n")
	switch {
	case mkdir < 0:
		t.Errorf("%s does not make %s: ensure_dir \"$home/telemetry\" aries aries 700", installServer, standInKeyDir)
	case put < 0:
		t.Errorf("%s does not write %s with stand_ins_dropin", installServer, dropin)
	case put < mkdir:
		t.Errorf("%s writes %s before it makes %s", installServer, dropin, standInKeyDir)
	}

	// The guide's step 5 does the same, before ariesd starts.
	step := guideSection(t, "### 5. Run ariesd under systemd")
	order := []string{
		"sudo -u aries -H install -d -m 0700 " + standInKeyDir + "\n",
		"printf '[Service]\\nReadWritePaths=" + standInKeyDir + "\\n' > " + dropin + "\n",
		"systemctl enable --now ariesd\n",
	}
	at := 0
	for _, s := range order {
		i := strings.Index(step[at:], s)
		if i < 0 {
			t.Errorf("%s, step 5, lacks %q where it runs these, in this order:\n  %s", serverGuide, strings.TrimSpace(s), strings.Join(order, "  "))
			return
		}
		at += i + len(s)
	}
}

// TestInstallServerWritesNoDropinOfTheOperators holds the installer's
// drop-ins apart from the ones an operator writes for telemetry, whose
// variables may hold a token. The installer compares each file it
// writes with the guide's text and, where it differs, prints the
// difference and stops: a rerun on a server whose operator put
// Environment= lines in a file of the installer's name would stop, and
// show them. The guide and the operations skill name the operator's
// drop-in, otel.conf; telemetry.conf is the name an operator most
// likely gave it before they did.
func TestInstallServerWritesNoDropinOfTheOperators(t *testing.T) {
	t.Parallel()
	const dir = "/etc/systemd/system/ariesd.service.d/"
	writes := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\s*put `+regexp.QuoteMeta(dir)+`([A-Za-z0-9._-]+) `).FindAllStringSubmatch(read(t, installServer), -1) {
		writes[m[1]] = true
	}
	if len(writes) == 0 {
		t.Fatalf("%s writes no drop-in in %s: the test reads `put %sNAME`", installServer, dir, dir)
	}
	for _, name := range []string{"otel.conf", "telemetry.conf"} {
		if writes[name] {
			t.Errorf("%s writes %s%s, a name an operator's own drop-in for telemetry's variables has: a rerun would show it and stop", installServer, dir, name)
		}
	}
	guide := read(t, serverGuide)
	for _, section := range []string{"### Send metrics to a collector on the machine", "### Send metrics straight to a hosted backend"} {
		// Not guideSection: this one's code blocks hold shell comments.
		_, text, ok := strings.Cut(guide, "\n"+section+"\n")
		if !ok {
			t.Fatalf("%s has no heading %q", serverGuide, section)
		}
		if end := regexp.MustCompile(`\n##+ `).FindStringIndex(text); end != nil {
			text = text[:end[0]]
		}
		if !strings.Contains(text, "`"+dir+"otel.conf`") {
			t.Errorf("%s, %q, does not name the drop-in for telemetry's variables, `%sotel.conf`", serverGuide, strings.TrimPrefix(section, "### "), dir)
		}
	}
	if strings.Contains(guide, dir+"telemetry.conf") {
		t.Errorf("%s names %stelemetry.conf; the operator's drop-in is otel.conf, and the stand-ins' is stand-ins.conf", serverGuide, dir)
	}
	const skill = "plugins/aries-ops/skills/aries-ops/references/telemetry.md"
	if s := read(t, skill); !strings.Contains(s, "`"+dir+"otel.conf`") || !strings.Contains(s, "`otel.conf`") {
		t.Errorf("%s does not name the drop-in for telemetry's variables, otel.conf, for both setups", skill)
	}
}

// TestAppArmorProfilesInstalledAndParsed holds the AppArmor profiles to
// what installs and checks them: every file of deploy/apparmor but its
// README, tunables and abstractions is one the installer fetches, the
// guide's commands install and CI's parser checks, in each of its jobs;
// the bridge's is SSH's alone, and the default profile, which takes
// the binary's path without SSH, is SSH off's.
func TestAppArmorProfilesInstalledAndParsed(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(filepath.Join("..", "deploy", "apparmor"))
	if err != nil {
		t.Fatal(err)
	}
	var profiles []string
	for _, e := range entries {
		if !e.IsDir() && e.Name() != "README.md" {
			profiles = append(profiles, e.Name())
		}
	}
	if !slices.Equal(profiles, []string{"ariesd", "ariesd-default", "ariesd-stdio"}) {
		t.Errorf("deploy/apparmor holds the profile files %v; want ariesd, ariesd-default and ariesd-stdio, or change this test with what installs them", profiles)
	}
	script, ci, section := read(t, installServer), read(t, ".github/workflows/ci.yml"), guideSection(t, "## Confine ariesd with AppArmor")
	parse := "apparmor_parser -Q -K -I deploy/apparmor deploy/apparmor/" + strings.Join(profiles, " deploy/apparmor/") + "\n"
	if n := strings.Count(ci, parse); n != 2 {
		t.Errorf("ci.yml runs %q in %d jobs; want both, lint's and apparmor-26-04's", strings.TrimSpace(parse), n)
	}
	for _, p := range profiles {
		if !strings.Contains(script, "fetch deploy/apparmor/"+p+" ") {
			t.Errorf("%s does not fetch deploy/apparmor/%s", installServer, p)
		}
		if !strings.Contains(section, "deploy/apparmor/"+p+"\n") || !strings.Contains(section, "/etc/apparmor.d/"+p+"\n") {
			t.Errorf("%s's \"Confine ariesd with AppArmor\" does not download deploy/apparmor/%s and install it as /etc/apparmor.d/%s", serverGuide, p, p)
		}
	}
	for _, only := range []string{"Only with SSH on", "Only with SSH off"} {
		if !strings.Contains(section, only) {
			t.Errorf("%s's \"Confine ariesd with AppArmor\" does not say %q: the bridge's profile is SSH on's, the default profile SSH off's", serverGuide, only)
		}
	}
	if !strings.Contains(section, "deploy/apparmor/abstractions/ariesd-admin\n") || !strings.Contains(section, "/etc/apparmor.d/abstractions/ariesd-admin\n") {
		t.Errorf("%s's \"Confine ariesd with AppArmor\" does not download deploy/apparmor/abstractions/ariesd-admin and install it as /etc/apparmor.d/abstractions/ariesd-admin", serverGuide)
	}
	if !strings.Contains(script, "fetch deploy/apparmor/abstractions/ariesd-admin ") {
		t.Errorf("%s does not fetch deploy/apparmor/abstractions/ariesd-admin", installServer)
	}
}

// TestAriesdServeReadsItsAppArmorLabel holds the ariesd-serve profile to
// the read appArmorProfile makes at every start. Without the rule the
// kernel denies it, the process thinks it is unconfined, and a refused
// provider file never names the profile (p5-machine run 46916055175).
func TestAriesdServeReadsItsAppArmorLabel(t *testing.T) {
	t.Parallel()
	src := read(t, "deploy/apparmor/ariesd")
	i := strings.Index(src, "profile ariesd-serve")
	j := strings.Index(src, "profile ariesd-admin")
	if i < 0 || j < i {
		t.Fatal("deploy/apparmor/ariesd has no ariesd-serve profile before ariesd-admin")
	}
	const rule = "owner @{PROC}/@{pid}/attr/apparmor/current r,"
	if !strings.Contains(src[i:j], rule) {
		t.Errorf("ariesd-serve has no %q; without it the kernel denies the read at start", rule)
	}
}

// TestAriesdAdminReadsTheStandInKey holds the operator's commands'
// rules, which ariesd-admin and ariesd-default share, to reading the
// stand-in key and never writing it: control init and the other commands
// that write events record the operator's machine by its stand-in, and
// the daemon alone makes the file (p5-machine run 53237545026).
func TestAriesdAdminReadsTheStandInKey(t *testing.T) {
	t.Parallel()
	src := read(t, "deploy/apparmor/abstractions/ariesd-admin")
	const rule = "\nowner @{ariesd_principals_key} r,\n"
	if !strings.Contains(src, rule) {
		t.Errorf("abstractions/ariesd-admin has no %q; without it control init records its machine as unknown", strings.TrimSpace(rule))
	}
	for line := range strings.SplitSeq(src, "\n") {
		if f := strings.Fields(line); strings.Contains(line, "@{ariesd_principals_key}") && !strings.HasPrefix(strings.TrimSpace(line), "#") && strings.ContainsAny(f[len(f)-1], "wac") {
			t.Errorf("abstractions/ariesd-admin lets the operator's commands write the stand-in key: %q; the daemon alone makes it", line)
		}
	}
}

// scriptUbuntuVersions returns the Ubuntu releases the installer accepts,
// from its ubuntu_versions line.
func scriptUbuntuVersions(t *testing.T) []string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^ubuntu_versions='([0-9. ]+)'$`).FindStringSubmatch(read(t, installServer))
	if m == nil {
		t.Fatalf("%s has no ubuntu_versions='VERSION ...' line", installServer)
	}
	return strings.Fields(m[1])
}

// ubuntuReleases names versions as the guide and the installer word them,
// joining the last with conj: "Ubuntu 24.04 LTS", or "Ubuntu 24.04 LTS
// and 26.04 LTS".
func ubuntuReleases(versions []string, conj string) string {
	lts := make([]string, len(versions))
	for i, v := range versions {
		lts[i] = v + " LTS"
	}
	if len(lts) == 1 {
		return "Ubuntu " + lts[0]
	}
	return "Ubuntu " + strings.Join(lts[:len(lts)-1], ", ") + " " + conj + " " + lts[len(lts)-1]
}

// TestInstallServerVersionsMatchGuide keeps the Ubuntu releases the
// installer accepts the ones docs/server.md says are supported, and the
// ones its table of the installer's steps says step 1 checks for.
func TestInstallServerVersionsMatchGuide(t *testing.T) {
	t.Parallel()
	versions := scriptUbuntuVersions(t)
	if want := "**" + ubuntuReleases(versions, "and") + " are the supported platforms.**"; len(versions) > 1 &&
		!strings.Contains(guideSection(t, "## What a server needs"), want) {
		t.Errorf("%s accepts %s, and %s's \"What a server needs\" does not say %q; change both together",
			installServer, strings.Join(versions, " "), serverGuide, want)
	}
	steps, _ := guideTable(t)
	if len(steps) == 0 {
		t.Fatalf("%s's \"With the installer\" has no table of steps", serverGuide)
	}
	want := "Ubuntu " + strings.Join(versions, " or ")
	if row := "| 1 | " + steps[0].title + " | [What a server needs](#what-a-server-needs): " + want + ","; !strings.Contains(read(t, serverGuide), row) {
		t.Errorf("%s accepts %s, and step 1 of %s's \"With the installer\" table does not say %q; change both together",
			installServer, strings.Join(versions, " "), serverGuide, want)
	}
}

// TestInstallServerRefusesMachine checks that, with good options, the
// installer refuses before it changes anything when it is not root on a
// release it supports: off those for the system, and on one for want of
// root.
func TestInstallServerRefusesMachine(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("install-server.sh is for Linux")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root, where the installer would go on to set the machine up")
	}
	versions := scriptUbuntuVersions(t)
	want := "this installer runs only on " + ubuntuReleases(versions, "or")
	if b, err := os.ReadFile("/etc/os-release"); err == nil && regexp.MustCompile(`(?m)^ID=ubuntu$`).Match(b) {
		if m := regexp.MustCompile(`(?m)^VERSION_ID="?([0-9.]+)"?$`).FindSubmatch(b); m != nil && slices.Contains(versions, string(m[1])) {
			want = "this installer must run as root"
		}
	}
	code, stderr := runInstallServer(t, "--admin", "alice", "--admin-key", "alice.pub", "--cert", "cert.pem", "--key", "key.pem", "--dry-run")
	if code != 1 || !strings.Contains(stderr, want) || !strings.Contains(stderr, "\nfix: ") {
		t.Errorf("install-server.sh, not as root on %s = exit %d, stderr:\n%s\nwant exit 1, %q and a fix: line", runtime.GOOS, code, stderr, want)
	}
}

// TestInstallServerSQLIsTheGuides holds every statement the installer
// runs on Postgres to step 2 of docs/server.md, which an operator runs by
// hand, or has run on a managed service: each is a line of that step's
// block, so the installer makes no role or database the guide does not.
func TestInstallServerSQLIsTheGuides(t *testing.T) {
	t.Parallel()
	stmts := regexp.MustCompile(`(?m)^sql_[a-z]+="((?:CREATE|REVOKE|GRANT|ALTER) [^"]+;)"$`).FindAllStringSubmatch(read(t, installServer), -1)
	if len(stmts) < 3 {
		t.Fatalf(`%s has %d sql_NAME="STATEMENT;" lines; want the role, the database and the revoke`, installServer, len(stmts))
	}
	step := guideSection(t, "### 2. Create the role and the database")
	block := match(t, step, "step 2's SQL", "(?s)psql[^\n]*<<'EOF'\n(.*?\n)EOF\n")
	lines := strings.Split(block, "\n")
	for _, m := range stmts {
		if !slices.Contains(lines, m[1]) {
			t.Errorf("%s runs %q, which is no line of step 2's block in %s:\n%s\nchange both together", installServer, m[1], serverGuide, block)
		}
	}
}

// TestOperationsPostgresPins keeps the Postgres the installer installs,
// the oldest it accepts and the key it trusts PGDG's packages by at
// what the code and CI say: version.PostgresMajor, version.PostgresMin
// and ci.yml's PGDG_KEY_FINGERPRINT. And it keeps the Docker test
// server's Postgres, and the package the guide installs, at the same
// major version.
func TestOperationsPostgresPins(t *testing.T) {
	t.Parallel()
	script := read(t, installServer)
	fingerprint := regexp.MustCompile(`(?m)^\s*PGDG_KEY_FINGERPRINT:\s*"?([0-9A-F]{40})"?\s*$`).FindStringSubmatch(read(t, ".github/workflows/ci.yml"))
	if fingerprint == nil {
		t.Fatal("ci.yml has no PGDG_KEY_FINGERPRINT: line")
	}
	for _, c := range []struct{ what, pattern, want string }{
		{"pg_major", `(?m)^pg_major=([0-9]+)$`, version.PostgresMajor},
		{"pg_min", `(?m)^pg_min=([0-9]+)$`, strconv.Itoa(version.PostgresMin)},
		{"pgdg_key_fingerprint", `(?m)^pgdg_key_fingerprint=([0-9A-F]{40})$`, fingerprint[1]},
	} {
		m := regexp.MustCompile(c.pattern).FindStringSubmatch(script)
		switch {
		case m == nil:
			t.Errorf("%s has no line matching %s", installServer, c.pattern)
		case m[1] != c.want:
			t.Errorf("%s has %s=%s, want %s (internal/version and ci.yml); change them together", installServer, c.what, m[1], c.want)
		}
	}
	const compose = "deploy/docker/compose.yaml"
	if m := regexp.MustCompile(`(?m)^ *image: postgres:([0-9]+)\.[0-9]+@sha256:[0-9a-f]{64}$`).FindStringSubmatch(read(t, compose)); m == nil {
		t.Errorf("%s has no postgres image pinned by release and digest (postgres:MAJOR.MINOR@sha256:…)", compose)
	} else if m[1] != version.PostgresMajor {
		t.Errorf("%s runs Postgres %s, version.PostgresMajor is %s; change them together", compose, m[1], version.PostgresMajor)
	}
	if want := "apt-get install -y postgresql-" + version.PostgresMajor + "\n"; !strings.Contains(guideSection(t, "### 1. Install Postgres"), want) {
		t.Errorf("%s's step 1 does not run %q", serverGuide, strings.TrimSpace(want))
	}
}

// TestOperationsNameNoDolt keeps the database Aries left (decision 79)
// out of what sets a server up and runs it: the installer, the Docker
// test server, the AppArmor profiles, the operations skill and the
// guides for operators.
func TestOperationsNameNoDolt(t *testing.T) {
	t.Parallel()
	files := []string{installServer, serverGuide, "docs/security-model.md", "RELEASING.md"}
	for _, dir := range []string{"deploy/docker", "deploy/apparmor", "docs/deploy", "plugins/aries-ops"} {
		err := filepath.WalkDir(filepath.Join("..", filepath.FromSlash(dir)), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel("..", path)
			files = append(files, filepath.ToSlash(rel))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	dolt := regexp.MustCompile(`(?i)dolt`)
	for _, f := range files {
		for i, line := range strings.Split(read(t, f), "\n") {
			if dolt.MatchString(line) {
				t.Errorf("%s:%d names Dolt, which Aries no longer uses: %s", f, i+1, strings.TrimSpace(line))
				break
			}
		}
	}
}
