package main

import (
	"bytes"
	"html/template"
	"strings"
)

// siteName heads every page's title.
const siteName = "Aries"

// The project's mark (assets/icon/README.md) as every page shows it:
// the favicons, and in the header, which is dark in both schemes, the
// white ram, never the indigo one.
const (
	headerMark = "assets/icon/aries-dark.svg"
	faviconSVG = "assets/icon/favicon.svg"
	faviconICO = "assets/icon/favicon.ico"
	touchIcon  = "assets/icon/apple-touch-icon.png"
)

// siteIcons are the files every page links, which the build copies in.
var siteIcons = []string{headerMark, faviconSVG, faviconICO, touchIcon}

// pageData is what the template shows of one page.
type pageData struct {
	Title   string
	Icons   pageIcons // relative to this page
	Home    string    // the landing page, relative to this one
	Map     string    // docs/README.md's page, if there is one
	Nav     []pageSection
	Release release
	Notes   string // the latest release's notes, relative to this page
	Source  string // the page's Markdown on GitHub
	Body    template.HTML
}

type pageIcons struct {
	Mark, SVG, ICO, Touch string
}

type pageSection struct {
	Title string
	Open  bool
	Items []pageItem
}

type pageItem struct {
	Label, Href string
	Current     bool
}

// page lays one rendered page into the template.
func (s *site) page(p string, titles map[string]string, body []byte, nav []navSection, rel release) ([]byte, error) {
	from := outPath(p)
	d := pageData{
		Title: titles[p],
		Icons: pageIcons{
			Mark:  relURL(from, headerMark),
			SVG:   relURL(from, faviconSVG),
			ICO:   relURL(from, faviconICO),
			Touch: relURL(from, touchIcon),
		},
		Home:    relURL(from, "index.html"),
		Release: rel,
		Source:  s.repoURL + "/blob/" + s.commit + "/" + p,
		// Body is pandoc's HTML of the repository's own Markdown, whose
		// raw HTML is reviewed like the rest of a pull request.
		Body: template.HTML(body), //nolint:gosec // see above
	}
	if d.Title == siteName {
		d.Title = ""
	}
	if s.pages["docs/README.md"] {
		d.Map = relURL(from, outPath("docs/README.md"))
	}
	if rel.Notes != "" && s.pages[rel.Notes] {
		d.Notes = relURL(from, outPath(rel.Notes))
	}
	for _, sec := range nav {
		ps := pageSection{Title: sec.Title, Open: !sec.Collapsed}
		for _, it := range sec.Items {
			label := it.Label
			if label == "" {
				label = titles[it.Page]
			}
			_, frag, ok := strings.Cut(it.Target, "#")
			if ok {
				frag = "#" + frag
			}
			cur := it.Page == p && it.Label == ""
			if cur {
				ps.Open = true
			}
			ps.Items = append(ps.Items, pageItem{Label: label, Href: relURL(from, outPath(it.Page)) + frag, Current: cur})
		}
		d.Nav = append(d.Nav, ps)
	}
	var b bytes.Buffer
	if err := pageTemplate.Execute(&b, d); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

var pageTemplate = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{with .Title}}{{.}} · {{end}}Aries</title>
<link rel="icon" href="{{.Icons.SVG}}" type="image/svg+xml">
<link rel="icon" href="{{.Icons.ICO}}" sizes="any">
<link rel="apple-touch-icon" href="{{.Icons.Touch}}">
<style>
` + stylesheet + `</style>
</head>
<body>
<header>
<a class="name" href="{{.Home}}"><img src="{{.Icons.Mark}}" alt="" width="36" height="36">Aries</a>
{{with .Map}}<a href="{{.}}">Documentation map</a>{{end}}
</header>
<div class="banner">These pages follow the main branch, so they may describe work not yet released.
{{- if .Release.Tag}} The latest release is {{if .Notes}}<a href="{{.Notes}}">{{.Release.Tag}}</a>{{else}}{{.Release.Tag}}{{end}} ({{.Release.Date}}).{{end}}</div>
<div class="wrap">
<nav aria-label="Documentation">
{{range .Nav}}<details{{if .Open}} open{{end}}>
<summary>{{.Title}}</summary>
<ul>
{{range .Items}}<li><a href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}>{{.Label}}</a></li>
{{end}}</ul>
</details>
{{end}}</nav>
<main>
{{.Body}}
<footer><a href="{{.Source}}">This page's source</a></footer>
</main>
</div>
</body>
</html>
`))

// stylesheet is every page's style, inline, so the site fetches nothing.
// Its colors are the palette of assets/diagrams/README.md, and its type
// the diagrams': Helvetica, Arial, sans-serif for prose, and Menlo,
// Consolas, monospace for code. Dark mode keeps the palette's Navy and
// Ink as grounds, with one tint, #a9aac0, for muted text, which no
// color of the palette is legible as on Navy. TestStylesheet holds it to
// those colors and families, nothing fetched, and every text pair at
// 4.5:1 or more.
const stylesheet = `:root{--bg:#fff;--fg:#0e0e25;--muted:#535460;--line:#d1d9e0;--code:#f4f5f9;--link:#2e3192;--note:#f1f1f6;--accent:#2e3192;--head:#161628;--head-fg:#fff;--head-link:#979af4}
@media (prefers-color-scheme:dark){:root{--bg:#161628;--fg:#f4f5f9;--muted:#a9aac0;--line:#535460;--code:#0e0e25;--link:#979af4;--note:#0e0e25;--accent:#979af4;--head:#0e0e25;--head-fg:#fff;--head-link:#979af4}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);font-family:Helvetica,Arial,sans-serif;font-size:16px;line-height:1.6}
a{color:var(--link)}
header{background:var(--head);padding:.5rem 1rem;display:flex;gap:1.25rem;align-items:center;flex-wrap:wrap}
header a{color:var(--head-link)}
header .name{display:inline-flex;align-items:center;gap:.35rem;font-weight:600;font-size:1.15rem;text-decoration:none;color:var(--head-fg)}
header .name img{display:block}
.banner{background:var(--note);border-left:4px solid var(--accent);border-bottom:1px solid var(--line);padding:.5rem 1rem;font-size:.9rem}
.wrap{display:flex;gap:2rem;max-width:84rem;margin:0 auto;padding:0 1rem}
nav{flex:0 0 16rem;padding:1rem 0;font-size:.9rem}
nav summary{font-weight:600;cursor:pointer;margin-top:.75rem}
nav ul{list-style:none;margin:.25rem 0;padding-left:.75rem}
nav li{margin:.15rem 0}
nav a{text-decoration:none}
nav a[aria-current]{font-weight:600;color:var(--fg);border-left:3px solid var(--accent);padding-left:.4rem;margin-left:calc(-.4rem - 3px)}
main{flex:1;min-width:0;padding:1rem 0 4rem}
main img{max-width:100%}
pre,code{font-family:Menlo,Consolas,monospace;font-size:.875em}
pre{background:var(--code);padding:.75rem 1rem;overflow-x:auto;border-radius:6px}
code{background:var(--code);padding:.1em .3em;border-radius:4px}
pre code{background:none;padding:0}
table{border-collapse:collapse;display:block;overflow-x:auto;margin:1rem 0}
th,td{border:1px solid var(--line);padding:.35rem .7rem;vertical-align:top}
th{background:var(--note)}
blockquote{margin:0;padding:0 1rem;color:var(--muted);border-left:.25rem solid var(--line)}
h1,h2,h3{line-height:1.25}
h1,h2{border-bottom:1px solid var(--line);padding-bottom:.3rem}
footer{color:var(--muted);font-size:.85rem;margin-top:3rem}
@media (max-width:48rem){.wrap{flex-direction:column;gap:0}nav{flex:none}}
`
