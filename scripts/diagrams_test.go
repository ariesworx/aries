package scripts_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// diagramsDir holds the diagrams the pages show, exported from Figma as
// SVG, and their style guide (assets/diagrams/README.md).
const diagramsDir = "assets/diagrams"

// maxDiagramBytes caps one diagram's SVG (the style guide's size cap).
const maxDiagramBytes = 64 << 10

const (
	svgNS   = "http://www.w3.org/2000/svg"
	xlinkNS = "http://www.w3.org/1999/xlink"
)

// genericFonts are CSS's generic font families, one of which ends every
// font-family of a diagram, so that a missing font never falls back to a
// serif.
var genericFonts = []string{
	"serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui",
	"ui-serif", "ui-sans-serif", "ui-monospace", "ui-rounded", "math", "emoji", "fangsong",
}

var (
	cssURL        = regexp.MustCompile(`(?i)url\(\s*(['"]?)([^)]*?)['"]?\s*\)`)
	cssFontFamily = regexp.MustCompile(`(?i)font-family\s*:\s*([^;}]+)`)
)

// checkSVG holds one diagram to the SVG rule (assets/diagrams/README.md):
// at most maxDiagramBytes; well-formed XML whose root is an <svg> with a
// viewBox; no DOCTYPE, entity or processing instruction but the XML
// declaration; only elements of the SVG namespace, and no <script> or
// <foreignObject>; no on* attribute; href and xlink:href only to a
// fragment; url() only to a fragment, and no @import or CSS escape; and
// every font-family ending in a generic family. It returns every
// violation it finds.
func checkSVG(b []byte) []error {
	var errs []error
	if len(b) > maxDiagramBytes {
		errs = append(errs, fmt.Errorf("is %d bytes, over the cap of %d", len(b), maxDiagramBytes))
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = true
	var (
		stack []string // the open elements' local names
		root  bool
	)
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return append(errs, fmt.Errorf("is not well-formed XML: %w", err))
		}
		switch tok := tok.(type) {
		case xml.Directive:
			errs = append(errs, errors.New("has a DOCTYPE or an entity declaration"))
		case xml.ProcInst:
			if tok.Target != "xml" {
				errs = append(errs, fmt.Errorf("has the processing instruction <?%s?>", tok.Target))
			}
		case xml.StartElement:
			name := tok.Name.Local
			if len(stack) == 0 {
				if root {
					errs = append(errs, errors.New("has more than one root element"))
				}
				root = true
				if name != "svg" || tok.Name.Space != svgNS {
					errs = append(errs, fmt.Errorf("has the root <%s>, not an <svg> in the SVG namespace", name))
				} else if attr(tok, "", "viewBox") == "" {
					errs = append(errs, errors.New("has no viewBox on its <svg>"))
				}
			}
			stack = append(stack, name)
			switch {
			case tok.Name.Space != svgNS:
				errs = append(errs, fmt.Errorf("has <%s>, outside the SVG namespace", name))
			case strings.EqualFold(name, "script"), strings.EqualFold(name, "foreignObject"):
				errs = append(errs, fmt.Errorf("has a <%s>", name))
			}
			for _, a := range tok.Attr {
				errs = append(errs, checkSVGAttr(name, a)...)
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 && stack[len(stack)-1] == "style" {
				errs = append(errs, checkCSS("<style>", string(tok))...)
			}
		}
	}
	if !root {
		errs = append(errs, errors.New("has no root element"))
	}
	return errs
}

// checkSVGAttr checks one attribute of the element el.
func checkSVGAttr(el string, a xml.Attr) []error {
	name := a.Name.Local
	where := fmt.Sprintf("<%s %s>", el, name)
	switch {
	case strings.HasPrefix(strings.ToLower(name), "on"):
		return []error{fmt.Errorf("has the event handler %s", where)}
	case name == "href" && (a.Name.Space == "" || a.Name.Space == xlinkNS):
		if !strings.HasPrefix(a.Value, "#") {
			return []error{fmt.Errorf("has %s=%q, which is not a #fragment of the file", where, a.Value)}
		}
		return nil
	case a.Name.Space == "" && name == "font-family":
		return checkFontFamily(where, a.Value)
	}
	return checkCSS(where, a.Value)
}

