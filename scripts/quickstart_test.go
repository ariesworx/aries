package scripts_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/exectest"
	"github.com/ariesworx/aries/internal/store"
)

const (
	quickstartTemplate = "deploy/quickstart/compose.in.yaml"
	quickstartCompose  = "deploy/quickstart/compose.yaml"
)

// includeLine is a template line that writes a repository file in: its
// indentation, then @include and the file's path from the root.
var includeLine = regexp.MustCompile(`^( *)@include (\S+)$`)

// renderQuickstart writes each file the template includes in at the
// include's indentation, with every $ doubled, which Compose reads as
// one: the files are scripts and dashboards whose $ is their own.
func renderQuickstart(t *testing.T) []byte {
	t.Helper()
	tmpl, err := os.ReadFile(filepath.Join("..", quickstartTemplate))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for line := range strings.Lines(string(tmpl)) {
		m := includeLine.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
		if m == nil {
			out.WriteString(line)
			continue
		}
		b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(m[2]))) //nolint:gosec // a file of this repository, named by its template
		if err != nil {
			t.Fatalf("%s includes %s: %v", quickstartTemplate, m[2], err)
		}
		if !bytes.HasSuffix(b, []byte("\n")) {
			t.Fatalf("%s does not end in a newline, which the config's block keeps", m[2])
		}
		for l := range strings.Lines(string(b)) {
			l = strings.TrimSuffix(l, "\n")
			if l != "" {
				out.WriteString(m[1] + strings.ReplaceAll(l, "$", "$$"))
			}
			out.WriteString("\n")
		}
	}
	return out.Bytes()
}

// The quickstart is one file a person downloads, so the scripts and
// settings its services read are written into it rather than mounted
// beside it. Each has one source in the repository: the file is
// generated from the template, and this test fails when it is not what
// the template and those files make. Run it with -update to write it.
func TestQuickstartCompose(t *testing.T) {
	t.Parallel()
	want := renderQuickstart(t)
	path := filepath.Join("..", quickstartCompose)
	if *update {
		if err := os.WriteFile(path, want, 0o644); err != nil { //nolint:gosec // a file of this repository, which people download
			t.Fatal(err)
		}
	}
	if got := read(t, quickstartCompose); got != string(want) {
		t.Errorf("%s is not what %s and the files it includes make: run go test ./scripts/ -run TestQuickstartCompose -update", quickstartCompose, quickstartTemplate)
	}
}

// Each config in the generated file holds its file byte for byte once
// its $$ is read as $, so the indentation and the escaping lose
// nothing. The test reads $$ by the rule the generator writes it by,
// Compose's, and so cannot show that Compose reads it so: the evidence
// for that is quickstart.yml's live run, whose scripts would fail with
// a $ lost or doubled.
func TestQuickstartConfigsRoundTrip(t *testing.T) {
	t.Parallel()
	var doc struct {
		Configs map[string]struct {
			Content string `yaml:"content"`
		} `yaml:"configs"`
	}
	if err := yaml.Unmarshal(renderQuickstart(t), &doc); err != nil {
		t.Fatalf("the generated compose file is not YAML: %v", err)
	}
	tmpl, err := os.ReadFile(filepath.Join("..", quickstartTemplate))
	if err != nil {
		t.Fatal(err)
	}
	// The template names each config before the include under it.
	configName := regexp.MustCompile(`(?m)^  ([a-z-]+):\n    content: \|\n *@include (\S+)$`)
	found := configName.FindAllStringSubmatch(string(tmpl), -1)
	if len(found) == 0 || len(found) != len(doc.Configs) {
		t.Fatalf("the template includes %d files under configs, and the generated file has %d configs", len(found), len(doc.Configs))
	}
	for _, m := range found {
		got := strings.ReplaceAll(doc.Configs[m[1]].Content, "$$", "$")
		if got != read(t, m[2]) {
			t.Errorf("config %s is not %s as Compose reads it", m[1], m[2])
		}
	}
}

