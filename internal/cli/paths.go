package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/ariesworx/aries/internal/proto"
)

// printFiles prints an issue's likely files, declared first, and the
// issues others hold whose files overlap them.
func printFiles(w io.Writer, f *proto.Files) {
	if f == nil || len(f.Paths) == 0 && len(f.Overlaps) == 0 {
		return
	}
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	p("\n")
	if len(f.Paths) > 0 {
		p("likely files:\n")
		for _, fp := range f.Paths {
			if fp.Source == proto.PathDeclared {
				p("  %s (declared)\n", esc(fp.Path))
			} else {
				p("  %s\n", esc(fp.Path))
			}
		}
		if f.More > 0 {
			p("  and %d more\n", f.More)
		}
	}
	for _, o := range f.Overlaps {
		p("overlaps %s, held by %s (%s)\n", esc(o.Issue), esc(o.By), esc(o.Session))
	}
}

// printReady prints ready issues, saying which held issues each one's
// files overlap, and which wait to land, handed off done.
func printReady(w io.Writer, issues []proto.Summary) {
	printSummaries(w, issues, func(i int) string {
		var extra string
		if o := issues[i].Overlaps; len(o) > 0 {
			extra = "\toverlaps " + strings.Join(escAll(o), ", ")
		}
		if at := issues[i].HandedOff; at != nil {
			extra += "\tawaiting landing, handed off " + when(*at)
		}
		return extra
	})
}
