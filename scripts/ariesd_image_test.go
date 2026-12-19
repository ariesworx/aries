package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	ariesdDockerfile = "deploy/docker/ariesd.Dockerfile"
	testDockerfile   = "deploy/docker/Dockerfile"
	ariesdImageSh    = "scripts/ariesd-image.sh"
)

// TestAriesdImageDockerfile holds the production image to a static
// ariesd, a non-root user, a digest-pinned builder, and no test-server
// pieces (sshd, the test entrypoint). The Docker test server's
// Dockerfile stays the fixture it is.
func TestAriesdImageDockerfile(t *testing.T) {
	t.Parallel()
	prod := read(t, ariesdDockerfile)
	for _, want := range []string{
		"CGO_ENABLED=0",
		"FROM scratch",
		"USER 65532:65532",
		"ca-certificates.crt",
		"org.opencontainers.image.source",
		"org.opencontainers.image.version",
		"org.opencontainers.image.revision",
		"./cmd/ariesd",
	} {
		if !strings.Contains(prod, want) {
			t.Errorf("%s does not contain %q", ariesdDockerfile, want)
		}
	}
	if !regexp.MustCompile(`(?m)^FROM --platform=\$BUILDPLATFORM golang:1\.27-trixie@sha256:[0-9a-f]{64} AS build$`).MatchString(prod) {
		t.Errorf("%s does not pin the golang builder by digest", ariesdDockerfile)
	}
	for _, no := range []string{"openssh-server", "aries-entrypoint"} {
		if strings.Contains(prod, no) {
			t.Errorf("%s contains %q, which belongs to the test server", ariesdDockerfile, no)
		}
	}
	if strings.Contains(prod, "./cmd/aries ") || strings.Contains(prod, "./cmd/aries\n") {
		t.Errorf("%s builds the client; the production image is ariesd alone", ariesdDockerfile)
	}
	test := read(t, testDockerfile)
	if !strings.Contains(test, "aries-entrypoint") || !strings.Contains(test, "openssh-server") {
		t.Errorf("%s is no longer the Docker test server's image", testDockerfile)
	}
}

