package main

import (
	"bytes"
	"html/template"
	"strings"
)

// siteName heads every page's title.
const siteName = "Aries"

// pageData is what the template shows of one page.
type pageData struct {
	Title   string
	Home    string // the landing page, relative to this one
	Map     string // docs/README.md's page, if there is one
	Nav     []pageSection
	Release release
	Notes   string // the latest release's notes, relative to this page
	Source  string // the page's Markdown on GitHub
	Body    template.HTML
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
		Title:   titles[p],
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
<style>
:root{--bg:#fff;--fg:#1f2328;--muted:#59636e;--line:#d1d9e0;--code:#f6f8fa;--link:#0969da;--note:#ddf4ff}
@media (prefers-color-scheme:dark){:root{--bg:#0d1117;--fg:#e6edf3;--muted:#9198a1;--line:#3d444d;--code:#151b23;--link:#4493f8;--note:#0c2d4b}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",Helvetica,Arial,sans-serif}
a{color:var(--link)}
header{border-bottom:1px solid var(--line);padding:.75rem 1rem;display:flex;gap:1.25rem;align-items:baseline;flex-wrap:wrap}
header .name{font-weight:600;font-size:1.15rem;text-decoration:none;color:var(--fg)}
.banner{background:var(--note);padding:.5rem 1rem;font-size:.9rem}
.wrap{display:flex;gap:2rem;max-width:84rem;margin:0 auto;padding:0 1rem}
nav{flex:0 0 16rem;padding:1rem 0;font-size:.9rem}
nav summary{font-weight:600;cursor:pointer;margin-top:.75rem}
nav ul{list-style:none;margin:.25rem 0;padding-left:.75rem}
nav li{margin:.15rem 0}
nav a{text-decoration:none}
nav a[aria-current]{font-weight:600;color:var(--fg)}
main{flex:1;min-width:0;padding:1rem 0 4rem}
main img{max-width:100%}
pre,code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:.875em}
pre{background:var(--code);padding:.75rem 1rem;overflow-x:auto;border-radius:6px}
code{background:var(--code);padding:.1em .3em;border-radius:4px}
pre code{background:none;padding:0}
table{border-collapse:collapse;display:block;overflow-x:auto;margin:1rem 0}
th,td{border:1px solid var(--line);padding:.35rem .7rem;vertical-align:top}
blockquote{margin:0;padding:0 1rem;color:var(--muted);border-left:.25rem solid var(--line)}
h1,h2,h3{line-height:1.25}
h1,h2{border-bottom:1px solid var(--line);padding-bottom:.3rem}
footer{color:var(--muted);font-size:.85rem;margin-top:3rem}
@media (max-width:48rem){.wrap{flex-direction:column;gap:0}nav{flex:none}}
</style>
</head>
<body>
<header>
<a class="name" href="{{.Home}}">Aries</a>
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
