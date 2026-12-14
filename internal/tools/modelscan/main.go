// Command modelscan proposes changes to the project's model labels,
// .aries/models.yaml (docs/design/dispatcher.md §4, As built: model
// labels): it reads each vendor's public page of model names, finds the
// model ids on it by a pattern of its own, and writes a report of the ids
// no label names (to add) and the labels whose ids the page no longer
// names (to retire). It changes no file; the model-labels workflow opens
// or updates one issue with the report, for a person to decide.
//
// What it fetches is fixed here, not read from the repository: an
// edited file could otherwise have CI fetch anything. It fetches HTTPS
// alone, on the hosts in AllowedHosts, follows no redirect off them,
// reads at most MaxBody of a page within Timeout, and quotes nothing of a
// page but the ids its pattern matched, each also a valid model id.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/modellabels"
)

const (
	// MaxBody is the most of a page it reads.
	MaxBody = 2 << 20
	// MaxIDs is the most ids it takes from one page.
	MaxIDs = 100
	// Timeout bounds each page's fetch.
	Timeout = 30 * time.Second
	// maxRedirects bounds the redirects it follows, on allowed hosts.
	maxRedirects = 5
)

// Source is one vendor's public page of model names and the pattern of
// the model ids on it. Example is an id the pattern must find, for the
// tests.
type Source struct {
	Vendor  string
	URL     string
	Pattern *regexp.Regexp
	Example string
}

// AllowedHosts are the vendors' documentation hosts: the only hosts it
// fetches from, a redirect's included.
var AllowedHosts = []string{
	"docs.claude.com", "docs.anthropic.com", "platform.claude.com",
	"platform.openai.com",
	"ai.google.dev",
	"docs.x.ai",
}

// Sources are the pages it reads: Claude, OpenAI, Gemini and Grok.
var Sources = []Source{
	{Vendor: "Anthropic", URL: "https://docs.claude.com/en/docs/about-claude/models/overview",
		Pattern: regexp.MustCompile(`\bclaude-[a-z]+-\d+(?:-\d{1,2})?\b`), Example: "claude-fable-5-2"},
	{Vendor: "OpenAI", URL: "https://platform.openai.com/docs/models",
		Pattern: regexp.MustCompile(`\bgpt-\d+(?:\.\d+)?(?:-(?:mini|nano|pro|codex))*\b`), Example: "gpt-5.1-mini"},
	{Vendor: "Google", URL: "https://ai.google.dev/gemini-api/docs/models",
		Pattern: regexp.MustCompile(`\bgemini-\d+(?:\.\d+)?-(?:flash-lite|flash|pro)(?:-preview)?\b`), Example: "gemini-2.5-flash-lite"},
	{Vendor: "xAI", URL: "https://docs.x.ai/docs/models",
		Pattern: regexp.MustCompile(`\bgrok-\d+(?:\.\d+)?(?:-(?:fast|mini|reasoning|non-reasoning|code))*\b`), Example: "grok-4-fast-reasoning"},
}

// Scanner fetches the pages. Client is the HTTP client (a default one
// with Timeout when nil); Allowed the hosts it may fetch from.
type Scanner struct {
	Client  *http.Client
	Allowed []string
}

// Result is what one page gave: its ids, sorted, or why it gave none,
// in the scanner's words, never the page's.
type Result struct {
	Source Source
	IDs    []string
	Err    string
}

// Report is every page's result.
type Report struct {
	Results []Result
}

var (
	errRedirect      = errors.New("a redirect off the vendors' documentation hosts was refused")
	errManyRedirects = fmt.Errorf("it redirected more than %d times", maxRedirects)
)

func (s *Scanner) client() *http.Client {
	c := &http.Client{Timeout: Timeout}
	if s.Client != nil {
		cp := *s.Client
		c = &cp
		if c.Timeout == 0 {
			c.Timeout = Timeout
		}
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		switch {
		case s.refuse(req.URL) != "":
			return errRedirect
		case len(via) >= maxRedirects:
			return errManyRedirects
		}
		return nil
	}
	return c
}

// refuse says why u may not be fetched, or "".
func (s *Scanner) refuse(u *url.URL) string {
	switch {
	case u.Scheme != "https":
		return "not HTTPS"
	case !slices.Contains(s.Allowed, u.Hostname()):
		return "not a vendor's documentation host"
	}
	return ""
}

// Scan reads each source's page.
func (s *Scanner) Scan(ctx context.Context, sources []Source) Report {
	c := s.client()
	var r Report
	for _, src := range sources {
		ids, err := s.fetch(ctx, c, src)
		res := Result{Source: src, IDs: ids}
		if err != nil {
			res.Err, res.IDs = err.Error(), nil
		}
		r.Results = append(r.Results, res)
	}
	return r
}

