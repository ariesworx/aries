package cli

import (
	"context"
	"errors"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/forge/github"
	"github.com/ariesworx/aries/internal/gitx"
	"github.com/ariesworx/aries/internal/proto"
)

// openForge is the forge of the repository at top, as its .aries.yaml's
// forge: setting names it (docs/design/forge.md): nil for kind none, or
// for no setting with no gh on PATH. A setting written wrong is refused
// with its fix, and so is a url other than the kind's own that is not
// the host of the checkout's origin. It is the one place a command
// chooses its forge.
func (r *runner) openForge(ctx context.Context, top string) (*github.GitHub, error) {
	var s *forge.Settings
	if cfg, err := client.LoadConfig(top); err == nil {
		s = cfg.Forge
	}
	_, lerr := r.env.LookPath("gh")
	res, err := s.Resolve(lerr == nil)
	if err != nil {
		return nil, settingRefusal(err)
	}
	if res.Kind == forge.None {
		return nil, nil
	}
	if res.Host != "" {
		origin, _ := gitx.RemoteURL(ctx, top, "origin")
		if err := res.CheckOrigin(origin); err != nil {
			return nil, settingRefusal(err)
		}
	}
	return &github.GitHub{Dir: top, Host: res.Host}, nil
}

// settingRefusal is a forge setting refused, with its fix.
func settingRefusal(err error) error {
	var se *forge.SettingError
	if errors.As(err, &se) {
		return proto.Errf(proto.CodeInvalid, se.Fix, se.Msg)
	}
	return err
}
