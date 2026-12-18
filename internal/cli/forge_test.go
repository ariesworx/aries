package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/brief"
	"github.com/ariesworx/aries/internal/forge/github"
	"github.com/ariesworx/aries/internal/forge/gitlab"
	"github.com/ariesworx/aries/internal/proto"
)

// openForge reads the forge: setting: with none, GitHub when gh is on
// PATH and no forge otherwise; kind none is no forge; a url other than
// github.com's must be the origin's host, and is handed to gh.
func TestOpenForge(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	const base = "project: 0f6e5c1a-1111-4222-8333-444455556666\nserver:\n  url: https://aries.example.com\n"
	for _, tc := range []struct {
		name   string
		forge  string
		origin string
		gh     bool
		glab   bool
		kind   string // the forge's name; "" for github
		host   string // the GH_HOST or GITLAB_HOST handed to the command; "-" for no forge
		refuse string
	}{
		{name: "gitlab", forge: "forge:\n  kind: gitlab\n", origin: "git@gitlab.com:acme/app.git", glab: true, kind: "gitlab"},
		{name: "gitlab with an origin elsewhere", forge: "forge:\n  kind: gitlab\n", origin: "https://gitlab.example.com/acme/app.git",
			glab: true, refuse: "not the host of the checkout's origin"},
		{name: "gitlab, no glab", forge: "forge:\n  kind: gitlab\n", gh: true, refuse: "glab is not on PATH"},
		{name: "gitlab self-managed at the origin's host", forge: "forge:\n  kind: gitlab\n  url: https://gitlab.example.com\n",
			origin: "git@gitlab.example.com:acme/sub/app.git", glab: true, kind: "gitlab", host: "gitlab.example.com"},
		{name: "gitlab self-managed not the origin's host", forge: "forge:\n  kind: gitlab\n  url: https://gitlab.example.com\n",
			origin: "https://gitlab.com/acme/app.git", glab: true, refuse: "not the host of the checkout's origin"},
		{name: "glab alone with no setting is no forge", glab: true, host: "-"},
		{name: "no setting, gh", gh: true},
		{name: "no setting, no gh", host: "-"},
		{name: "none", forge: "forge:\n  kind: none\n", gh: true, host: "-"},
		{name: "github, no gh", forge: "forge:\n  kind: github\n", refuse: "gh is not on PATH"},
		{name: "enterprise at the origin's host", forge: "forge:\n  kind: github\n  url: https://git.example.com\n",
			origin: "git@git.example.com:acme/widgets.git", gh: true, host: "git.example.com"},
		{name: "enterprise not the origin's host", forge: "forge:\n  kind: github\n  url: https://git.example.com\n",
			origin: "https://github.com/acme/widgets.git", gh: true, refuse: "not the host of the checkout's origin"},
		{name: "enterprise with no origin", forge: "forge:\n  kind: github\n  url: https://git.example.com\n",
			gh: true, refuse: "the checkout has no origin"},
		{name: "gitlab with no origin", forge: "forge:\n  kind: gitlab\n", glab: true, refuse: "the checkout has no origin"},
		{name: "a kind not known", forge: "forge:\n  kind: bitbucket\n", gh: true, refuse: "not a forge this aries knows"},
		{name: "a url with a path", forge: "forge:\n  kind: github\n  url: https://git.example.com/acme\n", gh: true, refuse: "host alone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, ".aries.yaml"), base+tc.forge)
			gitRun(t, dir, "init", "-q")
			if tc.origin != "" {
				gitRun(t, dir, "remote", "add", "origin", tc.origin)
			}
			r := &runner{dir: dir, env: Env{LookPath: func(name string) (string, error) {
				if name == "gh" && tc.gh || name == "glab" && tc.glab {
					return "/usr/bin/" + name, nil
				}
				return "", errors.New("not found")
			}}}
			f, err := r.openForge(t.Context(), dir, []string{"ci"})
			if tc.refuse != "" {
				var pe *proto.Error
				if !errors.As(err, &pe) || pe.Code != proto.CodeInvalid || pe.Fix == "" || !strings.Contains(pe.Message, tc.refuse) {
					t.Fatalf("openForge = %v, %v; want a refusal with a fix naming %q", f, err, tc.refuse)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.host == "-" {
				if f != nil {
					t.Errorf("openForge = %+v; want no forge", f)
				}
				return
			}
			switch g := f.(type) {
			case *github.GitHub:
				if tc.kind != "" || g.Host != tc.host || g.Dir != dir || !slices.Equal(g.Workflows, []string{"ci"}) {
					t.Errorf("openForge = %+v; want %q in %s with host %q", g, tc.kind, dir, tc.host)
				}
			case *gitlab.GitLab:
				if tc.kind != "gitlab" || g.Host != tc.host || g.Dir != dir || !slices.Equal(g.Workflows, []string{"ci"}) {
					t.Errorf("openForge = %+v; want %q in %s with host %q", g, tc.kind, dir, tc.host)
				}
			default:
				t.Errorf("openForge = %#v; want a forge", f)
			}
		})
	}
}

// A brief's forge is the setting's kind alone: with no forge: key and
// no gh, the repository's template still renders its [github] lines;
// kind gitlab keeps a template's [gitlab] lines instead, and kind none
// drops both.
func TestBriefForge(t *testing.T) {
	t.Parallel()
	tmpl, err := os.ReadFile(filepath.Join("..", "..", ".aries", "brief.txt"))
	if err != nil {
		t.Fatal(err)
	}
	tp, err := brief.Parse(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	// A GitLab project's own template: its [gitlab] line renders for kind
	// gitlab alone, with no glab on PATH either.
	glTmpl, err := brief.Parse([]byte("version: 1\n\n[gitlab] Read the pipeline with glab ci status.\n[github] Read the checks with gh pr checks.\n"))
	if err != nil {
		t.Fatal(err)
	}
	const base = "project: 0f6e5c1a-1111-4222-8333-444455556666\nserver:\n  url: https://aries.example.com\n"
	for _, tc := range []struct {
		name, forge string
		lines       bool
		gitlab      bool
		refuse      string
	}{
		{name: "no key", lines: true},
		{name: "github", forge: "forge:\n  kind: github\n", lines: true},
		{name: "gitlab", forge: "forge:\n  kind: gitlab\n", gitlab: true},
		{name: "none", forge: "forge:\n  kind: none\n"},
		{name: "a kind written wrong", forge: "forge:\n  kind: GitHub\n", refuse: "not a forge this aries knows"},
		{name: "a url with no kind", forge: "forge:\n  url: https://git.example.com\n", refuse: "forge.kind is not set"},
	} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".aries.yaml"), base+tc.forge)
		kind, err := briefForge(dir)
		if tc.refuse != "" {
			var pe *proto.Error
			if !errors.As(err, &pe) || pe.Fix == "" || !strings.Contains(pe.Message, tc.refuse) {
				t.Errorf("%s: briefForge = %q, %v; want a refusal naming %q", tc.name, kind, err, tc.refuse)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		in := brief.Input{Harness: brief.Desktop, Forge: kind, Issue: proto.Issue{ID: "ar-1"}}
		text := tp.Render(in)
		if got := strings.Contains(text, "gh pr checks --required") && strings.Contains(text, "turn on Auto-fix"); got != tc.lines {
			t.Errorf("%s: the [github] lines rendered %v; want %v\n%s", tc.name, got, tc.lines, text)
		}
		gl := glTmpl.Render(brief.Input{Harness: brief.Desktop, Forge: kind, Issue: proto.Issue{ID: "ar-1"}})
		if got := strings.Contains(gl, "glab ci status"); got != tc.gitlab {
			t.Errorf("%s: the [gitlab] line rendered %v; want %v\n%s", tc.name, got, tc.gitlab, gl)
		}
		if got := strings.Contains(gl, "gh pr checks"); got != tc.lines {
			t.Errorf("%s: a GitLab template's [github] line rendered %v; want %v\n%s", tc.name, got, tc.lines, gl)
		}
	}
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // git, with the test's arguments
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