// pinnedImage is a reference pinned by digest, with a tag that says
// which release it is.
var pinnedImage = regexp.MustCompile(`^[a-z0-9./-]+:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$`)

// imageLines returns the values of the image: lines of a compose file.
func imageLines(t *testing.T, path string) []string {
	t.Helper()
	var images []string
	for _, m := range regexp.MustCompile(`(?m)^ +image: (\S.*)$`).FindAllStringSubmatch(read(t, path), -1) {
		images = append(images, m[1])
	}
	return images
}

// Every image the quickstart runs is pinned by digest, and is the one
// the Docker test server pins, so that the quickstart adds no image to
// review and a bump moves both (AGENTS.md, rule 4). The ariesd image is
// the exception until a release publishes it: QUICKSTART_ARIESD names
// a build, and the file refuses to start without one.
func TestQuickstartImagesPinned(t *testing.T) {
	t.Parallel()
	fixture := map[string]string{}
	for _, img := range imageLines(t, "deploy/docker/compose.yaml") {
		repo, _, _ := strings.Cut(img, ":")
		fixture[repo] = img
	}
	const pending = `${QUICKSTART_ARIESD:?`
	images := imageLines(t, quickstartTemplate)
	if len(images) == 0 {
		t.Fatal("the template has no image: lines")
	}
	for _, img := range images {
		if strings.HasPrefix(img, pending) {
			continue
		}
		if !pinnedImage.MatchString(img) {
			t.Errorf("image %s is not pinned by tag and digest", img)
			continue
		}
		repo, _, _ := strings.Cut(img, ":")
		if fixture[repo] != img {
			t.Errorf("image %s is not deploy/docker/compose.yaml's %q: pin the same one in both", img, fixture[repo])
		}
	}
}

// Everything the quickstart publishes listens on loopback alone: it is
// for evaluation on one machine, and Grafana lets anyone in.
func TestQuickstartPortsLoopback(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", quickstartTemplate))
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(b), "\nservices:\n")
	ports := regexp.MustCompile(`(?m)^ +ports:\n((?: +(?:- .*|#.*)\n)+)`).FindAllStringSubmatch(after, -1)
	if len(ports) == 0 {
		t.Fatal("the template publishes no port")
	}
	for _, p := range ports {
		for _, line := range strings.Split(strings.TrimSpace(p[1]), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") {
				continue
			}
			if !strings.HasPrefix(line, "- 127.0.0.1:") {
				t.Errorf("port %s is not on 127.0.0.1", line)
			}
		}
	}
}

// setup.sh makes the person's key with openssl, a P-384 key in PEM, and
// writes its public half in authorized_keys form with shell alone, for
// ariesd's control init. The line must be the key aries offers when it
// reads the private key, as the client does (ssh.ParsePrivateKey).
func TestQuickstartSetupPublicKey(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"bash", "openssl", "base64"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s on PATH", tool)
		}
	}
	dir := t.TempDir()
	key := filepath.Join(dir, "person.key")
	if out, err := exec.Command("openssl", "genpkey", "-algorithm", "EC", "-pkeyopt", "ec_paramgen_curve:P-384", "-out", key).CombinedOutput(); err != nil { //nolint:gosec // a file in the test's directory
		t.Fatalf("openssl genpkey: %v: %s", err, out)
	}
	script, err := filepath.Abs(filepath.Join("..", "deploy", "quickstart", "setup.sh"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", "-c", `source "$1" && ssh_pub "$2"`, "bash", script, key).Output() //nolint:gosec // the repository's script, on a key the test made
	if err != nil {
		t.Fatalf("ssh_pub: %v", err)
	}
	pub, _, _, rest, err := ssh.ParseAuthorizedKey(out)
	if err != nil {
		t.Fatalf("ssh_pub's line %q is not an authorized_keys line: %v", out, err)
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		t.Errorf("ssh_pub printed more than one line: %q", out)
	}
	if pub.Type() != ssh.KeyAlgoECDSA384 {
		t.Errorf("ssh_pub's key is %s, not %s", pub.Type(), ssh.KeyAlgoECDSA384)
	}
	pem, err := os.ReadFile(key) //nolint:gosec // the key the test made
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		t.Fatalf("aries cannot read openssl's key: %v", err)
	}
	if !bytes.Equal(signer.PublicKey().Marshal(), pub.Marshal()) {
		t.Errorf("ssh_pub's key %s is not the private key's %s", ssh.FingerprintSHA256(pub), ssh.FingerprintSHA256(signer.PublicKey()))
	}
}

