package scripts_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
	"golang.org/x/crypto/ssh"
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
		b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(m[2])))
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
	if *updateBrief {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is not what %s and the files it includes make: run go test ./scripts/ -run TestQuickstartCompose -update", quickstartCompose, quickstartTemplate)
	}
}

// Each config in the generated file holds its file byte for byte once
// Compose has read its $$ as $, so the indentation and the escaping
// lose nothing.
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
		want, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(m[2])))
		if err != nil {
			t.Fatal(err)
		}
		got := strings.ReplaceAll(doc.Configs[m[1]].Content, "$$", "$")
		if got != string(want) {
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
	b, err := os.ReadFile(filepath.Join("..", path))
	if err != nil {
		t.Fatal(err)
	}
	var images []string
	for _, m := range regexp.MustCompile(`(?m)^ +image: (\S.*)$`).FindAllStringSubmatch(string(b), -1) {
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
	if out, err := exec.Command("openssl", "genpkey", "-algorithm", "EC", "-pkeyopt", "ec_paramgen_curve:P-384", "-out", key).CombinedOutput(); err != nil {
		t.Fatalf("openssl genpkey: %v: %s", err, out)
	}
	script, err := filepath.Abs(filepath.Join("..", "deploy", "quickstart", "setup.sh"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", "-c", `source "$1" && ssh_pub "$2"`, "bash", script, key).Output()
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
	pem, err := os.ReadFile(key)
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
		b, err := os.ReadFile(filepath.Join("..", f))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`https?://([a-z0-9.-]+)`).FindAllStringSubmatch(string(b), -1) {
			switch host := m[1]; {
			case host == "127.0.0.1", host == "localhost", host == "keycloak.localhost", host == "raw.githubusercontent.com":
			default:
				t.Errorf("%s names the host %s: %s", f, host, m[0])
			}
		}
	}
}
