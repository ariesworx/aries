package forge

import (
	"net/url"
	"strings"

	"github.com/ariesworx/aries/internal/lazyregexp"
	"github.com/ariesworx/aries/internal/safetext"
)

// Kind is a kind of forge, as the forge: setting names it.
type Kind string

// The kinds aries knows. None turns the forge's features off: aries
// prs merges, aries outcome's reads of the host, and the dispatcher.
const (
	GitHub Kind = "github"
	None   Kind = "none"
)

// kindInfo is what aries knows of a kind: its URL when the setting
// names none, the command it runs, and the paths in a repository that
// configure its CI and its dependency updates, which the merge floor
// holds for every kind whatever the setting says (docs/design/forge.md
// §4).
type kindInfo struct {
	kind Kind
	url  string
	tool string
	ci   []string
	deps []string
}

// kinds are the known forges, None aside. GitLab and Bitbucket add
// theirs here.
var kinds = []kindInfo{{
	kind: GitHub,
	url:  "https://github.com",
	tool: "gh",
	ci:   []string{".github/workflows/**", ".github/actions/**", ".github/CODEOWNERS"},
	deps: []string{".github/dependabot.yml"},
}}

func info(k Kind) (kindInfo, bool) {
	for _, i := range kinds {
		if i.kind == k {
			return i, true
		}
	}
	return kindInfo{}, false
}

// CIPaths are every known forge's CI configuration paths, as the merge
// rule's globs.
func CIPaths() []string {
	var out []string
	for _, i := range kinds {
		out = append(out, i.ci...)
	}
	return out
}

// DependencyPaths are every known forge's dependency-update
// configuration paths, as the merge rule's globs.
func DependencyPaths() []string {
	var out []string
	for _, i := range kinds {
		out = append(out, i.deps...)
	}
	return out
}

// Settings is the forge: setting of .aries.yaml: the forge's kind and
// its URL, which defaults to the kind's public one. It is read where a
// command needs the forge (Resolve), not when the file is, so that a
// teammate's older aries, which does not know a kind a newer one added,
// still reaches the server.
type Settings struct {
	Kind Kind   `yaml:"kind"`
	URL  string `yaml:"url"`
}

// Resolved is a forge setting checked and filled in: its kind, and the
// host to hand the forge's command when it is not the kind's default
// (GH_HOST for gh), "" when it is.
type Resolved struct {
	Kind Kind
	Host string
}

// SettingError is a forge setting aries refuses: its message, and the
// fix that names what to change.
type SettingError struct {
	Msg string
	Fix string
}

func (e *SettingError) Error() string { return e.Msg }

// settingFix is the fix of a setting written wrong.
const settingFix = "write .aries.yaml's forge: as kind: github or kind: none, and url: as https:// and the forge's host alone, or leave url out for the kind's own (docs/setup.md, The forge)"