// checkCSS checks CSS, a <style>'s text or an attribute's value, which
// may hold url() and, in a style, font-family declarations.
func checkCSS(where, css string) []error {
	var errs []error
	if strings.Contains(css, `\`) {
		errs = append(errs, fmt.Errorf("has a CSS escape in %s", where))
	}
	if strings.Contains(strings.ToLower(css), "@import") {
		errs = append(errs, fmt.Errorf("has an @import in %s", where))
	}
	for _, m := range cssURL.FindAllStringSubmatch(css, -1) {
		if !strings.HasPrefix(m[2], "#") {
			errs = append(errs, fmt.Errorf("has url(%s) in %s, which is not a #fragment of the file", m[2], where))
		}
	}
	for _, m := range cssFontFamily.FindAllStringSubmatch(css, -1) {
		errs = append(errs, checkFontFamily(where, m[1])...)
	}
	return errs
}

// checkFontFamily requires a font-family list to end in a generic family.
func checkFontFamily(where, list string) []error {
	fams := strings.Split(list, ",")
	last := strings.ToLower(strings.Trim(strings.TrimSpace(fams[len(fams)-1]), `'"`))
	if !slices.Contains(genericFonts, last) {
		return []error{fmt.Errorf("has the font-family %q in %s, which does not end in a generic family such as sans-serif or monospace", strings.TrimSpace(list), where)}
	}
	return nil
}

func attr(e xml.StartElement, space, local string) string {
	for _, a := range e.Attr {
		if a.Name.Space == space && a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// TestCheckSVG holds the checker to the rule, case by case; the fixture
// is shaped as Figma exports a frame.
func TestCheckSVG(t *testing.T) {
	t.Parallel()
	figma, err := os.ReadFile(filepath.Join("testdata", "diagrams", "figma-export.svg"))
	if err != nil {
		t.Fatal(err)
	}
	const head = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 960 400">`
	tests := []struct {
		name string
		svg  string
		want []string // a substring of each error, in order; none for a pass
	}{
		{name: "Figma's export", svg: string(figma)},
		{name: "fragment references", svg: head + `<defs><marker id="h"><path d="M0 0"/></marker><linearGradient id="g"/></defs>` +
			`<use href="#h"/><use xlink:href="#h"/><rect fill="url(#g)" style="fill: url('#g')"/></svg>`},
		{name: "a style with fonts", svg: head + `<style>.a{font-family:"Helvetica", Arial, sans-serif} .b{font-family: Menlo, monospace;}</style></svg>`},
		{name: "too big", svg: head + strings.Repeat(" ", maxDiagramBytes) + `</svg>`, want: []string{"over the cap"}},
		{name: "not XML", svg: head + `<g></svg>`, want: []string{"not well-formed"}},
		{name: "empty", svg: ``, want: []string{"no root element"}},
		{name: "root not svg", svg: `<g xmlns="http://www.w3.org/2000/svg"/>`, want: []string{"root <g>"}},
		{name: "no namespace", svg: `<svg viewBox="0 0 1 1"/>`, want: []string{"root <svg>", "outside the SVG namespace"}},
		{name: "no viewBox", svg: `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"/>`, want: []string{"no viewBox"}},
		{name: "doctype", svg: `<!DOCTYPE svg [<!ENTITY x "y">]>` + head + `</svg>`, want: []string{"DOCTYPE"}},
		{name: "stylesheet instruction", svg: `<?xml-stylesheet href="https://example.com/a.css"?>` + head + `</svg>`, want: []string{"<?xml-stylesheet?>"}},
		{name: "script", svg: head + `<script>alert(1)</script></svg>`, want: []string{"<script>"}},
		{name: "foreignObject", svg: head + `<foreignObject><div xmlns="http://www.w3.org/1999/xhtml"/></foreignObject></svg>`, want: []string{"<foreignObject>", "<div>, outside"}},
		{name: "event handler", svg: head + `<rect onclick="alert(1)"/></svg>`, want: []string{"event handler <rect onclick>"}},
		{name: "event handler on root", svg: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1" onload="x()"/>`, want: []string{"<svg onload>"}},
		{name: "external href", svg: head + `<a href="https://example.com/"><text>x</text></a></svg>`, want: []string{`<a href>="https://example.com/"`}},
		{name: "external xlink:href", svg: head + `<image xlink:href="https://example.com/a.png"/></svg>`, want: []string{"<image href>"}},
		{name: "data image", svg: head + `<image href="data:image/png;base64,AAAA"/></svg>`, want: []string{"not a #fragment"}},
		{name: "relative href", svg: head + `<use href="other.svg#x"/></svg>`, want: []string{"not a #fragment"}},
		{name: "external url in an attribute", svg: head + `<rect fill="url(https://example.com/p.svg#g)"/></svg>`, want: []string{"url(https://example.com/p.svg#g)"}},
		{name: "external url in a style", svg: head + `<style>@font-face{font-family:X;src:url("https://example.com/x.woff2")}</style></svg>`, want: []string{"url(https://example.com/x.woff2)", "font-family \"X\""}},
		{name: "import", svg: head + `<style>@import "https://example.com/a.css";</style></svg>`, want: []string{"@import"}},
		{name: "css escape", svg: head + `<style>.a{background:\75rl(https://example.com/)}</style></svg>`, want: []string{"CSS escape"}},
		{name: "font without a generic family", svg: head + `<text font-family="Inter">x</text></svg>`, want: []string{`font-family "Inter"`}},
		{name: "font in a style attribute", svg: head + `<text style="font-family: 'Helvetica Neue'">x</text></svg>`, want: []string{`font-family "'Helvetica Neue'"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			errs := checkSVG([]byte(tt.svg))
			if len(errs) != len(tt.want) {
				t.Fatalf("checkSVG = %v, want %d errors matching %q", errs, len(tt.want), tt.want)
			}
			for i, w := range tt.want {
				if !strings.Contains(errs[i].Error(), w) {
					t.Errorf("error %d = %q, want it to contain %q", i, errs[i], w)
				}
			}
		})
	}
}

// diagramImage is an image a page shows.
type diagramImage struct {
	line        int
	alt, target string
}

var (
	mdImage  = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)\)`)
	htmlImg  = regexp.MustCompile(`(?is)<img\b[^>]*>`)
	htmlAttr = regexp.MustCompile(`(?is)\b(src|alt)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

// pageImages returns the images of a page, ![alt](target) and
// <img src alt>, outside fenced and inline code. An image's alt text may
// run over several lines, as the pages are wrapped.
func pageImages(b []byte) []diagramImage {
	lines := bytes.Split(b, []byte("\n"))
	inFence := false
	var fenceMark byte
	for i, line := range lines {
		s := bytes.TrimLeft(line, " \t")
		n := 0
		for n < len(s) && (s[n] == '`' || s[n] == '~') && s[n] == s[0] {
			n++
		}
		switch {
		case !inFence && n >= 3:
			inFence, fenceMark = true, s[0]
			lines[i] = nil
		case inFence:
			if n >= 3 && s[0] == fenceMark {
				inFence = false
			}
			lines[i] = nil
		default:
			lines[i] = stripInlineCode(line)
		}
	}
	text := bytes.Join(lines, []byte("\n"))
	lineOf := func(off int) int { return bytes.Count(text[:off], []byte("\n")) + 1 }
	var out []diagramImage
	for _, m := range mdImage.FindAllSubmatchIndex(text, -1) {
		out = append(out, diagramImage{line: lineOf(m[0]), alt: string(text[m[2]:m[3]]), target: string(text[m[4]:m[5]])})
	}
	for _, m := range htmlImg.FindAllIndex(text, -1) {
		img := diagramImage{line: lineOf(m[0])}
		for _, a := range htmlAttr.FindAllSubmatch(text[m[0]:m[1]], -1) {
			v := string(a[2]) + string(a[3])
			if strings.EqualFold(string(a[1]), "src") {
				img.target = v
			} else {
				img.alt = v
			}
		}
		out = append(out, img)
	}
	return out
}

// checkDiagramLinks holds the diagrams, by repository path, to the pages
// that show them, page path to Markdown: every diagram is shown by some
// page, and every image of diagramsDir a page shows has alt text and is
// a diagram.
func checkDiagramLinks(diagrams []string, pages map[string][]byte) []error {
	var errs []error
	shown := map[string]bool{}
	names := make([]string, 0, len(pages))
	for p := range pages {
		names = append(names, p)
	}
	slices.Sort(names)
	for _, p := range names {
		for _, img := range pageImages(pages[p]) {
			target, _, _ := strings.Cut(img.target, "#")
			target = path.Join(path.Dir(p), target)
			if !strings.HasPrefix(target, diagramsDir+"/") {
				continue
			}
			if !slices.Contains(diagrams, target) {
				errs = append(errs, fmt.Errorf("%s:%d: shows %s, which is not a diagram of %s", p, img.line, img.target, diagramsDir))
				continue
			}
			shown[target] = true
			if strings.TrimSpace(img.alt) == "" {
				errs = append(errs, fmt.Errorf("%s:%d: shows %s with no alt text; fix: say in the alt text what the diagram shows", p, img.line, img.target))
			}
		}
	}
	for _, d := range diagrams {
		if !shown[d] {
			errs = append(errs, fmt.Errorf("%s is shown by no page; fix: show it on its page with alt text, or remove it", d))
		}
	}
	return errs
}

func TestCheckDiagramLinks(t *testing.T) {
	t.Parallel()
	const d = diagramsDir + "/concepts-issue-lifecycle.svg"
	tests := []struct {
		name  string
		pages map[string][]byte
		want  []string
	}{
		{name: "shown from docs", pages: map[string][]byte{"docs/concepts.md": []byte("![An issue is open until\nstart claims it.](../assets/diagrams/concepts-issue-lifecycle.svg)\n")}},
		{name: "shown from the root", pages: map[string][]byte{"README.md": []byte("![Lifecycle](assets/diagrams/concepts-issue-lifecycle.svg)")}},
		{name: "shown as html", pages: map[string][]byte{"README.md": []byte(`<img alt="Lifecycle" src="assets/diagrams/concepts-issue-lifecycle.svg">`)}},
		{name: "shown by none", pages: map[string][]byte{"README.md": []byte("no images")}, want: []string{"shown by no page"}},
		{name: "only in a fence", pages: map[string][]byte{"README.md": []byte("```\n![x](assets/diagrams/concepts-issue-lifecycle.svg)\n```\n")}, want: []string{"shown by no page"}},
		{name: "only in inline code", pages: map[string][]byte{"README.md": []byte("`![x](assets/diagrams/concepts-issue-lifecycle.svg)`")}, want: []string{"shown by no page"}},
		{name: "no alt", pages: map[string][]byte{"docs/concepts.md": []byte("text\n![](../assets/diagrams/concepts-issue-lifecycle.svg)")}, want: []string{"docs/concepts.md:2: shows ../assets/diagrams/concepts-issue-lifecycle.svg with no alt text"}},
		{name: "blank alt in html", pages: map[string][]byte{"README.md": []byte(`<img src="assets/diagrams/concepts-issue-lifecycle.svg" alt=" ">`)}, want: []string{"no alt text"}},
		{name: "not a diagram", pages: map[string][]byte{"README.md": []byte("![x](assets/diagrams/concepts-issue-lifecycle.svg) ![y](assets/diagrams/gone.svg)")}, want: []string{"gone.svg, which is not a diagram"}},
		{name: "other images ignored", pages: map[string][]byte{"README.md": []byte("![x](assets/diagrams/concepts-issue-lifecycle.svg) ![](assets/icon/aries.svg)")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			errs := checkDiagramLinks([]string{d}, tt.pages)
			if len(errs) != len(tt.want) {
				t.Fatalf("checkDiagramLinks = %v, want %d errors matching %q", errs, len(tt.want), tt.want)
			}
			for i, w := range tt.want {
				if !strings.Contains(errs[i].Error(), w) {
					t.Errorf("error %d = %q, want it to contain %q", i, errs[i], w)
				}
			}
		})
	}
}

// sitePage reports whether a tracked Markdown file is a page of the
// documentation site (internal/tools/docsite): the three at the root, and
// every page of docs/.
func sitePage(p string) bool {
	switch p {
	case "README.md", "SECURITY.md", "CHANGELOG.md":
		return true
	}
	return strings.HasPrefix(p, "docs/") && strings.HasSuffix(p, ".md")
}

// TestDiagrams holds the repository's diagrams to the SVG rule and to
// the pages: assets/diagrams holds only SVGs and its README.md, each SVG
// passes checkSVG, and each is shown by a page of the site with alt text
// (assets/diagrams/README.md).
func TestDiagrams(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	ents, err := os.ReadDir(filepath.Join("..", filepath.FromSlash(diagramsDir)))
	if err != nil {
		t.Fatal(err)
	}
	var diagrams []string
	readme := false
	for _, e := range ents {
		p := diagramsDir + "/" + e.Name()
		switch {
		case e.Name() == "README.md" && e.Type().IsRegular():
			readme = true
		case strings.HasSuffix(e.Name(), ".svg") && e.Type().IsRegular():
			diagrams = append(diagrams, p)
			b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(p))) //nolint:gosec // a file of the repository
			if err != nil {
				t.Error(err)
				continue
			}
			for _, err := range checkSVG(b) {
				t.Errorf("%s %v; fix: export it again as %s/README.md says", p, err, diagramsDir)
			}
		default:
			t.Errorf("%s is not an SVG file; fix: %s holds only the diagrams' SVGs and README.md", p, diagramsDir)
		}
	}
	if !readme {
		t.Errorf("%s has no README.md, the diagrams' style guide", diagramsDir)
	}

	cmd := exec.CommandContext(t.Context(), "git", "ls-files", "-z", "*.md")
	cmd.Dir = ".."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	pages := map[string][]byte{}
	for _, p := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		if !sitePage(p) {
			continue
		}
		b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(p))) //nolint:gosec // a file git tracks in this repository
		if err != nil {
			t.Fatal(err)
		}
		pages[p] = b
	}
	if pages["README.md"] == nil || len(pages) < 10 {
		t.Fatalf("found %d pages; want README.md and the docs tree", len(pages))
	}
	for _, err := range checkDiagramLinks(diagrams, pages) {
		t.Error(err)
	}
	t.Logf("checked %d diagrams against %d pages", len(diagrams), len(pages))
}
