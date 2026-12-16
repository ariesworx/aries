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
	xmlNS   = "http://www.w3.org/XML/1998/namespace"
)

// svgElements are the elements a diagram may have: those Figma's export
// of a frame uses, and title and desc. Anything else is refused, so no
// <script>, <style>, <foreignObject>, <image>, <a>, <feImage> or SMIL
// animation (<set>, <animate>), each of which can run code, fetch a
// resource or change an attribute after the checks.
var svgElements = map[string]bool{
	"svg": true, "g": true, "defs": true, "title": true, "desc": true,
	"rect": true, "path": true, "circle": true, "ellipse": true, "line": true, "polyline": true, "polygon": true,
	"text": true, "tspan": true, "use": true,
	"clipPath": true, "mask": true, "marker": true,
	"linearGradient": true, "radialGradient": true, "stop": true,
	"filter": true, "feBlend": true, "feColorMatrix": true, "feComponentTransfer": true, "feComposite": true,
	"feConvolveMatrix": true, "feDiffuseLighting": true, "feDisplacementMap": true, "feDistantLight": true,
	"feDropShadow": true, "feFlood": true, "feFuncA": true, "feFuncB": true, "feFuncG": true, "feFuncR": true,
	"feGaussianBlur": true, "feMerge": true, "feMergeNode": true, "feMorphology": true, "feOffset": true,
	"fePointLight": true, "feSpecularLighting": true, "feSpotLight": true, "feTile": true, "feTurbulence": true,
}

// genericFonts are CSS's generic font families, one of which ends every
// font-family of a diagram, so that a missing font never falls back to a
// serif.
var genericFonts = []string{
	"serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui",
	"ui-serif", "ui-sans-serif", "ui-monospace", "ui-rounded", "math", "emoji", "fangsong",
}

var (
	cssURL        = regexp.MustCompile(`(?i)url\(`)
	cssFragment   = regexp.MustCompile(`^\s*['"]?#`)
	cssFontFamily = regexp.MustCompile(`(?i)font-family\s*:\s*([^;}]+)`)
	cssFont       = regexp.MustCompile(`(?i)(?:^|[;{\s])font\s*:`)
	cssSrc        = regexp.MustCompile(`(?i)\bsrc\s*\(`)
)

// checkSVG holds one diagram to the SVG rule (assets/diagrams/README.md):
// at most maxDiagramBytes; well-formed XML whose root is an <svg> with a
// viewBox; no DOCTYPE, entity or processing instruction but the XML
// declaration; only the elements of svgElements, in the SVG namespace;
// attributes only in no namespace but xml:space, xlink:href and
// namespace declarations; no on* attribute; href and xlink:href only to
// a fragment; in every attribute's value, url() only to a fragment, and
// no image-set(), src(), @import, CSS escape, CSS comment or font
// shorthand; and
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
		depth int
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
			if depth == 0 {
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
			depth++
			switch {
			case tok.Name.Space != svgNS:
				errs = append(errs, fmt.Errorf("has <%s>, outside the SVG namespace", name))
			case !svgElements[name]:
				errs = append(errs, fmt.Errorf("has a <%s>, an element the rule does not allow", name))
			}
			for _, a := range tok.Attr {
				errs = append(errs, checkSVGAttr(name, a)...)
			}
		case xml.EndElement:
			depth--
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
	case a.Name.Space == "xmlns", a.Name.Space == "" && name == "xmlns":
		return nil // a namespace declaration
	case a.Name.Space == xmlNS && name == "space", a.Name.Space == xlinkNS && name == "href", a.Name.Space == "":
	default:
		return []error{fmt.Errorf("has the attribute %s of the namespace %s on <%s>, which the rule does not allow", name, a.Name.Space, el)}
	}
	switch {
	case strings.HasPrefix(strings.ToLower(name), "on"):
		return []error{fmt.Errorf("has the event handler %s", where)}
	case name == "href":
		if !strings.HasPrefix(a.Value, "#") {
			return []error{fmt.Errorf("has %s=%q, which is not a #fragment of the file", where, a.Value)}
		}
		return nil
	case name == "font-family":
		return checkFontFamily(where, a.Value)
	}
	return checkCSS(where, a.Value)
}