func (s *Scanner) fetch(ctx context.Context, c *http.Client, src Source) ([]string, error) {
	u, err := url.Parse(src.URL)
	if err != nil {
		return nil, errors.New("its URL does not parse")
	}
	if why := s.refuse(u); why != "" {
		return nil, errors.New(why)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("its request could not be made")
	}
	req.Header.Set("User-Agent", "aries-modelscan")
	resp, err := c.Do(req)
	for _, known := range []error{errRedirect, errManyRedirects} {
		if errors.Is(err, known) {
			return nil, known
		}
	}
	if err != nil {
		return nil, errors.New("it could not be fetched (network, TLS or timeout)")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("it answered status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, errors.New("its body could not be read")
	}
	if len(b) > MaxBody {
		return nil, fmt.Errorf("it is larger than %d bytes", MaxBody)
	}
	var ids []string
	for _, id := range src.Pattern.FindAllString(string(b), -1) {
		if !modellabels.ModelRE.MatchString(id) || slices.Contains(ids, id) {
			continue
		}
		if len(ids) == MaxIDs {
			break
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

// Title is the issue's title, which the workflow finds it by.
const Title = "Model labels: proposed changes"

// Unchecked are the lines of what the report could not check: a page that
// failed, and a label whose id no page this tool reads covers.
func (r Report) Unchecked(tb *modellabels.Table) []string {
	_, _, unchecked := r.sort(tb)
	return unchecked
}

// Markdown is the report as an issue's body, with what was not checked
// at its end, or "" when it proposes nothing to add or retire: what was
// not checked alone is no proposal, and the workflow closes the issue.
func (r Report) Markdown(tb *modellabels.Table) string {
	add, retire, unchecked := r.sort(tb)
	if len(add)+len(retire) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Proposed by `internal/tools/modelscan` from the vendors' public model pages, against `" + modellabels.File + "`. ")
	b.WriteString("It quotes only model ids its patterns matched. A person decides, and changes the file by pull request.\n")
	section := func(head string, lines []string) {
		if len(lines) > 0 {
			b.WriteString("\n### " + head + "\n\n" + strings.Join(lines, "\n") + "\n")
		}
	}
	section("To add: ids no label names", add)
	section("To retire: labels whose ids their vendor's page no longer names", retire)
	section("Not checked", unchecked)
	return b.String()
}

// sort reads the results against tb: the lines to add, to retire, and
// not checked.
func (r Report) sort(tb *modellabels.Table) (add, retire, unchecked []string) {
	for _, res := range r.Results {
		if res.Err != "" {
			unchecked = append(unchecked, fmt.Sprintf("- %s: not checked: %s", res.Source.Vendor, res.Err))
			continue
		}
		var ids []string
		for _, id := range res.IDs {
			if !slices.ContainsFunc(tb.Labels, func(l modellabels.Label) bool { return l.Model == id }) {
				ids = append(ids, "`"+id+"`")
			}
		}
		if len(ids) > 0 {
			add = append(add, fmt.Sprintf("- %s: %s", res.Source.Vendor, strings.Join(ids, ", ")))
		}
	}
	for _, l := range tb.Labels {
		i := slices.IndexFunc(r.Results, func(res Result) bool { return res.Source.Pattern.FindString(l.Model) == l.Model })
		switch {
		case i < 0:
			unchecked = append(unchecked, fmt.Sprintf("- `%s%s` (`%s`): no vendor's page this tool reads covers its id", modellabels.Prefix, l.Name, l.Model))
		case r.Results[i].Err == "" && !slices.Contains(r.Results[i].IDs, l.Model):
			retire = append(retire, fmt.Sprintf("- `%s%s` (`%s`): %s's page no longer names it", modellabels.Prefix, l.Name, l.Model, r.Results[i].Source.Vendor))
		}
	}
	return add, retire, unchecked
}

// run reads the repository's labels, scans and writes the report to -out
// (empty when there is nothing to propose).
func run(ctx context.Context, s *Scanner, sources []Source, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("modelscan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	top := fs.String("top", ".", "the repository's top")
	out := fs.String("out", "model-labels.md", "where to write the report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	tb, err := modellabels.Load(*top)
	if err != nil {
		return err
	}
	r := s.Scan(ctx, sources)
	md := r.Markdown(tb)
	if err := os.WriteFile(filepath.Clean(*out), []byte(md), 0o600); err != nil {
		return err
	}
	for _, line := range r.Unchecked(tb) {
		_, _ = fmt.Fprintln(stderr, "modelscan:", strings.TrimPrefix(line, "- "))
	}
	if md == "" {
		_, _ = fmt.Fprintf(stderr, "modelscan: nothing to propose for %d labels (%s)\n", len(tb.Labels), tb.Source)
	} else {
		_, _ = fmt.Fprintf(stderr, "modelscan: wrote proposals for %d labels (%s) to %s\n", len(tb.Labels), tb.Source, *out)
	}
	return nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := run(ctx, &Scanner{Allowed: AllowedHosts}, Sources, os.Args[1:], os.Stderr); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "modelscan:", err)
		cancel()
		os.Exit(1) //nolint:gocritic // cancel was called
	}
}
