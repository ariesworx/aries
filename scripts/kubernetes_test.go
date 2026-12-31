package scripts_test

import (
	"regexp"
	"strings"
	"testing"
)

// The kind job's Postgres fixture pins the image deploy/docker pins, so
// that it adds no image to review and a bump moves both (AGENTS.md,
// rule 4).
func TestKindPostgresPinned(t *testing.T) {
	t.Parallel()
	fixture := map[string]string{}
	for _, img := range imageLines(t, "deploy/docker/compose.yaml") {
		repo, _, _ := strings.Cut(img, ":")
		fixture[repo] = img
	}
	images := imageLines(t, "deploy/helm/ci/postgres.yaml")
	if len(images) != 1 {
		t.Fatalf("deploy/helm/ci/postgres.yaml has %d image: lines, want 1", len(images))
	}
	img := images[0]
	if !pinnedImage.MatchString(img) {
		t.Fatalf("image %s is not pinned by tag and digest", img)
	}
	repo, _, _ := strings.Cut(img, ":")
	if fixture[repo] != img {
		t.Errorf("image %s is not deploy/docker/compose.yaml's %q: pin the same one in both", img, fixture[repo])
	}
	if !strings.Contains(read(t, "deploy/helm/ci/postgres.yaml"), "TEST FIXTURE, never a recommended setup") {
		t.Error("deploy/helm/ci/postgres.yaml does not name itself a test fixture")
	}
}

// The image kind.sh makes its TLS handshake with is deploy/docker's
// nginx, pinned by digest, so that it adds no image to review.
func TestKindTLSClientPinned(t *testing.T) {
	t.Parallel()
	m := regexp.MustCompile(`(?m)^tls_client=(\S+)$`).FindStringSubmatch(read(t, "deploy/helm/ci/kind.sh"))
	if m == nil {
		t.Fatal("deploy/helm/ci/kind.sh sets no tls_client=")
	}
	var nginx string
	for _, img := range imageLines(t, "deploy/docker/compose.yaml") {
		if strings.HasPrefix(img, "nginx:") {
			nginx = img
		}
	}
	if m[1] != nginx {
		t.Errorf("kind.sh's tls_client is %s, want deploy/docker/compose.yaml's %q", m[1], nginx)
	}
}

// The kind job's node image is pinned by digest (AGENTS.md, rule 4).
func TestKindNodePinned(t *testing.T) {
	t.Parallel()
	m := regexp.MustCompile(`(?m)^  KIND_NODE: "?([^"\n]*)"?$`).FindStringSubmatch(read(t, ".github/workflows/kubernetes.yml"))
	if m == nil {
		t.Fatal("kubernetes.yml sets no KIND_NODE in its env")
	}
	if !regexp.MustCompile(`^kindest/node:v[0-9.]+@sha256:[0-9a-f]{64}$`).MatchString(m[1]) {
		t.Errorf("KIND_NODE is %q, want kindest/node:vX.Y.Z@sha256:… as kind's release notes name it", m[1])
	}
}

// Nothing a new user installs names a real host, principal or secret
// (AGENTS.md, rule 1): the chart's values that must be the operator's
// are empty, so the install refuses without them.
func TestChartDefaultsName(t *testing.T) {
	t.Parallel()
	values := read(t, "deploy/helm/aries/values.yaml")
	for _, want := range []string{
		"\nhost: \"\"\n",
		"\n  digest: \"\"\n",
		"\nadmins: []\n",
		"\npublicUrls: []\n",
	} {
		if !strings.Contains(values, want) {
			t.Errorf("deploy/helm/aries/values.yaml has no %q: a required value has a default", strings.TrimSpace(want))
		}
	}
	if n := strings.Count(values, "  secretName: \"\"\n"); n != 3 {
		t.Errorf("deploy/helm/aries/values.yaml has %d empty secretName values, want 3 (tls, dsn, principalsKey)", n)
	}
}
