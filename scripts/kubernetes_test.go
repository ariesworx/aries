package scripts_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The Kubernetes files that name images and the Postgres role: the
// evaluator's fixture and the chart's dump image.
const (
	kindPostgres = "deploy/helm/aries/examples/kind/postgres.yaml"
	kindUp       = "deploy/helm/aries/examples/kind/up.sh"
	chartValues  = "deploy/helm/aries/values.yaml"
)

// composeImage returns deploy/docker's pin of repo.
func composeImage(t *testing.T, repo string) string {
	t.Helper()
	for _, img := range imageLines(t, "deploy/docker/compose.yaml") {
		if r, _, _ := strings.Cut(img, ":"); r == repo {
			return img
		}
	}
	t.Fatalf("deploy/docker/compose.yaml pins no %s image", repo)
	return ""
}

// The evaluator's Postgres fixture pins the image deploy/docker pins, so
// that it adds no image to review and a bump moves both (AGENTS.md,
// rule 4), and names itself a fixture.
func TestKindPostgresPinned(t *testing.T) {
	t.Parallel()
	images := imageLines(t, kindPostgres)
	if len(images) != 1 {
		t.Fatalf("%s has %d image: lines, want 1", kindPostgres, len(images))
	}
	img := images[0]
	if !pinnedImage.MatchString(img) {
		t.Fatalf("image %s is not pinned by tag and digest", img)
	}
	if want := composeImage(t, "postgres"); img != want {
		t.Errorf("%s's image %s is not deploy/docker/compose.yaml's %s: pin the same one in both", kindPostgres, img, want)
	}
	if !strings.Contains(read(t, kindPostgres), "TEST FIXTURE, never a recommended setup") {
		t.Errorf("%s does not name itself a test fixture", kindPostgres)
	}
}

// The chart's dump runs deploy/docker's Postgres image, whose pg_dump is
// of the major version Aries tests, so it adds no image to review.
func TestChartDumpImagePinned(t *testing.T) {
	t.Parallel()
	m := regexp.MustCompile(`(?m)^upgradeDump:\n(?:  .*\n|\n)*?  image:\n    repository: (\S+)\n    tag: "([^"]+)"\n    digest: (sha256:[0-9a-f]{64})\n`).FindStringSubmatch(read(t, chartValues))
	if m == nil {
		t.Fatalf("%s has no upgradeDump.image with repository, tag and digest", chartValues)
	}
	if got, want := m[1]+":"+m[2]+"@"+m[3], composeImage(t, "postgres"); got != want {
		t.Errorf("upgradeDump.image is %s, want deploy/docker/compose.yaml's %s", got, want)
	}
}

// The fixture's role and database are docs/server.md's step 2, with a
// password since ariesd reaches it over TCP.
func TestKindPostgresSQLIsTheGuides(t *testing.T) {
	t.Parallel()
	step := guideSection(t, "### 2. Create the role and the database")
	lines := strings.Split(match(t, step, "step 2's SQL", "(?s)psql[^\n]*<<'EOF'\n(.*?\n)EOF\n"), "\n")
	stmts := regexp.MustCompile(`(?m)^    ((?:CREATE|REVOKE|GRANT|ALTER) [^\n]+;)$`).FindAllStringSubmatch(read(t, kindPostgres), -1)
	if len(stmts) != 3 {
		t.Fatalf("%s runs %d statements, want the role, the database and the revoke", kindPostgres, len(stmts))
	}
	for _, m := range stmts {
		s := strings.Replace(m[1], " PASSWORD :'pw';", ";", 1)
		if !slices.Contains(lines, s) {
			t.Errorf("%s runs %q, which is no line of step 2's block (less the password):\n%s", kindPostgres, m[1], strings.Join(lines, "\n"))
		}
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
	if want := composeImage(t, "nginx"); m[1] != want {
		t.Errorf("kind.sh's tls_client is %s, want deploy/docker/compose.yaml's %s", m[1], want)
	}
}

// The kind node image is pinned by digest (AGENTS.md, rule 4), and up.sh
// makes its cluster on the one CI tests.
func TestKindNodePinned(t *testing.T) {
	t.Parallel()
	m := regexp.MustCompile(`(?m)^  KIND_NODE: "?([^"\n]*)"?$`).FindStringSubmatch(read(t, ".github/workflows/kubernetes.yml"))
	if m == nil {
		t.Fatal("kubernetes.yml sets no KIND_NODE in its env")
	}
	if !regexp.MustCompile(`^kindest/node:v[0-9.]+@sha256:[0-9a-f]{64}$`).MatchString(m[1]) {
		t.Errorf("KIND_NODE is %q, want kindest/node:vX.Y.Z@sha256:… as kind's release notes name it", m[1])
	}
	up := regexp.MustCompile(`(?m)^kind_node=(\S+)$`).FindStringSubmatch(read(t, kindUp))
	if up == nil || up[1] != m[1] {
		t.Errorf("%s's kind_node is %v, want kubernetes.yml's KIND_NODE %s", kindUp, up, m[1])
	}
}

// Nothing a new user installs names a real host, principal or secret
// (AGENTS.md, rule 1): the chart's values that must be the operator's
// are empty, so the install refuses without them.
func TestChartDefaultsName(t *testing.T) {
	t.Parallel()
	values := read(t, chartValues)
	for _, want := range []string{
		"\nhost: \"\"\n",
		"\n  digest: \"\"\n",
		"\nadmins: []\n",
		"\npublicUrls: []\n",
		"\nproject:\n  id: \"\"\n  name: \"\"\n",
		"\n    configMapName: \"\"\n",
		"\n  mode: \"\"\n",
		"\n    claimName: \"\"\n",
		"\n  caSecretName: \"\"\n",
	} {
		if !strings.Contains(values, want) {
			t.Errorf("%s has no %q: a required value has a default", chartValues, strings.TrimSpace(want))
		}
	}
	if n := strings.Count(values, "  secretName: \"\"\n"); n != 3 {
		t.Errorf("%s has %d empty secretName values, want 3 (tls, dsn, principalsKey)", chartValues, n)
	}
}

// The hooks run when the design says (D5, D13): control init before the
// first install alone, the dump before every upgrade; each Job is kept
// until the next hook replaces it, so a failure's log can be read; and
// neither Job's pods carry the Service's selector.
func TestChartHooks(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ file, hook string }{
		{"deploy/helm/aries/templates/control-init-job.yaml", "pre-install"},
		{"deploy/helm/aries/templates/upgrade-dump-job.yaml", "pre-upgrade"},
		{"deploy/helm/aries/templates/hooks-configmap.yaml", "pre-install,pre-upgrade"},
	} {
		s := read(t, tt.file)
		if !strings.Contains(s, "\n    helm.sh/hook: "+tt.hook+"\n") {
			t.Errorf("%s is not a %s hook", tt.file, tt.hook)
		}
		if !strings.Contains(s, "\n    helm.sh/hook-delete-policy: before-hook-creation\n") {
			t.Errorf("%s's hook-delete-policy is not before-hook-creation alone", tt.file)
		}
		if strings.Contains(s, `"aries.selectorLabels"`) {
			t.Errorf("%s labels its pods with the Service's selector", tt.file)
		}
	}
}