// The quickstart names no real host or principal (AGENTS.md, rule 1):
// its people are alice and bob, its hosts localhost and the project's
// own repository.
func TestQuickstartNamesNoOne(t *testing.T) {
	t.Parallel()
	for _, f := range []string{quickstartTemplate, "deploy/quickstart/setup.sh"} {
		for _, m := range regexp.MustCompile(`https?://([a-z0-9.-]+)`).FindAllStringSubmatch(read(t, f), -1) {
			switch m[1] {
			case "127.0.0.1", "localhost", "keycloak.localhost", "observe", "raw.githubusercontent.com":
			default:
				t.Errorf("%s names the host %s: %s", f, m[1], m[0])
			}
		}
	}
}

// The scripts that name a principal from a person's input refuse the
// names the server keeps for itself, every one of them: a key under one
// would be refused by the server only later, with less said.
func TestScriptsRefuseReservedPrincipals(t *testing.T) {
	t.Parallel()
	want := slices.Sorted(slices.Values(store.ReservedPrincipals))
	reserved := regexp.MustCompile(`(?m)^ *case \$[a-z_]+ in ([a-z|. -]+)\)$`)
	for _, f := range []string{"deploy/quickstart/setup.sh", "deploy/docker/entrypoint.sh"} {
		m := reserved.FindStringSubmatch(read(t, f))
		if m == nil {
			t.Errorf("%s has no case that refuses the reserved names", f)
			continue
		}
		var got []string
		for _, n := range strings.Split(m[1], "|") {
			got = append(got, strings.TrimSpace(n))
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s refuses %v; the server reserves %v (store.ReservedPrincipals)", f, got, want)
		}
	}
}

// setup.sh takes the identity profile as on when Keycloak's container
// answers to its alias on the compose network. A name under .localhost
// may resolve without it, to loopback, where the host's resolver
// answers for every such name (RFC 6761), as a CI runner's does: that
// is not Keycloak, and setup must not wait for it. getent is a stand-in
// that answers as the resolver would.
func TestQuickstartIdentityOnlyWithKeycloak(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash on PATH")
	}
	script, err := filepath.Abs(filepath.Join("..", "deploy", "quickstart", "setup.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, answer string
		on           bool
	}{
		{"keycloak's container", "172.18.0.5      STREAM keycloak.localhost\n172.18.0.5      DGRAM\n", true},
		{"loopback, from the host's resolver", "127.0.0.1       STREAM keycloak.localhost\n", false},
		{"no answer", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bin := t.TempDir()
			stub := "#!/bin/sh\nprintf '%s' '" + tc.answer + "'\n[ -n '" + strings.TrimSpace(tc.answer) + "' ]\n"
			if err := exectest.WriteFile(filepath.Join(bin, "getent"), []byte(stub), 0o755); err != nil { //nolint:gosec // the test's stand-in, in its own directory
				t.Fatal(err)
			}
			cmd := exec.Command("bash", "-c", `source "$1" && identity_on`, "bash", script) //nolint:gosec // the repository's script
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			err := cmd.Run()
			if got := err == nil; got != tc.on {
				t.Errorf("identity_on is %v, want %v (%v)", got, tc.on, err)
			}
		})
	}
}
