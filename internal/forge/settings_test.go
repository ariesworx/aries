package forge

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSettingsResolve(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		s      *Settings
		gh     bool
		glab   bool
		kind   Kind
		host   string // GH_HOST or GITLAB_HOST to pass, "" for the default
		refuse string
	}{
		{name: "gitlab", s: &Settings{Kind: "gitlab"}, glab: true, kind: GitLab},
		{name: "gitlab, no glab", s: &Settings{Kind: "gitlab"}, gh: true, refuse: "glab is not on PATH"},
		{name: "gitlab's default url", s: &Settings{Kind: "gitlab", URL: "https://gitlab.com/"}, glab: true, kind: GitLab},
		{name: "gitlab self-managed", s: &Settings{Kind: "gitlab", URL: "https://gitlab.example.com"}, glab: true, kind: GitLab, host: "gitlab.example.com"},
		{name: "gitlab with a path", s: &Settings{Kind: "gitlab", URL: "https://gitlab.example.com/group"}, glab: true, refuse: "the host alone"},
		{name: "glab alone is not chosen", glab: true, kind: None},
		{name: "github, glab but no gh", s: &Settings{Kind: "github"}, glab: true, refuse: "gh is not on PATH"},
		{name: "no setting, gh on PATH", gh: true, kind: GitHub},
		{name: "no setting, no gh", kind: None},
		{name: "kind alone", s: &Settings{Kind: "github"}, gh: true, kind: GitHub},
		{name: "kind alone, no gh", s: &Settings{Kind: "github"}, refuse: "gh is not on PATH"},
		{name: "the default url", s: &Settings{Kind: "github", URL: "https://github.com"}, gh: true, kind: GitHub},
		{name: "the default url with a slash", s: &Settings{Kind: "github", URL: "https://github.com/"}, gh: true, kind: GitHub},
		{name: "enterprise", s: &Settings{Kind: "github", URL: "https://git.example.com"}, gh: true, kind: GitHub, host: "git.example.com"},
		{name: "upper case host", s: &Settings{Kind: "github", URL: "https://Git.Example.com"}, gh: true, kind: GitHub, host: "git.example.com"},
		{name: "none", s: &Settings{Kind: "none"}, gh: true, kind: None},
		{name: "none with a url", s: &Settings{Kind: "none", URL: "https://github.com"}, refuse: "forge.url is set"},
		{name: "url alone", s: &Settings{URL: "https://github.com"}, refuse: "forge.kind is not set"},
		{name: "an unknown kind", s: &Settings{Kind: "bitbucket"}, gh: true, refuse: `forge.kind "bitbucket"`},
		{name: "a kind in upper case", s: &Settings{Kind: "GitLab"}, glab: true, refuse: `forge.kind "GitLab"`},
		{name: "http", s: &Settings{Kind: "github", URL: "http://git.example.com"}, refuse: "https"},
		{name: "a path", s: &Settings{Kind: "github", URL: "https://git.example.com/acme"}, refuse: "the host alone"},
		{name: "userinfo", s: &Settings{Kind: "github", URL: "https://alice@git.example.com"}, refuse: "the host alone"},
		{name: "a query", s: &Settings{Kind: "github", URL: "https://git.example.com?x=1"}, refuse: "the host alone"},
		{name: "a fragment", s: &Settings{Kind: "github", URL: "https://git.example.com#x"}, refuse: "the host alone"},
		{name: "a port", s: &Settings{Kind: "github", URL: "https://git.example.com:8443"}, refuse: "the host alone"},
		{name: "an address", s: &Settings{Kind: "github", URL: "https://192.0.2.1"}, refuse: "host name"},
		{name: "a shell word", s: &Settings{Kind: "github", URL: "https://$(x).example.com"}, refuse: "forge.url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := tc.s.Resolve(func(tool string) bool {
				return tool == "gh" && tc.gh || tool == "glab" && tc.glab
			})
			if tc.refuse != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refuse) {
					t.Fatalf("Resolve = %+v, %v; want a refusal naming %q", got, err, tc.refuse)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Kind != tc.kind || got.Host != tc.host {
				t.Errorf("Resolve = %+v; want kind %q, host %q", got, tc.kind, tc.host)
			}
		})
	}
}

// A brief's forge is the setting's kind alone: no setting is GitHub,
// with gh on PATH or not, so a brief's text and hash never depend on
// the machine.
func TestBriefKind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		s      *Settings
		want   Kind
		refuse bool
	}{
		{s: nil, want: GitHub},
		{s: &Settings{}, want: GitHub},
		{s: &Settings{Kind: "github", URL: "https://git.example.com"}, want: GitHub},
		{s: &Settings{Kind: "none"}, want: None},
		{s: &Settings{Kind: "GitHub"}, refuse: true},
		{s: &Settings{Kind: "gitlab"}, want: GitLab},
		{s: &Settings{Kind: "gitlab", URL: "https://gitlab.example.com"}, want: GitLab},
		{s: &Settings{Kind: "bitbucket"}, refuse: true},
		{s: &Settings{URL: "https://git.example.com"}, refuse: true},
	} {
		got, err := tc.s.BriefKind()
		if (err != nil) != tc.refuse || got != tc.want {
			t.Errorf("%+v.BriefKind() = %q, %v; want %q (refused %v)", tc.s, got, err, tc.want, tc.refuse)
		}
	}
}