// TestAriesdImageReleaseWorkflow pins when the production image is built
// and when it is published: after the release gate, and only in the
// maintainer's signing run, never on the tag push that starts the build.
func TestAriesdImageReleaseWorkflow(t *testing.T) {
	t.Parallel()
	var rel struct {
		Jobs map[string]struct {
			If          string `yaml:"if"`
			Needs       any    `yaml:"needs"`
			Timeout     int    `yaml:"timeout-minutes"`
			Permissions any    `yaml:"permissions"`
			Steps       []struct {
				Uses string `yaml:"uses"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(read(t, ".github/workflows/release.yml")), &rel); err != nil {
		t.Fatal(err)
	}
	build, ok := rel.Jobs["container"]
	if !ok {
		t.Fatal("release.yml has no container job")
	}
	if build.If != "github.event_name == 'push'" {
		t.Errorf("container runs if %q, want the tag-push run", build.If)
	}
	if !needsJob(build.Needs, "gate") {
		t.Errorf("container needs %v, want gate", build.Needs)
	}
	if build.Timeout == 0 {
		t.Error("container has no timeout-minutes")
	}
	if !jobRuns(build.Steps, ariesdImageSh) || !jobRuns(build.Steps, "build") {
		t.Error("container does not build the image with scripts/ariesd-image.sh")
	}
	if jobRuns(build.Steps, "push") || jobHasPackagesWrite(build.Permissions) {
		t.Error("container publishes on the tag push; publishing waits for the signing run")
	}

	pub, ok := rel.Jobs["publish-container"]
	if !ok {
		t.Fatal("release.yml has no publish-container job")
	}
	if pub.If != "github.event_name == 'workflow_dispatch'" {
		t.Errorf("publish-container runs if %q, want the signing run", pub.If)
	}
	if !needsJob(pub.Needs, "sign-and-publish") {
		t.Errorf("publish-container needs %v, want sign-and-publish", pub.Needs)
	}
	if pub.Timeout == 0 {
		t.Error("publish-container has no timeout-minutes")
	}
	if !jobHasPackagesWrite(pub.Permissions) {
		t.Error("publish-container cannot write packages")
	}
	if !jobRuns(pub.Steps, ariesdImageSh) || !jobRuns(pub.Steps, "push") {
		t.Error("publish-container does not push with scripts/ariesd-image.sh")
	}
	var attested bool
	for _, st := range pub.Steps {
		if strings.HasPrefix(st.Uses, "actions/attest-build-provenance@") {
			attested = true
		}
	}
	if !attested {
		t.Error("publish-container does not attest the image with actions/attest-build-provenance")
	}
	if !jobRuns(pub.Steps, "DIGEST") && !jobRuns(pub.Steps, "digest") {
		t.Error("publish-container does not emit the image digest")
	}

	sign := rel.Jobs["sign-and-publish"]
	if jobRuns(sign.Steps, "ghcr.io") || jobHasPackagesWrite(sign.Permissions) {
		t.Error("sign-and-publish publishes the container; that is publish-container's")
	}
}

// TestAriesdImageCIBuilds holds CI to building the production image on
// every pull request, without publishing it.
func TestAriesdImageCIBuilds(t *testing.T) {
	t.Parallel()
	ci := read(t, ".github/workflows/ci.yml")
	if !strings.Contains(ci, ariesdImageSh) {
		t.Errorf("ci.yml does not run %s", ariesdImageSh)
	}
	if strings.Contains(ci, "ghcr.io") {
		t.Error("ci.yml names ghcr.io; pull requests build the image and do not publish it")
	}
}

func TestAriesdImageScript(t *testing.T) {
	t.Parallel()
	script := read(t, ariesdImageSh)
	for _, want := range []string{
		"linux/amd64",
		"linux/arm64",
		"ghcr.io",
		"ariesd",
		"--read-only",
		"65532",
		"--load",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("%s does not contain %q", ariesdImageSh, want)
		}
	}
	if strings.Contains(script, "type=oci") {
		t.Errorf("%s exports an OCI layout; GitHub's docker driver cannot", ariesdImageSh)
	}
	if strings.Contains(script, "docker/login-action") || strings.Contains(script, "docker/build-push-action") {
		t.Errorf("%s uses a Docker Action; the runner's docker is enough and needs no new deps.allow line", ariesdImageSh)
	}
}

// TestAriesdImageBuilds builds both architectures when asked. The gate
// does not require Docker; CI's ariesd-image job sets ARIESD_IMAGE_TEST
// and runs this, and a contributor with Docker can too.
func TestAriesdImageBuilds(t *testing.T) {
	t.Parallel()
	if os.Getenv("ARIESD_IMAGE_TEST") == "" {
		t.Skip("set ARIESD_IMAGE_TEST=1 to build the production image")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("ARIESD_IMAGE_TEST is set and docker is not on PATH")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.Join(root, ariesdImageSh), "build") //nolint:gosec // the repository's script
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "VERSION=v0.0.0-test", "REVISION=test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s build: %v\n%s", ariesdImageSh, err, out)
	}
}

func needsJob(v any, want string) bool {
	switch n := v.(type) {
	case string:
		return n == want
	case []any:
		for _, s := range n {
			if s == want {
				return true
			}
		}
	}
	return false
}

func jobRuns(steps []struct {
	Uses string `yaml:"uses"`
	Run  string `yaml:"run"`
}, want string) bool {
	for _, st := range steps {
		if strings.Contains(st.Run, want) {
			return true
		}
	}
	return false
}

func jobHasPackagesWrite(p any) bool {
	m, ok := p.(map[string]any)
	if !ok {
		return false
	}
	return m["packages"] == "write"
}
