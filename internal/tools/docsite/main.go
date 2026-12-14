// Command docsite builds the documentation site from the repository's
// Markdown: README.md as the landing page, every page of docs/, and
// SECURITY.md and CHANGELOG.md. It is not part of aries or ariesd, and
// the docs workflow (.github/workflows/docs.yml) runs it.
//
//	docsite [--root DIR] [--commit REF] [--pandoc PATH] OUT
//
// Each page is rendered by pandoc (GitHub-flavored Markdown in, HTML
// out, with GitHub's heading ids, in pandoc's sandbox, which reads no
// file and fetches nothing), then laid into one page template with the
// navigation, a banner naming the latest release from CHANGELOG.md, and
// a link to the page's source. Links are rewritten: a page's link to
// another page goes to its .html, an image the pages show is copied into
// the site, and a link to any other file of the repository goes to that
// file on GitHub at REF. An image from another host, such as README's
// badges, is dropped from the page (offsite.go), so the site loads
// nothing from outside it. The build fails, writing nothing, if a link
// or an anchor on the site does not resolve, if a page would still load
// anything from outside the site (a stylesheet, an icon, a script, a
// CSS url()), or if a page of docs/ is in no section of the navigation
// (nav.go).
//
// Every link on the site is relative, so the site works at any address:
// a Pages URL, a custom domain or a directory opened in a browser. The
// address is the maintainer's choice and appears nowhere here.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
)

// defaultRepoURL is the repository's address, where links to files that
// are not pages go (AGENTS.md, rule 1, names it as an exception).
const defaultRepoURL = "https://github.com/ariesworx/aries"

const usage = `usage:
  docsite [--root DIR] [--commit REF] [--pandoc PATH] OUT

  OUT  the directory to write the site to, which must not exist or be empty

  --root DIR     the repository's root (default .)
  --commit REF   the commit or branch links to the repository's files name (default main)
  --pandoc PATH  the pandoc to run (default pandoc, from PATH)`

type usageError string

func (e usageError) Error() string { return string(e) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run runs the command in args and returns the exit code: 0 on success,
// 1 on failure and 2 on a usage error.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	err := parseAndBuild(ctx, args, stdout)
	if err == nil {
		return 0
	}
	_, _ = fmt.Fprintf(stderr, "docsite: %v\n", err)
	if _, ok := errors.AsType[usageError](err); ok {
		_, _ = fmt.Fprintln(stderr, usage)
		return 2
	}
	return 1
}

func parseAndBuild(ctx context.Context, args []string, stdout io.Writer) error {
	fl := flag.NewFlagSet("docsite", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	root := fl.String("root", ".", "the repository's root")
	commit := fl.String("commit", "main", "the commit or branch links to the repository's files name")
	bin := fl.String("pandoc", "pandoc", "the pandoc to run")
	if err := fl.Parse(args); err != nil {
		return usageError(err.Error())
	}
	if fl.NArg() != 1 {
		return usageError("want OUT")
	}
	if !refPattern.MatchString(*commit) {
		return usageError(fmt.Sprintf("--commit %q is not a commit or a branch name", *commit))
	}
	return build(ctx, options{
		root:    *root,
		out:     fl.Arg(0),
		repoURL: defaultRepoURL,
		commit:  *commit,
		render:  pandoc(*bin),
		nav:     defaultNav,
		log:     stdout,
	})
}
