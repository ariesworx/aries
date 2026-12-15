package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDropOffsite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, in, want string
	}{
		{
			name: "badges",
			in: "<p align=\"center\">\n  <a href=\"https://example.com/ci\"><img src=\"https://example.com/ci/badge.svg\" alt=\"ci\"></a>\n" +
				"  <a href=\"LICENSE\"><img src=\"https://img.example.com/license.svg\" alt=\"License\"></a>\n</p>\n<p>after</p>",
			want: "\n<p>after</p>",
		},
		{name: "local image", in: `<p><img src="a.png" alt="a"></p>`, want: `<p><img src="a.png" alt="a"></p>`},
		{name: "link keeps its text", in: `<a href="https://example.com">CI <img src="https://example.com/b.svg"></a>`, want: `<a href="https://example.com">CI </a>`},
		{name: "paragraph keeps its text", in: `<p>Hi <img src="https://example.com/a.png"></p>`, want: `<p>Hi </p>`},
		{name: "empty anchor kept", in: `<a id="x"></a><p></p>`, want: `<a id="x"></a><p></p>`},
		{name: "protocol-relative", in: `<span><img src="//example.com/a.png"></span>`, want: `<span></span>`},
		{name: "upper case", in: `<IMG SRC="https://example.com/a.png">x`, want: `x`},
		{name: "unquoted", in: `<img src=https://example.com/a.png>x`, want: `x`},
		{
			name: "picture source",
			in:   `<picture><source srcset="https://example.com/a.png 1x, b.png 2x"><img src="b.png"></picture>`,
			want: `<picture><img src="b.png"></picture>`,
		},
		{name: "picture emptied", in: `<p>x</p><picture><source srcset="https://example.com/a.png"><img src="https://example.com/a.png"></picture>`, want: `<p>x</p>`},
		{name: "code text", in: `<code>&lt;img src="https://example.com/a.png"&gt;</code>`, want: `<code>&lt;img src="https://example.com/a.png"&gt;</code>`},
		{name: "a link is not a load", in: `<a href="https://example.com">x</a>`, want: `<a href="https://example.com">x</a>`},
		{name: "kept child keeps parent", in: `<p><a href="x.html"><img src="a.png"></a> <img src="https://example.com/b.png"></p>`, want: `<p><a href="x.html"><img src="a.png"></a> </p>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := dropOffsite([]byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("dropOffsite(%q)\n got %q\nwant %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestCheckOffsite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, page string
		want       string // in the error; "" for none
	}{
		{name: "local", page: `<link rel="icon" href="favicon.png"><img src="a.png" srcset="a.png 1x, b.png 2x"><script src="x.js"></script><style>p{background:url(a.png)}</style>`},
		{name: "links out", page: `<a href="https://example.com/">x</a><form action="https://example.com/"></form>`},
		{name: "css text in code", page: `<code>url(https://example.com/a.png) @import "https://example.com/a.css"</code>`},
		{name: "img", page: `<img src="https://example.com/a.png">`, want: "https://example.com/a.png"},
		{name: "srcset", page: `<img src="a.png" srcset="a.png 1x, https://example.com/b.png 2x">`, want: "https://example.com/b.png"},
		{name: "protocol-relative", page: `<img src="//example.com/a.png">`, want: "//example.com/a.png"},
		{name: "backslashes", page: `<img src="\\example.com/a.png">`, want: `\\example.com/a.png`},
		{name: "data", page: `<img src="data:image/png;base64,AAAA">`, want: "data:image/png"},
		{name: "script", page: `<script src="https://cdn.example.com/x.js"></script>`, want: "https://cdn.example.com/x.js"},
		{name: "stylesheet", page: `<link rel="stylesheet" href="https://fonts.example.com/a.css">`, want: "https://fonts.example.com/a.css"},
		{name: "icon", page: `<link rel="icon" href="https://example.com/favicon.ico">`, want: "https://example.com/favicon.ico"},
		{name: "preload srcset", page: `<link rel="preload" as="image" imagesrcset="https://example.com/a.png 1x">`, want: "https://example.com/a.png"},
		{name: "base", page: `<base href="https://example.com/">`, want: "https://example.com/"},
		{name: "iframe", page: `<iframe src="https://example.com/embed"></iframe>`, want: "https://example.com/embed"},
		{name: "poster", page: `<video src="v.mp4" poster="https://example.com/p.png"></video>`, want: "https://example.com/p.png"},
		{name: "object", page: `<object data="https://example.com/a.svg"></object>`, want: "https://example.com/a.svg"},
		{name: "svg image", page: `<svg><image href="https://example.com/a.png"/></svg>`, want: "https://example.com/a.png"},
		{name: "svg xlink", page: `<svg><use xlink:href="https://example.com/s.svg#i"/></svg>`, want: "https://example.com/s.svg#i"},
		{name: "style element url", page: `<style>body{background:url( "https://example.com/bg.png" )}</style>`, want: "https://example.com/bg.png"},
		{name: "style element import", page: `<style>@import "https://example.com/a.css";</style>`, want: "https://example.com/a.css"},
		{name: "style attribute", page: `<p style="background:url('https://example.com/bg.png')">x</p>`, want: "https://example.com/bg.png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := checkOffsite(map[string][]byte{"docs/a.html": []byte(tt.page), "a.png": []byte("png")})
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("checkOffsite = %v, want nil", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "docs/a.html")):
				t.Errorf("checkOffsite = %v, want docs/a.html and %q named", err, tt.want)
			}
		})
	}
}

// TestBuildDropsOffsiteImages builds a home page with README's badges:
// the site shows neither, and loads nothing from outside it.
func TestBuildDropsOffsiteImages(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"README.md": `<h1 id="aries">Aries</h1>` + "\n<p align=\"center\">\n" +
			`  <a href="https://example.com/ci"><img src="https://example.com/ci/badge.svg" alt="ci"></a>` + "\n" +
			`  <a href="LICENSE"><img src="https://img.example.com/license.svg" alt="License"></a>` + "\n</p>\n<p>An issue tracker.</p>",
		"LICENSE":     "",
		"docs/cli.md": `<h1 id="cli">CLI</h1>`,
	})
	out := filepath.Join(t.TempDir(), "site")
	err := build(t.Context(), options{root: root, out: out, repoURL: "https://github.com/example/repo", commit: "main", render: identity,
		nav: []section{{Title: "Using", Pages: []string{"docs/cli.md"}}}, log: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	idx, err := os.ReadFile(filepath.Join(out, "index.html")) //nolint:gosec // the site the test built
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"badge.svg", "license.svg", "https://example.com/ci", `align="center"`} {
		if bytes.Contains(idx, []byte(gone)) {
			t.Errorf("index.html still has %q", gone)
		}
	}
	if !bytes.Contains(idx, []byte("An issue tracker.")) {
		t.Errorf("index.html lost the page's text")
	}
}

func TestBuildRefusesOffsiteLoad(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"README.md":   `<h1 id="aries">Aries</h1>`,
		"docs/cli.md": `<h1 id="cli">CLI</h1><script src="https://cdn.example.com/x.js"></script>`,
	})
	out := filepath.Join(t.TempDir(), "site")
	err := build(t.Context(), options{root: root, out: out, repoURL: "https://github.com/example/repo", commit: "main", render: identity,
		nav: []section{{Title: "Using", Pages: []string{"docs/cli.md"}}}, log: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "docs/cli.html") || !strings.Contains(err.Error(), "https://cdn.example.com/x.js") {
		t.Fatalf("build = %v, want docs/cli.html and the script named", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Errorf("build wrote %s although it failed", out)
	}
}
