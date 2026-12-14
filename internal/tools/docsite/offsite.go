package main

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The site loads nothing from outside it: no image, stylesheet, icon,
// font or script from another host, and no data: URL. A page's images
// from elsewhere, such as README's badges, are dropped when the page is
// rendered (dropOffsite), and the built site, the template's head
// included, is then held to the rule (checkOffsite), which fails the
// build naming anything else. Links to other hosts are not loads and
// stay.

// offSite reports whether u, a URL a page would load, is anything but a
// relative path of the site: it has a scheme, or names a host with //
// (a browser reads \ as / and ignores tabs and newlines in a URL).
func offSite(u string) bool {
	u = strings.Map(func(r rune) rune {
		switch r {
		case '\t', '\n', '\r':
			return -1
		case '\\':
			return '/'
		}
		return r
	}, strings.TrimSpace(u))
	return strings.HasPrefix(u, "//") || schemePattern.MatchString(u)
}

// srcsetURLs returns the URLs of a srcset's candidates. A URL that holds
// a comma is cut there, which still leaves its start, and so its scheme
// or host, as a URL of its own.
func srcsetURLs(v string) []string {
	var us []string
	for c := range strings.SplitSeq(v, ",") {
		if f := strings.Fields(c); len(f) > 0 {
			us = append(us, f[0])
		}
	}
	return us
}

var (
	cssURL    = regexp.MustCompile(`(?i)url\(\s*['"]?([^'")\s]*)`)
	cssImport = regexp.MustCompile(`(?i)@import\s*['"]([^'"]*)`)
)

// cssURLs returns the URLs a stylesheet's text loads: url() and @import.
func cssURLs(css string) []string {
	var us []string
	for _, re := range []*regexp.Regexp{cssURL, cssImport} {
		for _, m := range re.FindAllStringSubmatch(css, -1) {
			us = append(us, m[1])
		}
	}
	return us
}

// hrefLoads are the tags whose href is loaded, not followed.
var hrefLoads = map[string]bool{"link": true, "base": true, "image": true, "use": true, "feimage": true}

// loaded returns the URLs that attribute attr of a tag named name loads
// when its page is shown.
func loaded(name, attr, v string) []string {
	switch {
	case attr == "src" || attr == "poster" || attr == "background":
		return []string{v}
	case attr == "srcset" || attr == "imagesrcset":
		return srcsetURLs(v)
	case attr == "data" && name == "object":
		return []string{v}
	case (attr == "href" || attr == "xlink:href") && hrefLoads[name]:
		return []string{v}
	case attr == "style":
		return cssURLs(v)
	}
	return nil
}

// htmlTag is one start or end tag of a page.
type htmlTag struct {
	name        string // lower case, without an end tag's /
	end         bool
	selfClosing bool        // a start tag that ends />
	attrs       [][2]string // a start tag's names and unescaped values
	start, stop int         // b[start:stop] is the tag
}

// tags calls f with every start and end tag of b in order, reading tags
// as eachAttr does, so text (code included) is never taken for a tag.
// Comments and declarations are skipped.
func tags(b []byte, f func(htmlTag)) error {
	var discard bytes.Buffer
	i := 0
	for {
		j := bytes.IndexByte(b[i:], '<')
		if j < 0 {
			return nil
		}
		i += j
		rest := b[i:]
		discard.Reset()
		switch {
		case len(rest) > 2 && rest[1] == '/' && isLetter(rest[2]):
			end := bytes.IndexByte(rest, '>')
			if end < 0 {
				return nil
			}
			k := 2
			for k < end && !isSpace(rest[k]) && rest[k] != '/' {
				k++
			}
			f(htmlTag{name: strings.ToLower(string(rest[2:k])), end: true, start: i, stop: i + end + 1})
			i += end + 1
		case len(rest) > 1 && isLetter(rest[1]):
			k := 1
			for k < len(rest) && !isSpace(rest[k]) && rest[k] != '>' && rest[k] != '/' {
				k++
			}
			t := htmlTag{name: strings.ToLower(string(rest[1:k])), start: i}
			n, err := tag(rest, &discard, func(name, v string) (string, bool, error) {
				t.attrs = append(t.attrs, [2]string{name, v})
				return "", false, nil
			})
			if err != nil {
				return err
			}
			t.stop = i + n
			t.selfClosing = n >= 2 && rest[n-1] == '>' && rest[n-2] == '/'
			f(t)
			i += n
		default:
			n, err := tag(rest, &discard, func(string, string) (string, bool, error) { return "", false, nil })
			if err != nil {
				return err
			}
			i += n
		}
	}
}

