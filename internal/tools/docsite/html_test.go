package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEachAttr(t *testing.T) {
	t.Parallel()
	in := `<p>Use <code>href="docs/a.md"</code> and <code>id="x"</code> in text.</p>` +
		`<!-- <a href="c.md"> -->` +
		`<a href='docs/b.md' data-href="d.md" id=top>b</a><img src=logo.png data-src="e.png" alt="a > b"/>`
	var seen []string
	out, err := eachAttr([]byte(in), func(name, value string) (string, bool, error) {
		seen = append(seen, name+"="+value)
		if name == "href" || name == "src" {
			return "NEW-" + value, true, nil
		}
		return "", false, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"href=docs/b.md", "data-href=d.md", "id=top", "src=logo.png", "data-src=e.png", "alt=a > b"}
	if strings.Join(seen, " ") != strings.Join(want, " ") {
		t.Errorf("attributes seen = %q, want %q", seen, want)
	}
	wantOut := `<p>Use <code>href="docs/a.md"</code> and <code>id="x"</code> in text.</p>` +
		`<!-- <a href="c.md"> -->` +
		`<a href="NEW-docs/b.md" data-href="d.md" id=top>b</a><img src="NEW-logo.png" data-src="e.png" alt="a > b"/>`
	if string(out) != wantOut {
		t.Errorf("eachAttr rewrote\n%s\nwant\n%s", out, wantOut)
	}
}

func TestBuildLeavesCodeAlone(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"README.md":   `<h1 id="aries">Aries</h1><p>Use <code>href="docs/cli.md"</code> or <code>src="logo.png"</code>, and <code>href="#nowhere"</code>.</p>`,
		"docs/cli.md": `<h1 id="cli">CLI</h1>`,
	})
	out := filepath.Join(t.TempDir(), "site")
	err := build(t.Context(), options{root: root, out: out, repoURL: "https://github.com/example/repo", commit: "main", render: identity,
		nav: []section{{Title: "Using", Pages: []string{"docs/cli.md"}}}, log: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "index.html")) //nolint:gosec // the site the test built
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `<code>href="docs/cli.md"</code> or <code>src="logo.png"</code>`) {
		t.Errorf("text in code was changed:\n%s", b)
	}
}

func TestBuildChecksEveryQuoting(t *testing.T) {
	t.Parallel()
	for _, a := range []string{`<a href='docs/nope.md'>x</a>`, `<a href=docs/nope.md>x</a>`, `<a href="docs/cli.md#nope">x</a>`, `<a href='docs/cli.md#nope'>x</a>`} {
		root := testTree(t, map[string]string{
			"README.md":   `<h1 id="aries">Aries</h1><p>` + a + `</p>`,
			"docs/cli.md": `<h1 id="cli">CLI</h1>`,
		})
		err := build(t.Context(), options{root: root, out: filepath.Join(t.TempDir(), "site"), repoURL: "https://github.com/example/repo", commit: "main", render: identity,
			nav: []section{{Title: "Using", Pages: []string{"docs/cli.md"}}}, log: &bytes.Buffer{}})
		if err == nil {
			t.Errorf("%s: the build passed a link that does not resolve", a)
		}
	}
}

func TestBuildDecodesAnchors(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"README.md":   `<h1 id="aries">Aries</h1><p><a href="docs/cli.md#caf%C3%A9">x</a></p>`,
		"docs/cli.md": `<h1 id="café">Café</h1>`,
	})
	err := build(t.Context(), options{root: root, out: filepath.Join(t.TempDir(), "site"), repoURL: "https://github.com/example/repo", commit: "main", render: identity,
		nav: []section{{Title: "Using", Pages: []string{"docs/cli.md"}}}, log: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBuildRefusesSymlinkOut(t *testing.T) {
	t.Parallel()
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, page string
		nav        []string
	}{
		{"docs/h.png", `<h1 id="aries">Aries</h1><p><img src="docs/h.png"></p>`, []string{"docs/cli.md"}},
		{"docs/link.md", `<h1 id="aries">Aries</h1>`, []string{"docs/cli.md", "docs/link.md"}},
	} {
		root := testTree(t, map[string]string{
			"README.md":   tc.page,
			"docs/cli.md": `<h1 id="cli">CLI</h1>`,
		})
		if err := os.Symlink(outside, filepath.Join(root, filepath.FromSlash(tc.name))); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "site")
		err := build(t.Context(), options{root: root, out: out, repoURL: "https://github.com/example/repo", commit: "main", render: identity,
			nav: []section{{Title: "Using", Pages: tc.nav}}, log: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "escapes") && !strings.Contains(err.Error(), "outside") {
			t.Errorf("%s: build = %v, want a symbolic link out of the repository refused", tc.name, err)
		}
	}
}
