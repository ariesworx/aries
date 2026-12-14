package main

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// palette is every color the stylesheet may name: the palette of
// assets/diagrams/README.md, and the one tint dark mode's muted text
// takes, since no color of the palette is legible on Navy.
var palette = map[string]string{
	"#0e0e25": "ink",
	"#535460": "slate",
	"#f1f1f6": "wash",
	"#f4f5f9": "cloud",
	"#2e3192": "indigo",
	"#979af4": "lilac",
	"#161628": "navy",
	"#fff":    "paper",
	"#d1d9e0": "border",
	"#a9aac0": "dark muted",
}

// textPairs are the custom properties drawn as text on a ground.
var textPairs = [][2]string{
	{"--fg", "--bg"},
	{"--link", "--bg"},
	{"--muted", "--bg"},
	{"--fg", "--code"},
	{"--fg", "--note"},
	{"--link", "--note"},
	{"--head-fg", "--head"},
	{"--head-link", "--head"},
}

var (
	rootRule  = regexp.MustCompile(`:root\{([^}]*)\}`)
	hexColor  = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`)
	fontRule  = regexp.MustCompile(`font-family:([^;}]*)`)
	fetchRule = regexp.MustCompile(`(?i)url\(|@import|@font-face|\bfont:`)
)

func TestStylesheet(t *testing.T) {
	t.Parallel()
	for _, c := range hexColor.FindAllString(stylesheet, -1) {
		if _, ok := palette[strings.ToLower(c)]; !ok {
			t.Errorf("color %s is not in the palette", c)
		}
	}
	if m := fetchRule.FindString(stylesheet); m != "" {
		t.Errorf("stylesheet has %q: it must fetch nothing and name each family with font-family", m)
	}
	fonts := fontRule.FindAllStringSubmatch(stylesheet, -1)
	want := map[string]bool{"Helvetica,Arial,sans-serif": false, "Menlo,Consolas,monospace": false}
	for _, f := range fonts {
		stack := strings.ReplaceAll(f[1], " ", "")
		if _, ok := want[stack]; !ok {
			t.Errorf("font-family %q is not the prose or the code stack", f[1])
		}
		want[stack] = true
	}
	for stack, seen := range want {
		if !seen {
			t.Errorf("no font-family %s", stack)
		}
	}
	roots := rootRule.FindAllStringSubmatch(stylesheet, -1)
	if len(roots) != 2 {
		t.Fatalf("want a light and a dark :root, found %d", len(roots))
	}
	for i, r := range roots {
		vars := map[string]string{}
		for _, d := range strings.Split(r[1], ";") {
			k, v, ok := strings.Cut(d, ":")
			if ok {
				vars[k] = v
			}
		}
		for _, p := range textPairs {
			fg, bg := vars[p[0]], vars[p[1]]
			if fg == "" || bg == "" {
				t.Errorf("root %d: %s or %s is not set", i, p[0], p[1])
				continue
			}
			if c := contrast(t, fg, bg); c < 4.5 {
				t.Errorf("root %d: %s %s on %s %s is %.1f:1, under 4.5:1", i, p[0], fg, p[1], bg, c)
			}
		}
	}
}

func TestContrast(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		fg, bg string
		want   float64
	}{
		{"#000", "#fff", 21},
		{"#0e0e25", "#fff", 18.9},
		{"#535460", "#fff", 7.5},
		{"#979af4", "#161628", 7.0},
	} {
		if got := contrast(t, tc.fg, tc.bg); math.Abs(got-tc.want) > 0.05 {
			t.Errorf("contrast(%s, %s) = %.2f, want %.1f", tc.fg, tc.bg, got, tc.want)
		}
	}
}

// contrast is WCAG 2's contrast ratio of two colors in #rgb or #rrggbb.
func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	la, lb := luminance(t, a), luminance(t, b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(t *testing.T, c string) float64 {
	t.Helper()
	h := strings.TrimPrefix(c, "#")
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if len(h) != 6 {
		t.Fatalf("color %q is not #rgb or #rrggbb", c)
	}
	var ch [3]float64
	for i := range ch {
		n, err := strconv.ParseUint(h[2*i:2*i+2], 16, 8)
		if err != nil {
			t.Fatalf("color %q: %v", c, err)
		}
		v := float64(n) / 255
		if v <= 0.03928 {
			v /= 12.92
		} else {
			v = math.Pow((v+0.055)/1.055, 2.4)
		}
		ch[i] = v
	}
	return 0.2126*ch[0] + 0.7152*ch[1] + 0.0722*ch[2]
}