// voidTags have no end tag.
var voidTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true,
	"link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true,
}

// emptied are the elements dropOffsite removes when a drop leaves them
// with nothing but whitespace: a badge's link, a picture, and the
// paragraph that held them.
var emptied = map[string]bool{"a": true, "p": true, "picture": true}

// dropsImage reports whether t is an img or source that would load an
// image from outside the site.
func dropsImage(t htmlTag) bool {
	if t.end || (t.name != "img" && t.name != "source") {
		return false
	}
	for _, a := range t.attrs {
		if slices.ContainsFunc(loaded(t.name, a[0], a[1]), offSite) {
			return true
		}
	}
	return false
}

// dropOffsite returns body without the img and source tags that would
// load an image from outside the site, and without an a, p or picture
// that a drop left holding only whitespace. One that was empty before
// (an anchor's target) is kept. The rest of body is kept byte for byte.
func dropOffsite(body []byte) ([]byte, error) {
	type open struct {
		name          string
		at            int // where its start tag is in out
		dropped, kept bool
	}
	var (
		out   bytes.Buffer
		stack []open
		last  int // body[last:] is not yet written
	)
	mark := func(dropped bool) {
		for i := range stack {
			if dropped {
				stack[i].dropped = true
			} else {
				stack[i].kept = true
			}
		}
	}
	text := func(s []byte) {
		out.Write(s)
		if len(bytes.TrimSpace(s)) > 0 {
			mark(false)
		}
	}
	err := tags(body, func(t htmlTag) {
		text(body[last:t.start])
		last = t.stop
		raw := body[t.start:t.stop]
		switch {
		case t.end:
			k := len(stack) - 1
			for k >= 0 && stack[k].name != t.name {
				k--
			}
			if k < 0 {
				out.Write(raw)
				return
			}
			e := stack[k]
			stack = stack[:k]
			if e.dropped && !e.kept && emptied[e.name] {
				out.Truncate(e.at)
				return
			}
			out.Write(raw)
			mark(false)
		case dropsImage(t):
			mark(true)
		case voidTags[t.name] || t.selfClosing:
			out.Write(raw)
			mark(false)
		default:
			stack = append(stack, open{name: t.name, at: out.Len()})
			out.Write(raw)
		}
	})
	if err != nil {
		return nil, err
	}
	text(body[last:])
	return out.Bytes(), nil
}

// checkOffsite fails naming every URL a page of the site would load from
// outside it: in a tag's attributes, and in a style element's text.
func checkOffsite(files map[string][]byte) error {
	names := make([]string, 0, len(files))
	for name := range files {
		if strings.HasSuffix(name, ".html") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var errs []error
	for _, name := range names {
		b := files[name]
		refuse := func(where, u string) {
			errs = append(errs, fmt.Errorf("%s: %s loads %s, which is not a file of the site; fix: copy it into the repository and link it, or remove it", name, where, u))
		}
		style := -1
		err := tags(b, func(t htmlTag) {
			if t.end {
				if t.name == "style" && style >= 0 {
					for _, u := range cssURLs(string(b[style:t.start])) {
						if offSite(u) {
							refuse("<style>", u)
						}
					}
					style = -1
				}
				return
			}
			if t.name == "style" {
				style = t.stop
			}
			for _, a := range t.attrs {
				for _, u := range loaded(t.name, a[0], a[1]) {
					if offSite(u) {
						refuse("<"+t.name+" "+a[0]+">", u)
					}
				}
			}
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}
