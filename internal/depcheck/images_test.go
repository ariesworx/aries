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

// imageRepo is an image's repository as a pin names it: a registry with
// an optional port when it is not Docker Hub, then its path, in
// lowercase, with no tag or digest.
var imageRepo = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9.-]*\.[a-z]+(?::[0-9]+)?/)?[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*$`)

// imageDirs are where images are run from: the deployment examples, the
// chart, its examples and CI, the test server and the quickstart; and
// the workflows.
var imageDirs = []string{"deploy", ".github/workflows"}

// A pin written on one line, REPO[:TAG]@sha256:DIGEST, after a space, a
// quote, an = or the line's start.
var imagePinRe = regexp.MustCompile(`(?:^|[\s"'=(])((?:[a-z0-9][a-z0-9.-]*\.[a-z]+(?::[0-9]+)?/)?[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*)(?::[A-Za-z0-9._-]+)?@(sha256:[0-9a-f]{64})`)

// A chart's values split a pin over lines: repository, an optional tag,
// and digest. A digest left empty is the operator's to give, and is no
// pin of this repository's.
var valuesPinRe = regexp.MustCompile(`(?m)^(\s*)repository:\s*"?([^"\s]+)"?\n(?:\s*tag:.*\n)?\s*digest:\s*"?(sha256:[0-9a-f]{64})"?`)

// A literal image a file names: compose's and a manifest's image: and a
// Dockerfile's FROM. A value with ${, $ or {{ is a variable's or a
// template's, and scratch is no image.
var (
	imageKeyRe = regexp.MustCompile(`^\s*(?:-\s+)?image:\s*"?([^"\s#]+)"?`)
	fromRe     = regexp.MustCompile(`^FROM\s+(?:--platform=\S+\s+)?(\S+)`)
)

// imagePin is one pin: where, and of what.
type imagePin struct {
	file       string
	line       int
	repo, hash string
}

// imageProblem is a literal image that is not pinned by digest.
type imageProblem struct {
	file  string
	line  int
	image string
}

// scanImages returns the pins in one file's text, and its literal images
// that have no digest.
func scanImages(file, text string) ([]imagePin, []imageProblem) {
	var pins []imagePin
	var unpinned []imageProblem
	lineOf := func(off int) int { return strings.Count(text[:off], "\n") + 1 }
	for _, m := range valuesPinRe.FindAllStringSubmatchIndex(text, -1) {
		pins = append(pins, imagePin{file, lineOf(m[4]), text[m[4]:m[5]], text[m[6]:m[7]]})
	}
	n := 0
	for line := range strings.Lines(text) {
		n++
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(strings.TrimSpace(line), "#") && !strings.Contains(line, "@sha256:") {
			continue
		}
		for _, m := range imagePinRe.FindAllStringSubmatch(line, -1) {
			pins = append(pins, imagePin{file, n, m[1], m[2]})
		}
		var literal string
		if m := imageKeyRe.FindStringSubmatch(line); m != nil {
			literal = m[1]
		} else if m := fromRe.FindStringSubmatch(line); m != nil && strings.Contains(filepath.Base(file), "Dockerfile") {
			literal = m[1]
		}
		switch {
		case literal == "", literal == "scratch", strings.ContainsAny(literal, "${}"), strings.Contains(literal, "@sha256:"):
		default:
			unpinned = append(unpinned, imageProblem{file, n, literal})
		}
	}
	return pins, unpinned
}

// checkImages holds pins to deps.allow both ways: each pin's repository
// has a line at scope images and one digest wherever it is pinned, and
// each images line is pinned somewhere; and every literal image is
// pinned by digest.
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
		if f, ok := first[p.repo]; !ok {
			first[p.repo] = p
		} else if f.hash != p.hash {
			errs = append(errs, fmt.Errorf("%s:%d: image %s is pinned at %s, but %s:%d pins it at %s; pin one digest everywhere, so that a bump is one change", p.file, p.line, p.repo, p.hash, f.file, f.line, f.hash))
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
// is pinned at two digests; and on an image deps.allow lists that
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
unused/image  images  MIT  2026-10-16  pinned nowhere
example.com/lib  both  MIT  2026-10-16  a module
`)
	if err != nil {
		t.Fatal(err)
	}
	const d1 = "sha256:" + "1111111111111111111111111111111111111111111111111111111111111111"
	const d2 = "sha256:" + "2222222222222222222222222222222222222222222222222222222222222222"
	tests := []struct {
		name, file, text string
		want             []string // each in one error; nil: only unused/image's
	}{
		{name: "compose", file: "deploy/docker/compose.yaml", text: "    image: postgres:18.7@" + d1 + "\n    image: quay.io/keycloak/keycloak:26.8.2@" + d1 + "\n"},
		{name: "shell and env", file: "deploy/ci/x.sh", text: "tls=postgres:18.7@" + d1 + "\n  NODE: \"quay.io/keycloak/keycloak@" + d1 + "\"\n"},
		{name: "chart values", file: "deploy/helm/values.yaml", text: "image:\n  repository: postgres\n  tag: \"18.7\"\n  digest: " + d1 + "\nother:\n  repository: quay.io/keycloak/keycloak\n  digest: " + d1 + "\n"},
		{name: "the operator's digest", file: "deploy/helm/values.yaml", text: "image:\n  repository: ghcr.io/example/ariesd\n  digest: \"\"\n  image: postgres@" + d1 + "\n  image: quay.io/keycloak/keycloak@" + d1 + "\n"},
		{name: "templates and variables", file: "deploy/x/compose.yaml", text: "image: ${ARIES_IMAGE:-dev:local}\nimage: {{ include \"aries.image\" . }}\nimage: postgres@" + d1 + "\nimage: quay.io/keycloak/keycloak@" + d1 + "\n"},
		{name: "a Dockerfile", file: "deploy/docker/Dockerfile", text: "FROM --platform=$BUILDPLATFORM postgres:18@" + d1 + " AS build\nFROM scratch\nFROM quay.io/keycloak/keycloak@" + d1 + "\n"},
		{name: "not pinned", file: "deploy/x/compose.yaml", text: "    image: postgres:18.7\n", want: []string{"deploy/x/compose.yaml:1: image postgres:18.7 is not pinned by digest"}},
		{name: "a FROM not pinned", file: "deploy/x/Dockerfile", text: "FROM postgres:18\n", want: []string{"deploy/x/Dockerfile:1: image postgres:18 is not pinned by digest"}},
		{name: "not listed", file: "deploy/x.yaml", text: "image: other/image:1@" + d1 + "\n", want: []string{"deploy/x.yaml:1: image other/image is not in deps.allow; add its line, scope images"}},
		{name: "a module's line", file: "deploy/x.yaml", text: "image: example.com/lib:1@" + d1 + "\n", want: []string{"image example.com/lib is in deps.allow at scope both, not images (line 5)"}},
		{name: "two digests", file: "deploy/x.yaml", text: "image: postgres:18@" + d1 + "\nimage: postgres:18@" + d2 + "\n", want: []string{"deploy/x.yaml:2: image postgres is pinned at " + d2 + ", but deploy/x.yaml:1 pins it at " + d1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pins, unpinned := scanImages(tc.file, tc.text)
			var got []string
			for _, err := range checkImages(pins, unpinned, allow) {
				got = append(got, err.Error())
			}
			want := append(slices.Clone(tc.want), "deps.allow:4 lists the image unused/image, which nothing under deploy or .github/workflows pins; remove the line")
			// A case that pins postgres or keycloak as a valid pin (with
			// "@sha256:" after its name) uses its line.
			if !strings.Contains(tc.text, "keycloak:26.8.2@") && !strings.Contains(tc.text, "keycloak@") && !strings.Contains(tc.text, "repository: quay.io/keycloak/keycloak") {
				want = append(want, "deps.allow:3 lists the image quay.io/keycloak/keycloak")
			}
			if !regexp.MustCompile(`postgres(:[0-9.]+)?@|repository: postgres\n`).MatchString(tc.text) {
				want = append(want, "deps.allow:2 lists the image postgres")
			}
			if len(got) != len(want) {
				t.Fatalf("checkImages(%q) = %q, want %d errors containing %q", tc.text, got, len(want), want)
			}
			for _, w := range want {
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