// hostName is a DNS name of at least two labels, lower case, whose
// last label is not all digits: no address, no port, nothing a shell
// reads.
var hostName = lazyregexp.New(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]([a-z0-9-]*[a-z0-9])?$`)

// Resolve checks the setting s (nil when .aries.yaml has none) and
// fills it in. With no setting, the forge is GitHub when gh is on PATH
// (ghFound) and None otherwise, as aries chose before the setting; a
// setting of GitHub with no gh is refused, since it asks for what
// cannot run.
func (s *Settings) Resolve(ghFound bool) (Resolved, error) {
	if s == nil || (s.Kind == "" && s.URL == "") {
		if ghFound {
			return Resolved{Kind: GitHub}, nil
		}
		return Resolved{Kind: None}, nil
	}
	switch {
	case s.Kind == "":
		return Resolved{}, &SettingError{Msg: "forge.kind is not set, and forge.url is", Fix: settingFix}
	case s.Kind == None && s.URL != "":
		return Resolved{}, &SettingError{Msg: "forge.url is set with forge.kind none", Fix: settingFix}
	case s.Kind == None:
		return Resolved{Kind: None}, nil
	}
	ki, ok := info(s.Kind)
	if !ok {
		return Resolved{}, &SettingError{
			Msg: "forge.kind " + quote(string(s.Kind)) + " is not a forge this aries knows",
			Fix: "run `aries upgrade` if a newer aries knows it, else " + settingFix}
	}
	host, err := settingHost(s.URL)
	if err != nil {
		return Resolved{}, err
	}
	if !ghFound && ki.tool == "gh" {
		return Resolved{}, &SettingError{Msg: "forge.kind is github, and gh is not on PATH",
			Fix: "install gh (https://cli.github.com) and sign it in with `gh auth login`, or set forge.kind to none"}
	}
	if def, _ := settingHost(ki.url); host == def {
		host = ""
	}
	return Resolved{Kind: s.Kind, Host: host}, nil
}

// BriefKind is the forge a brief is rendered for: the setting's kind
// alone, and GitHub with no setting, whether gh is on PATH or not
// (docs/design/forge.md §5). A brief runs nothing, so it looks for no
// command, and its text and hash never depend on the machine that
// rendered it; a setting written wrong (a kind this aries does not
// know, `GitHub` among them, or a url with no kind) is refused as
// Resolve refuses it.
func (s *Settings) BriefKind() (Kind, error) {
	r, err := s.Resolve(true)
	if err != nil {
		return "", err
	}
	return r.Kind, nil
}

// Tool is the command the kind's forge is read through: "gh".
func (r Resolved) Tool() string {
	ki, _ := info(r.Kind)
	return ki.tool
}

// settingHost is the host forge.url names, lower case, held to https
// and a host name alone: no userinfo, port, path, query or fragment.
func settingHost(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	bad := func(why string) error {
		return &SettingError{Msg: "forge.url " + quote(raw) + ": " + why, Fix: settingFix}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", bad("not a URL")
	}
	if u.Scheme != "https" {
		return "", bad("not https")
	}
	if u.User != nil || u.Port() != "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return "", bad("give https:// and the host alone")
	}
	host := strings.ToLower(u.Hostname())
	if !hostName.MatchString(host) {
		return "", bad("not a host name")
	}
	return host, nil
}

// CheckOrigin refuses a host other than the kind's default unless it is
// the host of the checkout's origin (originURL, "" when it has none):
// gh sends its sign-in for a host to that host, and .aries.yaml is a
// file an agent can edit, so the setting may only name the forge the
// checkout already pushes to. The default host needs no check: gh reads
// the checkout's own remote.
func (r Resolved) CheckOrigin(originURL string) error {
	if r.Host == "" {
		return nil
	}
	if RemoteHost(originURL) != r.Host {
		return &SettingError{
			Msg: "forge.url names " + r.Host + ", which is not the host of the checkout's origin",
			Fix: "set forge.url to the host origin's URL names, or leave it out for the kind's own"}
	}
	return nil
}

// RemoteHost is the host of a git remote's URL, lower case: https,
// ssh or git URLs, and scp-like user@host:path; "" for a local path, a
// file URL, or a host that is not a host name.
func RemoteHost(remote string) string {
	var host string
	if scheme, _, ok := strings.Cut(remote, "://"); ok {
		switch strings.ToLower(scheme) {
		case "https", "http", "ssh", "git":
		default:
			return ""
		}
		u, err := url.Parse(remote)
		if err != nil {
			return ""
		}
		host = u.Hostname()
	} else {
		before, _, ok := strings.Cut(remote, ":")
		if !ok || strings.ContainsAny(before, `/\`) {
			return ""
		}
		_, host, _ = strings.Cut(before, "@")
		if !strings.Contains(before, "@") {
			host = before
		}
	}
	host = strings.ToLower(host)
	if !hostName.MatchString(host) {
		return ""
	}
	return host
}

// quote is the repository's text s, cut and quoted so that none of it
// can pose as the fix.
func quote(s string) string { return safetext.From(s).Cut(64).Quote() }