// A url other than the kind's default must be the origin's host: an
// agent can edit .aries.yaml, and the host gh is sent to is where gh's
// sign-in for it goes.
func TestResolvedOrigin(t *testing.T) {
	t.Parallel()
	ent := Resolved{Kind: GitHub, Host: "git.example.com"}
	def := Resolved{Kind: GitHub}
	for _, tc := range []struct {
		r      Resolved
		origin string
		ok     bool
	}{
		{ent, "https://git.example.com/acme/widgets.git", true},
		{ent, "ssh://git@git.example.com/acme/widgets.git", true},
		{ent, "git@git.example.com:acme/widgets.git", true},
		{ent, "https://GIT.example.com/acme/widgets", true},
		{ent, "https://github.com/acme/widgets", false},
		{ent, "https://git.example.com.evil.example/acme/widgets", false},
		{ent, "", false},
		{ent, "/srv/git/widgets.git", false},
		{def, "https://github.com/acme/widgets", true},
		{def, "", true}, // gh reads the checkout's own remote
		{Resolved{Kind: None}, "", true},
		// GitLab's default host is held to the origin too: aries names it
		// to glab, and glab's tokens go there.
		{Resolved{Kind: GitLab}, "git@gitlab.com:acme/sub/app.git", true},
		{Resolved{Kind: GitLab}, "https://gitlab.example.com/acme/app.git", false},
		{Resolved{Kind: GitLab}, "", false},
		{Resolved{Kind: GitLab, Host: "gitlab.example.com"}, "https://gitlab.example.com/acme/app.git", true},
		{Resolved{Kind: GitLab, Host: "gitlab.example.com"}, "git@gitlab.com:acme/app.git", false},
	} {
		err := tc.r.CheckOrigin(tc.origin)
		if (err == nil) != tc.ok {
			t.Errorf("%+v CheckOrigin(%q) = %v; want ok %v", tc.r, tc.origin, err, tc.ok)
		}
	}
	// The fix names what to do: the origin's host for the url, and with
	// no url, never "leave it out"; with no origin, adding one.
	for _, tc := range []struct {
		r          Resolved
		origin     string
		has, hasnt string
	}{
		{Resolved{Kind: GitLab}, "https://gitlab.example.com/acme/app.git", "set forge.url to https://gitlab.example.com", "leave it out"},
		{Resolved{Kind: GitLab}, "", "git remote add origin", "leave it out"},
		{Resolved{Kind: GitLab, Host: "gitlab.example.com"}, "git@gitlab.com:acme/app.git", "set forge.url to https://gitlab.com", "\x00"},
		{ent, "https://github.com/acme/widgets", "leave it out", "\x00"},
	} {
		var se *SettingError
		if err := tc.r.CheckOrigin(tc.origin); !errors.As(err, &se) || !strings.Contains(se.Fix, tc.has) || strings.Contains(se.Fix, tc.hasnt) {
			t.Errorf("%+v CheckOrigin(%q) = %v; want a fix with %q and without %q", tc.r, tc.origin, err, tc.has, tc.hasnt)
		}
	}
}

func TestRemoteHost(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"https://github.com/acme/widgets.git":        "github.com",
		"https://alice@git.example.com/acme/w":       "git.example.com",
		"ssh://git@git.example.com:2222/acme/w.git":  "git.example.com",
		"git@git.example.com:acme/w.git":             "git.example.com",
		"git.example.com:acme/w.git":                 "git.example.com",
		"/srv/git/widgets.git":                       "",
		"file:///srv/git/widgets.git":                "",
		"./widgets":                                  "",
		"https://git.example.com/acme/w?x=$(reboot)": "git.example.com",
		"": "",
	} {
		if got := RemoteHost(in); got != want {
			t.Errorf("RemoteHost(%q) = %q; want %q", in, got, want)
		}
	}
}

// Every known kind names its CI and dependency paths for the merge
// floor, which holds them all whatever the setting says.
func TestKindPaths(t *testing.T) {
	t.Parallel()
	ci, deps := CIPaths(), DependencyPaths()
	for _, want := range []string{".github/workflows/**", ".github/actions/**", ".github/CODEOWNERS"} {
		if !slices.Contains(ci, want) {
			t.Errorf("CIPaths() = %v; want %q in it", ci, want)
		}
	}
	for _, want := range []string{".gitlab-ci.yml", ".gitlab/**", "CODEOWNERS", "docs/CODEOWNERS"} {
		if !slices.Contains(ci, want) {
			t.Errorf("CIPaths() = %v; want GitLab's %q in it", ci, want)
		}
	}
	if !slices.Contains(deps, ".github/dependabot.yml") {
		t.Errorf("DependencyPaths() = %v; want .github/dependabot.yml in it", deps)
	}
	// Renovate's files are no forge's own, and every forge's projects
	// use it: they are held whatever the kind.
	for _, want := range []string{"renovate.json", "renovate.json5", ".renovaterc", ".renovaterc.json", ".renovaterc.json5",
		".github/renovate.json", ".github/renovate.json5", ".gitlab/renovate.json", ".gitlab/renovate.json5",
		".gitea/renovate.json", ".gitea/renovate.json5", ".forgejo/renovate.json", ".forgejo/renovate.json5"} {
		if !slices.Contains(deps, want) {
			t.Errorf("DependencyPaths() = %v; want Renovate's %q in it", deps, want)
		}
	}
	// package.json's renovate key is not held: the maintainer decided not
	// to hold every package.json change (14 Dec 2026).
	if slices.Contains(deps, "package.json") {
		t.Errorf("DependencyPaths() = %v; want package.json left out", deps)
	}
}

// Each kind's forge is read through its own command.
func TestResolvedTool(t *testing.T) {
	t.Parallel()
	for k, want := range map[Kind]string{GitHub: "gh", GitLab: "glab", None: ""} {
		if got := (Resolved{Kind: k}).Tool(); got != want {
			t.Errorf("Resolved{%s}.Tool() = %q; want %q", k, got, want)
		}
	}
}
