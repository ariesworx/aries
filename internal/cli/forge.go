package cli

import (
	"context"
	"errors"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/forge/github"
	"github.com/ariesworx/aries/internal/forge/gitlab"
	"github.com/ariesworx/aries/internal/gitx"
	"github.com/ariesworx/aries/internal/proto"
)

// openForge is the forge of the repository at top, as its .aries.yaml's
// forge: setting names it (docs/design/forge.md): nil for kind none, or
// for no setting with no gh on PATH. A setting written wrong is refused
// with its fix, and so is a url other than the kind's own that is not
// the host of the checkout's origin. workflows, when set, are the only
// workflows whose runs a change's Detail counts: GitHub's workflows by
// name, GitLab's pipelines by source. It is the
// one place a command chooses its forge.
func (r *runner) openForge(ctx context.Context, top string, workflows []string) (forge.Forge, error) {
	var s *forge.Settings
	if cfg, err := client.LoadConfig(top); err == nil {
		s = cfg.Forge
	}
	res, err := s.Resolve(func(tool string) bool {
		_, err := r.env.LookPath(tool)
		return err == nil
	})
	if err != nil {
		return nil, settingRefusal(err)
	}
	if res.Kind == forge.None {
		return nil, nil
	}
	if res.Host != "" || res.Kind == forge.GitLab {
		origin, _ := gitx.RemoteURL(ctx, top, "origin")
		if err := res.CheckOrigin(origin); err != nil {
			return nil, settingRefusal(err)
		}
	}
	if res.Kind == forge.GitLab {
		return &gitlab.GitLab{Dir: top, Host: res.Host, Workflows: workflows}, nil
	}
	return &github.GitHub{Dir: top, Host: res.Host, Workflows: workflows}, nil
}

// forgeTool is the command f is read through, for a fix's words: "gh"
// for no forge, which is what a person installs first.
func forgeTool(f forge.Forge) string {
	if f != nil && f.Name() == string(forge.GitLab) {
		return "glab"
	}
	return "gh"
}

// briefForge is the forge a brief of the checkout at top is rendered
// for: the forge: setting's kind alone, GitHub with none. It never
// looks for gh, so a brief's text and hash do not depend on the
// coordinator's PATH (docs/design/forge.md §5); a setting written wrong
// is refused with its fix.
func briefForge(top string) (string, error) {
	var s *forge.Settings
	if cfg, err := client.LoadConfig(top); err == nil {
		s = cfg.Forge
	}
	k, err := s.BriefKind()
	if err != nil {
		return "", settingRefusal(err)
	}
	return string(k), nil
}

// settingRefusal is a forge setting refused, with its fix.
func settingRefusal(err error) error {
	var se *forge.SettingError
	if errors.As(err, &se) {
		return proto.Errf(proto.CodeInvalid, se.Fix, se.Msg)
	}
	return err
}