// checkCSS checks an attribute's value, which may be CSS (a style) or
// hold url().
func checkCSS(where, css string) []error {
	var errs []error
	lower := strings.ToLower(css)
	if strings.Contains(css, `\`) {
		errs = append(errs, fmt.Errorf("has a CSS escape in %s", where))
	}
	if strings.Contains(lower, "@import") {
		errs = append(errs, fmt.Errorf("has an @import in %s", where))
	}
	if strings.Contains(css, "/*") {
		errs = append(errs, fmt.Errorf("has a CSS comment in %s", where))
	}
	// Matched on css itself, never on lower: lower-casing changes the
	// length of some runes, which would shift every offset after them.
	for _, m := range cssURL.FindAllStringIndex(css, -1) {
		rest := css[m[1]:]
		if !cssFragment.MatchString(rest) {
			errs = append(errs, fmt.Errorf("has url(%s in %s, which is not a #fragment of the file", snippet(rest), where))
		}
	}
	if strings.Contains(lower, "image-set(") {
		errs = append(errs, fmt.Errorf("has an image-set() in %s", where))
	}
	if cssSrc.MatchString(css) {
		errs = append(errs, fmt.Errorf("has a src() in %s", where))
	}
	if cssFont.MatchString(css) {
		errs = append(errs, fmt.Errorf("uses the font shorthand in %s; set font-family", where))
	}
	for _, m := range cssFontFamily.FindAllStringSubmatch(css, -1) {
		errs = append(errs, checkFontFamily(where, m[1])...)
	}
	return errs
}

// snippet is the start of s, for an error.
func snippet(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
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
		// What a diagram may hold.
		{name: "Figma's export", svg: string(figma)},
		{name: "fragment references", svg: head + `<title>t</title><desc>d</desc><defs><marker id="h"><path d="M0 0"/></marker><linearGradient id="g"/>` +
			`<filter id="f"><feGaussianBlur stdDeviation="2"/></filter></defs>` +
			`<use href="#h"/><use xlink:href="#h"/><rect fill="url(#g)" filter="URL( '#f' )" style="fill: url('#g'); white-space: pre"/></svg>`},
		{name: "fonts", svg: head + `<text font-family="Helvetica, Arial, sans-serif">a</text><text style="font-family: Menlo, monospace; font-size: 12px">b</text></svg>`},

		// The file.
		{name: "too big", svg: head + strings.Repeat(" ", maxDiagramBytes) + `</svg>`, want: []string{"over the cap"}},
		{name: "not XML", svg: head + `<g></svg>`, want: []string{"not well-formed"}},
		{name: "empty", svg: ``, want: []string{"no root element"}},
		{name: "root not svg", svg: `<g xmlns="http://www.w3.org/2000/svg"/>`, want: []string{"root <g>"}},
		{name: "no namespace", svg: `<svg viewBox="0 0 1 1"/>`, want: []string{"root <svg>", "outside the SVG namespace"}},
		{name: "no viewBox", svg: `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"/>`, want: []string{"no viewBox"}},
		{name: "doctype", svg: `<!DOCTYPE svg [<!ENTITY x "y">]>` + head + `</svg>`, want: []string{"DOCTYPE"}},
		{name: "stylesheet instruction", svg: `<?xml-stylesheet href="https://example.com/a.css"?>` + head + `</svg>`, want: []string{"<?xml-stylesheet?>"}},

		// Elements.
		{name: "script", svg: head + `<script>alert(1)</script></svg>`, want: []string{"<script>"}},
		{name: "script under an SVG prefix", svg: head + `<s:script xmlns:s="http://www.w3.org/2000/svg">alert(1)</s:script></svg>`, want: []string{"<script>"}},
		{name: "foreignObject", svg: head + `<foreignObject><div xmlns="http://www.w3.org/1999/xhtml"/></foreignObject></svg>`, want: []string{"<foreignObject>", "<div>, outside"}},
		{name: "style element", svg: head + `<style>.a{font-family:Helvetica, sans-serif}</style></svg>`, want: []string{"<style>"}},
		{name: "style split by CDATA", svg: head + `<style>@imp<![CDATA[ort "https://example.com/a.css";]]></style></svg>`, want: []string{"<style>"}},
		{name: "style split by a comment", svg: head + `<style>@imp<!-- -->ort "https://example.com/a.css"; .a{background:ur<!-- -->l(https://example.com/a.png)}</style></svg>`, want: []string{"<style>"}},
		{name: "style split by an element", svg: head + `<style>@imp<g/>ort "https://example.com/a.css";</style></svg>`, want: []string{"<style>"}},
		{name: "image", svg: head + `<image href="#x"/></svg>`, want: []string{"<image>"}},
		{name: "link", svg: head + `<a href="#x"><text>x</text></a></svg>`, want: []string{"<a>"}},
		{name: "feImage", svg: head + `<filter id="f"><feImage href="#x"/></filter></svg>`, want: []string{"<feImage>"}},
		{name: "set on an image's href", svg: head + `<image href="#x"><set attributeName="href" to="https://example.com/a.png"/></image></svg>`, want: []string{"<image>", "<set>"}},
		{name: "animate", svg: head + `<rect><animate attributeName="fill" values="url(#a);url(#b)"/></rect></svg>`, want: []string{"<animate>"}},
		{name: "set on use's xlink:href", svg: head + `<use xlink:href="#x"><set attributeName="xlink:href" to="https://example.com/a.svg#x"/></use></svg>`, want: []string{"<set>"}},
		{name: "set a link to javascript", svg: head + `<a href="#x"><set attributeName="href" to="javascript:alert(1)"/><text>x</text></a></svg>`, want: []string{"<a>", "<set>"}},

		// Attributes.
		{name: "event handler", svg: head + `<rect onclick="alert(1)"/></svg>`, want: []string{"event handler <rect onclick>"}},
		{name: "event handler on root", svg: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1" onload="x()"/>`, want: []string{"<svg onload>"}},
		{name: "attribute of another namespace", svg: head + `<rect xmlns:e="https://example.com/e" e:x="1"/></svg>`, want: []string{"attribute x of the namespace https://example.com/e"}},
		{name: "xml:base", svg: head + `<g xml:base="https://example.com/"/></svg>`, want: []string{"attribute base of the namespace"}},
		{name: "external href", svg: head + `<use href="https://example.com/a.svg#x"/></svg>`, want: []string{`<use href>="https://example.com/a.svg#x"`}},
		{name: "external xlink:href", svg: head + `<use xlink:href="https://example.com/a.svg#x"/></svg>`, want: []string{"<use href>"}},
		{name: "xlink under another prefix", svg: head + `<use xmlns:l="http://www.w3.org/1999/xlink" l:href="https://example.com/a.svg#x"/></svg>`, want: []string{"<use href>"}},
		{name: "data URL", svg: head + `<use href="data:image/svg+xml;base64,AAAA"/></svg>`, want: []string{"not a #fragment"}},
		{name: "relative href", svg: head + `<use href="other.svg#x"/></svg>`, want: []string{"not a #fragment"}},
		{name: "entity-encoded javascript", svg: head + `<use href="&#106;avascript:alert(1)"/></svg>`, want: []string{`"javascript:alert(1)"`}},

		// CSS in attributes.
		{name: "external url", svg: head + `<rect fill="url(https://example.com/p.svg#g)"/></svg>`, want: []string{"url(https://example.com/p.svg#g)"}},
		{name: "uppercase URL", svg: head + `<rect fill="URL(https://example.com/p.svg#g)"/></svg>`, want: []string{"url(https://example.com/p.svg#g)"}},
		{name: "entity-encoded url", svg: head + `<rect fill="&#117;rl(https://example.com/p.svg#g)"/></svg>`, want: []string{"url(https://example.com"}},
		{name: "unclosed url in a style", svg: head + `<rect style="background:url(https://example.com/a.png"/></svg>`, want: []string{"url(https://example.com/a.png in <rect style>"}},
		{name: "unclosed url in a filter", svg: head + `<rect filter="url(https://example.com/f.svg#f"/></svg>`, want: []string{"<rect filter>"}},
		{name: "second url external", svg: head + `<rect style="fill:url(#g); stroke:url(https://example.com/s#s)"/></svg>`, want: []string{"url(https://example.com/s#s)"}},
		{name: "image-set", svg: head + `<rect style="background:image-set(&quot;https://example.com/a.png&quot; 1x)"/></svg>`, want: []string{"image-set()"}},
		{name: "webkit image-set", svg: head + `<rect style="background:-webkit-image-set(&quot;https://example.com/a.png&quot; 1x)"/></svg>`, want: []string{"image-set()"}},
		{name: "src", svg: head + `<rect style="x: src(&quot;https://example.com/f.woff2&quot;)"/></svg>`, want: []string{"src()"}},
		{name: "import", svg: head + `<rect style="@import 'https://example.com/a.css'"/></svg>`, want: []string{"@import"}},
		{name: "css escape", svg: head + `<rect style="background:\75rl(https://example.com/)"/></svg>`, want: []string{"CSS escape"}},
		{name: "font without a generic family", svg: head + `<text font-family="Inter">x</text></svg>`, want: []string{`font-family "Inter"`}},
		{name: "font in a style attribute", svg: head + `<text style="font-family: 'Helvetica Neue'">x</text></svg>`, want: []string{`font-family "'Helvetica Neue'"`}},
		{name: "font shorthand", svg: head + `<text style="font: 12px Inter">x</text></svg>`, want: []string{"font shorthand"}},
		{name: "font shorthand after another", svg: head + `<text style="fill:red;font:12px Inter">x</text></svg>`, want: []string{"font shorthand"}},
		{name: "comment before a font shorthand", svg: head + `<text style="fill:red;/**/font:12px Inter">x</text></svg>`, want: []string{"CSS comment"}},
		{name: "comment in font-family", svg: head + `<text style="font-family/**/:Inter">x</text></svg>`, want: []string{"CSS comment"}},

		// Runes whose lower case is longer or shorter in UTF-8 must not
		// shift where url( is read.
		{name: "url after runes that grow in lower case", svg: head + `<rect style="--a:` + strings.Repeat("Ⱥ", 29) + `;background:url(//example.com/a.png#x)"/></svg>`, want: []string{"url(//example.com/a.png#x) in <rect style>, which is not a #fragment"}},
		{name: "url after runes that shrink in lower case", svg: head + `<rect style="--a:` + strings.Repeat("İ", 20) + `;fill:#000;background:url(https://example.com/b.png)"/></svg>`, want: []string{"url(https://example.com/b.png) in <rect style>, which is not a #fragment"}},
		{name: "url at the end after runes that grow", svg: head + `<rect style="--a:` + strings.Repeat("Ⱥ", 10) + `;b:url("/></svg>`, want: []string{"not a #fragment"}},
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

// diagramImage is an image a page shows: its <img> or Markdown image,
// and, in a <picture>, the <source>s beside it. A <source> outside any
// <picture> is one with no target.
type diagramImage struct {
	line        int
	alt, target string
	inPicture   bool
	sources     []pictureSource
}

// pictureSource is a <source> of a page.
type pictureSource struct {
	line          int
	srcset, media string
}

// darkSuffix ends a diagram's dark twin: NAME-dark.svg beside NAME.svg,
// which every diagram has, shown only as the dark <source> of a
// <picture> whose <img> is NAME.svg (assets/diagrams/README.md, Light and
// dark).
const darkSuffix = "-dark.svg"

// darkMedia reports whether a <source>'s media is the dark theme's.
func darkMedia(media string) bool {
	return strings.Join(strings.Fields(strings.ToLower(media)), "") == "(prefers-color-scheme:dark)"
}

var (
	// mdImage is ![alt](target) or ![alt](target "title").
	mdImage = regexp.MustCompile(`!\[([^\]]*)\]\(\s*([^)\s]+)(?:\s+(?:"[^"]*"|'[^']*'))?\s*\)`)
	// mdRefImage is ![alt][ref], ![alt][] or ![alt] on its own.
	mdRefImage = regexp.MustCompile(`!\[([^\]]*)\](?:\[([^\]]*)\])?`)
	// mdRefDef is a link reference definition: [ref]: target.
	mdRefDef    = regexp.MustCompile(`(?m)^ {0,3}\[([^\]]+)\]:[ \t]*<?([^\s>]+)>?`)
	htmlImg     = regexp.MustCompile(`(?is)<img\b[^>]*>`)
	htmlSource  = regexp.MustCompile(`(?is)<source\b[^>]*>`)
	htmlPicture = regexp.MustCompile(`(?is)<picture\b[^>]*>.*?</picture\s*>`)
	htmlAttr    = regexp.MustCompile(`(?is)\b(srcset|src|alt|media)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

// tagAttrs returns a tag's src, srcset, alt and media, by lower-case name.
func tagAttrs(tag []byte) map[string]string {
	attrs := map[string]string{}
	for _, a := range htmlAttr.FindAllSubmatch(tag, -1) {
		attrs[strings.ToLower(string(a[1]))] = string(a[2]) + string(a[3])
	}
	return attrs
}

// pageImages returns the images of a page, ![alt](target), reference
// images (![alt][ref], ![alt][], ![alt]) and <img src alt>, outside
// fenced and inline code. An image's alt text may run over several
// lines, as the pages are wrapped.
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
	norm := func(ref string) string { return strings.ToLower(strings.Join(strings.Fields(ref), " ")) }
	defs := map[string]string{}
	for _, m := range mdRefDef.FindAllSubmatch(text, -1) {
		if _, ok := defs[norm(string(m[1]))]; !ok {
			defs[norm(string(m[1]))] = string(m[2])
		}
	}
	var out []diagramImage
	inline := map[int]bool{}
	for _, m := range mdImage.FindAllSubmatchIndex(text, -1) {
		inline[m[0]] = true
		out = append(out, diagramImage{line: lineOf(m[0]), alt: string(text[m[2]:m[3]]), target: string(text[m[4]:m[5]])})
	}
	for _, m := range mdRefImage.FindAllSubmatchIndex(text, -1) {
		if inline[m[0]] {
			continue
		}
		alt := string(text[m[2]:m[3]])
		ref := alt
		if m[4] >= 0 && m[5] > m[4] {
			ref = string(text[m[4]:m[5]])
		}
		if target, ok := defs[norm(ref)]; ok {
			out = append(out, diagramImage{line: lineOf(m[0]), alt: alt, target: target})
		}
	}
	pictures := htmlPicture.FindAllIndex(text, -1)
	inPicture := func(off int) bool {
		for _, p := range pictures {
			if off >= p[0] && off < p[1] {
				return true
			}
		}
		return false
	}
	for _, p := range pictures {
		body := text[p[0]:p[1]]
		img := diagramImage{line: lineOf(p[0]), inPicture: true}
		if m := htmlImg.FindIndex(body); m != nil {
			a := tagAttrs(body[m[0]:m[1]])
			img.line, img.target, img.alt = lineOf(p[0]+m[0]), a["src"], a["alt"]
		}
		for _, m := range htmlSource.FindAllIndex(body, -1) {
			a := tagAttrs(body[m[0]:m[1]])
			img.sources = append(img.sources, pictureSource{line: lineOf(p[0] + m[0]), srcset: a["srcset"], media: a["media"]})
		}
		out = append(out, img)
	}
	for _, m := range htmlImg.FindAllIndex(text, -1) {
		if inPicture(m[0]) {
			continue
		}
		a := tagAttrs(text[m[0]:m[1]])
		out = append(out, diagramImage{line: lineOf(m[0]), target: a["src"], alt: a["alt"]})
	}
	for _, m := range htmlSource.FindAllIndex(text, -1) {
		if inPicture(m[0]) {
			continue
		}
		a := tagAttrs(text[m[0]:m[1]])
		out = append(out, diagramImage{line: lineOf(m[0]), sources: []pictureSource{{line: lineOf(m[0]), srcset: a["srcset"], media: a["media"]}}})
	}
	return out
}

// checkDiagramLinks holds the diagrams, by repository path, to the pages
// that show them, page path to Markdown: every diagram is shown by some
// page, and every image of diagramsDir a page shows has alt text and is
// a diagram. A dark twin, NAME-dark.svg, has its light twin NAME.svg
// among the diagrams and is shown only as the dark <source> of a
// <picture> whose <img> is NAME.svg; such a <picture> shows both. That
// every diagram has its dark twin is checkDarkTwins's to require.
func checkDiagramLinks(diagrams []string, pages map[string][]byte) []error {
	var errs []error
	shown := map[string]bool{}
	names := make([]string, 0, len(pages))
	for p := range pages {
		names = append(names, p)
	}
	slices.Sort(names)
	inDir := func(t string) bool { return strings.HasPrefix(t, diagramsDir+"/") }
	const pairFix = "fix: show NAME-dark.svg only as <picture><source media=\"(prefers-color-scheme: dark)\" srcset=\"…/NAME-dark.svg\"><img src=\"…/NAME.svg\" alt=\"…\"></picture>"
	for _, p := range names {
		resolve := func(t string) string {
			t, _, _ = strings.Cut(t, "#")
			return path.Join(path.Dir(p), t)
		}
		for _, img := range pageImages(pages[p]) {
			target := ""
			if img.target != "" {
				target = resolve(img.target)
			}
			if inDir(target) {
				switch {
				case !slices.Contains(diagrams, target):
					errs = append(errs, fmt.Errorf("%s:%d: shows %s, which is not a diagram of %s", p, img.line, img.target, diagramsDir))
				case strings.HasSuffix(target, darkSuffix):
					errs = append(errs, fmt.Errorf("%s:%d: shows %s outside a <picture>'s dark <source>; %s", p, img.line, img.target, pairFix))
				default:
					shown[target] = true
					if strings.TrimSpace(img.alt) == "" {
						errs = append(errs, fmt.Errorf("%s:%d: shows %s with no alt text; fix: say in the alt text what the diagram shows", p, img.line, img.target))
					}
				}
			}
			for _, s := range img.sources {
				fields := strings.Fields(s.srcset)
				if len(fields) == 0 {
					continue
				}
				src := resolve(fields[0])
				if !inDir(src) {
					continue
				}
				switch {
				case !img.inPicture:
					errs = append(errs, fmt.Errorf("%s:%d: shows %s in a <source> outside a <picture>; %s", p, s.line, fields[0], pairFix))
				case !darkMedia(s.media):
					errs = append(errs, fmt.Errorf("%s:%d: shows %s in a <source> whose media is not (prefers-color-scheme: dark); %s", p, s.line, fields[0], pairFix))
				case !slices.Contains(diagrams, src):
					errs = append(errs, fmt.Errorf("%s:%d: shows %s, which is not a diagram of %s", p, s.line, fields[0], diagramsDir))
				case len(fields) != 1 || src != strings.TrimSuffix(target, ".svg")+darkSuffix:
					errs = append(errs, fmt.Errorf("%s:%d: shows %s as the dark <source> of %s, which is not its twin; %s", p, s.line, fields[0], img.target, pairFix))
				default:
					shown[src] = true
				}
			}
		}
	}
	for _, d := range diagrams {
		if light, ok := strings.CutSuffix(d, darkSuffix); ok && !slices.Contains(diagrams, light+".svg") {
			errs = append(errs, fmt.Errorf("%s has no light twin; fix: export %s.svg beside it, or remove it", d, path.Base(light)))
		}
		if !shown[d] {
			errs = append(errs, fmt.Errorf("%s is shown by no page; fix: show it on its page with alt text, a dark twin through its light twin's <picture>, or remove it", d))
		}
	}
	return errs
}

// checkDarkTwins requires every diagram, by repository path, to have its
// dark twin among the diagrams: NAME.svg beside NAME-dark.svg
// (assets/diagrams/README.md, Light and dark). A dark twin's own light
// twin is checkDiagramLinks's to require.
func checkDarkTwins(diagrams []string) []error {
	var errs []error
	for _, d := range diagrams {
		if strings.HasSuffix(d, darkSuffix) {
			continue
		}
		stem := strings.TrimSuffix(d, ".svg")
		if !slices.Contains(diagrams, stem+darkSuffix) {
			errs = append(errs, fmt.Errorf("%s has no dark twin; fix: draw %s-dark in the Figma file in the dark palette, export it as %s, and show the pair through a <picture>", d, path.Base(stem), path.Base(stem)+darkSuffix))
		}
	}
	return errs
}

func TestCheckDiagramLinks(t *testing.T) {
	t.Parallel()
	const d = diagramsDir + "/concepts-issue-lifecycle.svg"
	const dDark = diagramsDir + "/concepts-issue-lifecycle-dark.svg"
	pair := []string{d, dDark}
	picture := func(media, dark, light, alt string) []byte {
		return []byte("<picture>\n  <source media=\"" + media + "\" srcset=\"" + dark + "\">\n  <img src=\"" + light + "\" alt=\"" + alt + "\">\n</picture>\n")
	}
	const darkMedia = "(prefers-color-scheme: dark)"
	tests := []struct {
		name     string
		diagrams []string
		pages    map[string][]byte
		want     []string
	}{
		{name: "pair in a picture", diagrams: pair, pages: map[string][]byte{"docs/concepts.md": picture(darkMedia, "../assets/diagrams/concepts-issue-lifecycle-dark.svg", "../assets/diagrams/concepts-issue-lifecycle.svg", "An issue is open until start claims it.")}},
		{name: "light alone in a picture", pages: map[string][]byte{"README.md": []byte(`<picture><img src="assets/diagrams/concepts-issue-lifecycle.svg" alt="Lifecycle"></picture>`)}},
		{name: "pair with no alt", diagrams: pair, pages: map[string][]byte{"README.md": picture(darkMedia, "assets/diagrams/concepts-issue-lifecycle-dark.svg", "assets/diagrams/concepts-issue-lifecycle.svg", "")}, want: []string{"README.md:3: shows assets/diagrams/concepts-issue-lifecycle.svg with no alt text"}},
		{name: "dark shown alone", diagrams: pair, pages: map[string][]byte{"README.md": []byte("![x](assets/diagrams/concepts-issue-lifecycle.svg) ![x](assets/diagrams/concepts-issue-lifecycle-dark.svg)")}, want: []string{"shows assets/diagrams/concepts-issue-lifecycle-dark.svg outside a <picture>", "concepts-issue-lifecycle-dark.svg is shown by no page"}},
		{name: "dark as the img", diagrams: pair, pages: map[string][]byte{"README.md": picture(darkMedia, "assets/diagrams/concepts-issue-lifecycle-dark.svg", "assets/diagrams/concepts-issue-lifecycle-dark.svg", "x")}, want: []string{"outside a <picture>", "not its twin", "concepts-issue-lifecycle.svg is shown by no page", "concepts-issue-lifecycle-dark.svg is shown by no page"}},
		{name: "dark beside another diagram", diagrams: []string{d, dDark, diagramsDir + "/readme-architecture.svg"}, pages: map[string][]byte{"README.md": append(picture(darkMedia, "assets/diagrams/concepts-issue-lifecycle-dark.svg", "assets/diagrams/readme-architecture.svg", "x"), "![y](assets/diagrams/concepts-issue-lifecycle.svg)"...)}, want: []string{"is not its twin", "concepts-issue-lifecycle-dark.svg is shown by no page"}},
		{name: "dark source for light", diagrams: pair, pages: map[string][]byte{"README.md": picture("(prefers-color-scheme: light)", "assets/diagrams/concepts-issue-lifecycle-dark.svg", "assets/diagrams/concepts-issue-lifecycle.svg", "x")}, want: []string{"a <source> whose media is not (prefers-color-scheme: dark)", "concepts-issue-lifecycle-dark.svg is shown by no page"}},
		{name: "source outside a picture", diagrams: pair, pages: map[string][]byte{"README.md": []byte(`<source media="(prefers-color-scheme: dark)" srcset="assets/diagrams/concepts-issue-lifecycle-dark.svg"> ![x](assets/diagrams/concepts-issue-lifecycle.svg)`)}, want: []string{"outside a <picture>", "concepts-issue-lifecycle-dark.svg is shown by no page"}},
		{name: "dark with no light twin", diagrams: []string{d, diagramsDir + "/gone-dark.svg"}, pages: map[string][]byte{"README.md": []byte("![x](assets/diagrams/concepts-issue-lifecycle.svg)")}, want: []string{"gone-dark.svg has no light twin", "gone-dark.svg is shown by no page"}},
		{name: "dark source not a diagram", pages: map[string][]byte{"README.md": picture(darkMedia, "assets/diagrams/concepts-issue-lifecycle-dark.svg", "assets/diagrams/concepts-issue-lifecycle.svg", "x")}, want: []string{"concepts-issue-lifecycle-dark.svg, which is not a diagram"}},
		{name: "light alone, the pair checkDarkTwins's", pages: map[string][]byte{"README.md": []byte("![x](assets/diagrams/concepts-issue-lifecycle.svg)")}},
		{name: "shown from docs", pages: map[string][]byte{"docs/concepts.md": []byte("![An issue is open until\nstart claims it.](../assets/diagrams/concepts-issue-lifecycle.svg)\n")}},
		{name: "shown from the root", pages: map[string][]byte{"README.md": []byte("![Lifecycle](assets/diagrams/concepts-issue-lifecycle.svg)")}},
		{name: "shown with a title", pages: map[string][]byte{"README.md": []byte(`![Lifecycle](assets/diagrams/concepts-issue-lifecycle.svg "The lifecycle")`)}},
		{name: "shown as html", pages: map[string][]byte{"README.md": []byte(`<img alt="Lifecycle" src="assets/diagrams/concepts-issue-lifecycle.svg">`)}},
		{name: "shown by reference", pages: map[string][]byte{"README.md": []byte("![Lifecycle][life]\n\n[life]: assets/diagrams/concepts-issue-lifecycle.svg\n")}},
		{name: "shown by a collapsed reference", pages: map[string][]byte{"README.md": []byte("![Life][]\n\n[life]: <assets/diagrams/concepts-issue-lifecycle.svg>\n")}},
		{name: "shown by a shortcut reference", pages: map[string][]byte{"README.md": []byte("![Life]\n\n[Life]: assets/diagrams/concepts-issue-lifecycle.svg\n")}},
		{name: "shown by none", pages: map[string][]byte{"README.md": []byte("no images")}, want: []string{"shown by no page"}},
		{name: "only in a fence", pages: map[string][]byte{"README.md": []byte("```\n![x](assets/diagrams/concepts-issue-lifecycle.svg)\n```\n")}, want: []string{"shown by no page"}},
		{name: "only in inline code", pages: map[string][]byte{"README.md": []byte("`![x](assets/diagrams/concepts-issue-lifecycle.svg)`")}, want: []string{"shown by no page"}},
		{name: "no alt", pages: map[string][]byte{"docs/concepts.md": []byte("text\n![](../assets/diagrams/concepts-issue-lifecycle.svg)")}, want: []string{"docs/concepts.md:2: shows ../assets/diagrams/concepts-issue-lifecycle.svg with no alt text"}},
		{name: "no alt by reference", pages: map[string][]byte{"README.md": []byte("![][life]\n\n[life]: assets/diagrams/concepts-issue-lifecycle.svg\n")}, want: []string{"no alt text"}},
		{name: "blank alt in html", pages: map[string][]byte{"README.md": []byte(`<img src="assets/diagrams/concepts-issue-lifecycle.svg" alt=" ">`)}, want: []string{"no alt text"}},
		{name: "not a diagram", pages: map[string][]byte{"README.md": []byte("![x](assets/diagrams/concepts-issue-lifecycle.svg) ![y](assets/diagrams/gone.svg)")}, want: []string{"gone.svg, which is not a diagram"}},
		{name: "other images ignored", pages: map[string][]byte{"README.md": []byte("![x](assets/diagrams/concepts-issue-lifecycle.svg) ![](assets/icon/aries.svg)")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			diagrams := tt.diagrams
			if diagrams == nil {
				diagrams = []string{d}
			}
			errs := checkDiagramLinks(diagrams, tt.pages)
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

func TestCheckDarkTwins(t *testing.T) {
	t.Parallel()
	const (
		light = diagramsDir + "/concepts-issue-lifecycle.svg"
		dark  = diagramsDir + "/concepts-issue-lifecycle-dark.svg"
		other = diagramsDir + "/readme-architecture.svg"
	)
	tests := []struct {
		name     string
		diagrams []string
		want     []string
	}{
		{name: "pair", diagrams: []string{light, dark}},
		{name: "two pairs", diagrams: []string{light, dark, other, diagramsDir + "/readme-architecture-dark.svg"}},
		{name: "none"},
		{name: "light alone", diagrams: []string{light}, want: []string{"concepts-issue-lifecycle.svg has no dark twin; fix: draw concepts-issue-lifecycle-dark"}},
		{name: "one of two alone", diagrams: []string{light, dark, other}, want: []string{"readme-architecture.svg has no dark twin"}},
		{name: "dark alone", diagrams: []string{dark}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			errs := checkDarkTwins(tt.diagrams)
			if len(errs) != len(tt.want) {
				t.Fatalf("checkDarkTwins = %v, want %d errors matching %q", errs, len(tt.want), tt.want)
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
// passes checkSVG, each diagram has its dark twin (checkDarkTwins), and
// each is shown by a page of the site with alt text, a dark twin only
// through its light twin's <picture> (assets/diagrams/README.md). Only
// the last needs git.
func TestDiagrams(t *testing.T) {
	t.Parallel()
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
	for _, err := range checkDarkTwins(diagrams) {
		t.Error(err)
	}

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH: the SVGs passed the rule, and which pages show them is not checked")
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
