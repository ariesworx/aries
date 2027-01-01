package depcheck

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// scopeImages is deps.allow's scope for a container image that a file of
// deploy/ or a workflow runs, pinned by digest: run, never linked.
const scopeImages = "images"

// imageRepo is an image's repository as deps.allow names it: a registry
// with an optional port when it is not Docker Hub, then its path, in
// lowercase, with no tag or digest.
var imageRepo = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9.-]*\.[a-z]+(?::[0-9]+)?/)?[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*$`)

// imageDirs are where images are run from: the deployment examples, the
// chart, its examples and CI, the test server and the quickstart; and
// the workflows.
var imageDirs = []string{"deploy", ".github/workflows"}

// repoPart is an image's repository in a reference; refPart a whole
// reference, REPO[:TAG][@sha256:DIGEST].
const (
	repoPart = `(?:[a-z0-9][a-z0-9.-]*\.[a-z]+(?::[0-9]+)?/)?[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*`
	tagPart  = `[A-Za-z0-9_][A-Za-z0-9._-]*`
)

var (
	// A pin on one line, REPO[:TAG]@sha256:DIGEST, after a space, a
	// quote, an = or the line's start.
	imagePinRe = regexp.MustCompile(`(?:^|[\s"'=(])(` + repoPart + `)(?::(` + tagPart + `))?@(sha256:[0-9a-f]{64})`)
	// A reference with no digest: REPO:TAG, or a bare REPO.
	unpinnedRe = regexp.MustCompile(`^(` + repoPart + `)(?::(` + tagPart + `))?$`)
	// Where an image is named on a line of YAML: compose's and a
	// manifest's image:, a workflow's container:.
	imageKeyRe = regexp.MustCompile(`^\s*(?:-\s+)?(?:image|container):\s*"?([^"\s#]+)"?`)
	// A Dockerfile's FROM, in any case, with its stage's name.
	fromRe = regexp.MustCompile(`(?i)^\s*from\s+(?:--platform=\S+\s+)?(\S+)(?:\s+as\s+(\S+))?`)
	// A command-line --image, and a shell variable named for an image.
	imageFlagRe   = regexp.MustCompile(`--image[= ]["']?([^"'\s]+)`)
	imageAssignRe = regexp.MustCompile(`^\s*(?:export\s+)?[A-Za-z_]*(?:image|IMAGE|_node|NODE|tls_client|curl_image)[A-Za-z_]*=["']?([^"'\s]+)`)
	dockerRunRe   = regexp.MustCompile(`\bdocker\s+(?:run|pull|create)\b(.*)`)
	// A chart's values name an image over lines: repository, then tag and
	// digest among the keys of the same block.
	repositoryRe = regexp.MustCompile(`^(\s*)repository:\s*"?([^"\s#]*)"?\s*(?:#.*)?$`)
	blockKeyRe   = regexp.MustCompile(`^(\s*)([A-Za-z]+):\s*"?([^"\s#]*)"?`)
	// Tokens of a docker run that are not an image: host:port, and a
	// volume's SRC:DST.
	hostPortRe = regexp.MustCompile(`^[0-9.]+:[0-9]+$`)
)

// imagePin is one pin: where, and of what.
type imagePin struct {
	file            string
	line            int
	repo, tag, hash string
}

// imageProblem is an image that is not pinned by digest.
type imageProblem struct {
	file  string
	line  int
	image string
}

// normalRepo names Docker Hub's images as their short name does.
func normalRepo(r string) string {
	for _, p := range []string{"docker.io/library/", "index.docker.io/library/", "docker.io/", "index.docker.io/"} {
		if rest, ok := strings.CutPrefix(r, p); ok {
			return rest
		}
	}
	return r
}

// isDockerfile reports whether a file's name says it is a Dockerfile or
// a Containerfile.
func isDockerfile(file string) bool {
	b := strings.ToLower(filepath.Base(file))
	return strings.Contains(b, "dockerfile") || strings.Contains(b, "containerfile")
}

// literal reports whether a reference is written out, not a variable's,
// a template's or a shell's.
func literal(ref string) bool {
	return ref != "" && !strings.ContainsAny(ref, "${}")
}

// scanImages returns the pins in one file's text, and the images it
// names that have no digest. A comment names nothing.
func scanImages(file, text string) ([]imagePin, []imageProblem) {
	var pins []imagePin
	var unpinned []imageProblem
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	stages := map[string]bool{}
	unpinnedRef := func(n int, ref string) {
		m := unpinnedRe.FindStringSubmatch(ref)
		// An image tagged dev or local is built from this checkout, never
		// pulled (up.sh's ariesd-eval:dev, compose's aries-dev:local).
		if literal(ref) && !strings.Contains(ref, "@sha256:") && m != nil && m[2] != "dev" && m[2] != "local" {
			unpinned = append(unpinned, imageProblem{file, n, ref})
		}
	}
	// A flag's or a variable's value names an image only with a path or a
	// tag: "--image needs …" in a usage line is words.
	unpinnedNamed := func(n int, ref string) {
		if strings.ContainsAny(ref, "/:") {
			unpinnedRef(n, ref)
		}
	}
	for i, line := range lines {
		n := i + 1
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		for _, m := range imagePinRe.FindAllStringSubmatch(line, -1) {
			pins = append(pins, imagePin{file, n, normalRepo(m[1]), m[2], m[3]})
		}
		if isDockerfile(file) {
			if m := fromRe.FindStringSubmatch(line); m != nil {
				ref := m[1]
				if m[2] != "" {
					stages[strings.ToLower(m[2])] = true
				}
				if !stages[strings.ToLower(ref)] && ref != "scratch" {
					unpinnedRef(n, ref)
				}
				continue
			}
		}
		if m := imageKeyRe.FindStringSubmatch(line); m != nil {
			unpinnedRef(n, m[1])
		}
		for _, m := range imageFlagRe.FindAllStringSubmatch(line, -1) {
			unpinnedNamed(n, m[1])
		}
		if m := imageAssignRe.FindStringSubmatch(line); m != nil {
			unpinnedNamed(n, m[1])
		}
		if m := dockerRunRe.FindStringSubmatch(line); m != nil {
			for _, tok := range strings.Fields(m[1]) {
				tok = strings.Trim(tok, `"'`)
				// An option, a host:port or a volume is no image, and an
				// image is named with a tag when it is named at all.
				if strings.HasPrefix(tok, "-") || hostPortRe.MatchString(tok) || !strings.Contains(tok, ":") {
					continue
				}
				unpinnedRef(n, tok)
			}
		}
		// A values block: repository, with its tag and digest among the
		// keys that follow at its indent. An empty digest ("") is the
		// operator's to give; no digest at all is no pin.
		if m := repositoryRe.FindStringSubmatch(line); m != nil && literal(m[2]) && m[2] != "" {
			indent, repo := m[1], m[2]
			tag, digest, hasDigest := "", "", false
			for _, next := range lines[i+1:] {
				t := strings.TrimSpace(next)
				if t == "" || strings.HasPrefix(t, "#") {
					continue
				}
				k := blockKeyRe.FindStringSubmatch(next)
				if k == nil || len(k[1]) < len(indent) || (len(k[1]) == len(indent) && k[2] == "repository") {
					break
				}
				if len(k[1]) > len(indent) {
					continue
				}
				switch k[2] {
				case "tag":
					tag = k[3]
				case "digest":
					digest, hasDigest = k[3], true
				}
			}
			switch {
			case strings.HasPrefix(digest, "sha256:"):
				pins = append(pins, imagePin{file, n, normalRepo(repo), tag, digest})
			case hasDigest && digest == "":
			default:
				unpinned = append(unpinned, imageProblem{file, n, repo})
			}
		}
	}
	return pins, unpinned
}

// checkImages holds pins to deps.allow both ways: each pin's repository
// has a line at scope images and one tag and digest wherever it is
// pinned, and each images line is pinned somewhere; and every image
// named is pinned by digest.
func checkImages(pins []imagePin, unpinned []imageProblem, allow allowlist) []error {
	var errs []error
	for _, u := range unpinned {
		errs = append(errs, fmt.Errorf("%s:%d: image %s is not pinned by digest; pin it as REPO:TAG@sha256:… (AGENTS.md, rule 4)", u.file, u.line, u.image))
	}
	first := map[string]imagePin{}
	for _, p := range pins {
		switch e, ok := allow[p.repo]; {
		case !ok:
			errs = append(errs, fmt.Errorf("%s:%d: image %s is not in deps.allow; add its line, scope images, with its license, in this pull request (AGENTS.md, rule 4)", p.file, p.line, p.repo))
		case e.scope != scopeImages:
			errs = append(errs, fmt.Errorf("%s:%d: image %s is in deps.allow at scope %s, not images (line %d)", p.file, p.line, p.repo, e.scope, e.line))
		}
		f, ok := first[p.repo]
		switch {
		case !ok:
			first[p.repo] = p
		case f.hash != p.hash:
			errs = append(errs, fmt.Errorf("%s:%d: image %s is pinned at %s, but %s:%d pins it at %s; pin one digest everywhere, so that a bump is one change", p.file, p.line, p.repo, p.hash, f.file, f.line, f.hash))
		case f.tag != "" && p.tag != "" && f.tag != p.tag:
			errs = append(errs, fmt.Errorf("%s:%d: image %s is tagged %s, but %s:%d tags the same digest %s; give one tag with the digest", p.file, p.line, p.repo, p.tag, f.file, f.line, f.tag))
		case f.tag == "" && p.tag != "":
			first[p.repo] = p
		}
	}
	for _, e := range allow.sorted() {
		if _, ok := first[e.path]; e.scope == scopeImages && !ok {
			errs = append(errs, fmt.Errorf("deps.allow:%d lists the image %s, which nothing under %s pins; remove the line", e.line, e.path, strings.Join(imageDirs, " or ")))
		}
	}
	return errs
}

// TestImagesAreAllowed fails on an image run from deploy/ or a workflow
// that is not pinned by digest, that deps.allow does not list, or that
// is pinned at two digests or tags; and on an image deps.allow lists that
// nothing pins.
func TestImagesAreAllowed(t *testing.T) {
	t.Parallel()
	allow := readAllow(t)
	var pins []imagePin
	var unpinned []imageProblem
	for _, dir := range imageDirs {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(dir)), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			p, u := scanImages(rel, readFile(t, rel))
			pins = append(pins, p...)
			unpinned = append(unpinned, u...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(pins) == 0 {
		t.Fatal("no image pinned under deploy/ or in a workflow: the scan found nothing")
	}
	for _, err := range checkImages(pins, unpinned, allow) {
		t.Error(err)
	}
}

func TestCheckImages(t *testing.T) {
	t.Parallel()
	allow, err := parseAllow(`
postgres  images  PostgreSQL  2026-10-16  a database
quay.io/keycloak/keycloak  images  Apache-2.0  2026-10-16  an identity provider
example.com/lib  both  MIT  2026-10-16  a module
`)
	if err != nil {
		t.Fatal(err)
	}
	const d1 = "sha256:" + "1111111111111111111111111111111111111111111111111111111111111111"
	const d2 = "sha256:" + "2222222222222222222222222222222222222222222222222222222222222222"
	// Each case's errors, in full or by a part that is in one error alone.
	const unusedPG = "deps.allow:2 lists the image postgres, which nothing under deploy or .github/workflows pins; remove the line"
	const unusedKC = "deps.allow:3 lists the image quay.io/keycloak/keycloak, which nothing under deploy or .github/workflows pins; remove the line"
	kc := "image: quay.io/keycloak/keycloak:26.8.2@" + d1 + "\n"
	pg := "image: postgres:18.7@" + d1 + "\n"
	tests := []struct {
		name, file, text string
		want             []string
	}{
		{name: "compose", file: "deploy/docker/compose.yaml", text: "    " + pg + "    " + kc},
		{name: "shell and env", file: "deploy/ci/x.sh", text: "tls=postgres:18.7@" + d1 + "\n  NODE: \"quay.io/keycloak/keycloak:26.8.2@" + d1 + "\"\n"},
		{name: "chart values", file: "deploy/helm/values.yaml", text: "image:\n  repository: postgres\n  tag: \"18.7\"\n  digest: " + d1 + "\nother:\n  repository: quay.io/keycloak/keycloak\n  digest: " + d1 + "\n"},
		{name: "values with a comment and a key between", file: "deploy/helm/values.yaml", text: "image:\n  repository: postgres\n  # the tested major\n  pullPolicy: IfNotPresent\n  tag: \"18.7\"\n  digest: " + d1 + "\n" + kc},
		{name: "the operator's digest", file: "deploy/helm/values.yaml", text: "image:\n  repository: ghcr.io/example/ariesd\n  digest: \"\"\n" + pg + kc},
		{name: "a repository with no digest", file: "deploy/helm/values.yaml", text: "image:\n  repository: ghcr.io/example/ariesd\n  tag: v1\nnext: 1\n" + pg + kc,
			want: []string{"deploy/helm/values.yaml:2: image ghcr.io/example/ariesd is not pinned by digest"}},
		{name: "templates and variables", file: "deploy/x/compose.yaml", text: "image: ${ARIES_IMAGE:-dev:local}\nimage: {{ include \"aries.image\" . }}\n" + pg + kc},
		{name: "a Dockerfile with a stage", file: "deploy/docker/Dockerfile", text: "FROM --platform=$BUILDPLATFORM postgres:18@" + d1 + " AS build\nFROM build\nFROM scratch\nFROM quay.io/keycloak/keycloak@" + d1 + "\n"},
		{name: "a lowercase from", file: "deploy/x/Dockerfile", text: "from postgres:18\n" + kc, want: []string{"deploy/x/Dockerfile:1: image postgres:18 is not pinned by digest", unusedPG}},
		{name: "a Containerfile", file: "deploy/x/Containerfile", text: "FROM postgres:18\n" + kc, want: []string{"deploy/x/Containerfile:1: image postgres:18 is not pinned by digest", unusedPG}},
		{name: "a .dockerfile", file: "deploy/x/ariesd.dockerfile", text: "FROM postgres\n" + kc, want: []string{"deploy/x/ariesd.dockerfile:1: image postgres is not pinned by digest", unusedPG}},
		{name: "a commented-out pin is no use", file: "deploy/x.yaml", text: "# " + pg + kc, want: []string{unusedPG}},
		{name: "docker.io names the same image", file: "deploy/x.yaml", text: "image: docker.io/library/postgres:18.7@" + d1 + "\n" + kc},
		{name: "compose not pinned", file: "deploy/x/compose.yaml", text: "    image: postgres:18.7\n" + kc, want: []string{"deploy/x/compose.yaml:1: image postgres:18.7 is not pinned by digest", unusedPG}},
		{name: "a workflow's container", file: ".github/workflows/x.yml", text: "    container: postgres:18\n" + kc, want: []string{".github/workflows/x.yml:1: image postgres:18 is not pinned by digest", unusedPG}},
		{name: "kind's --image", file: "deploy/x.sh", text: "kind create cluster --image kindest/node:v1.37.0 --name x\n" + pg + kc, want: []string{"deploy/x.sh:1: image kindest/node:v1.37.0 is not pinned by digest"}},
		{name: "docker run", file: "deploy/x.sh", text: "docker run --rm --network host -v \"$work/ca.pem:/ca.pem:ro\" nginx:1.31 openssl s_client -connect 127.0.0.1:8443\n" + pg + kc, want: []string{"deploy/x.sh:1: image nginx:1.31 is not pinned by digest"}},
		{name: "docker run by variable", file: "deploy/x.sh", text: "docker run --rm \"$tls_client\" -connect \"127.0.0.1:$port\"\n" + pg + kc},
		{name: "usage words after --image", file: "deploy/x.sh", text: "--image) image=${2:?--image needs REPOSITORY@sha256:DIGEST} ;;\ndie \"give --image as REPOSITORY\"\n" + pg + kc},
		{name: "an image built here", file: "deploy/x.sh", text: "local_image=ariesd-eval:dev\n" + pg + kc},
		{name: "an image variable", file: "deploy/x.sh", text: "tls_client=nginx:1.31\n" + pg + kc, want: []string{"deploy/x.sh:1: image nginx:1.31 is not pinned by digest"}},
		{name: "not listed", file: "deploy/x.yaml", text: "image: other/image:1@" + d1 + "\n" + pg + kc, want: []string{"deploy/x.yaml:1: image other/image is not in deps.allow; add its line, scope images"}},
		{name: "a module's line", file: "deploy/x.yaml", text: "image: example.com/lib:1@" + d1 + "\n" + pg + kc, want: []string{"deploy/x.yaml:1: image example.com/lib is in deps.allow at scope both, not images (line 4)"}},
		{name: "two digests", file: "deploy/x.yaml", text: pg + "image: postgres:18.7@" + d2 + "\n" + kc, want: []string{"deploy/x.yaml:2: image postgres is pinned at " + d2 + ", but deploy/x.yaml:1 pins it at " + d1}},
		{name: "two tags of one digest", file: "deploy/x.yaml", text: pg + "image: postgres:17@" + d1 + "\n" + kc, want: []string{"deploy/x.yaml:2: image postgres is tagged 17, but deploy/x.yaml:1 tags the same digest 18.7"}},
		{name: "nothing pinned", file: "deploy/x.yaml", text: "name: x\n", want: []string{unusedPG, unusedKC}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pins, unpinned := scanImages(tc.file, tc.text)
			var got []string
			for _, err := range checkImages(pins, unpinned, allow) {
				got = append(got, err.Error())
			}
			if len(got) != len(tc.want) {
				t.Fatalf("checkImages(%q) = %q, want %d errors: %q", tc.text, got, len(tc.want), tc.want)
			}
			for _, w := range tc.want {
				if !slices.ContainsFunc(got, func(g string) bool { return strings.Contains(g, w) }) {
					t.Errorf("checkImages(%q) = %q, want one containing %q", tc.text, got, w)
				}
			}
		})
	}
}

func TestImageRepo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		ok   bool
	}{
		{"postgres", true},
		{"otel/opentelemetry-collector", true},
		{"quay.io/keycloak/keycloak", true},
		{"registry.example.com:5000/a/b", true},
		{"postgres:18", false},
		{"postgres@sha256:00", false},
		{"Postgres", false},
	} {
		if got := imageRepo.MatchString(tc.path); got != tc.ok {
			t.Errorf("imageRepo.MatchString(%q) = %v, want %v", tc.path, got, tc.ok)
		}
	}
}
