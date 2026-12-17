package server

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/oidc"
)

// ReloadLogin reads the files of the login: providers again
// (oidc.Provider.Reload), as ariesd does at a SIGHUP, so that an
// operator can replace a client secret, a CA or a key set file without a
// restart, which would drop every connection. Each provider logs what
// came of it; one whose files do not all read keeps the ones it had. It
// returns how many providers there are, and how many kept their files.
func (s *Server) ReloadLogin(ctx context.Context) (providers, failed int) {
	if s.auth == nil {
		return 0, 0
	}
	ps := make([]*oidc.Provider, 0, len(s.auth.names))
	for _, name := range s.auth.names {
		ps = append(ps, s.auth.providers[name])
	}
	return len(ps), reloadProviders(ctx, s.cfg.Logger, ps, appArmorProfile())
}

// reloadProviders reloads ps, in order, under the AppArmor profile
// profile, or none when it is "", logging a line for each, and returns
// how many kept the files they had.
func reloadProviders(ctx context.Context, log *slog.Logger, ps []*oidc.Provider, profile string) int {
	failed := 0
	for _, p := range ps {
		err := p.Reload()
		if err == nil {
			log.InfoContext(ctx, "a login provider's files were read again", "event", logs.SignInProviderReloaded, "provider", p.Name())
			continue
		}
		failed++
		fix := providerFileFix(err, profile)
		if fix == "" {
			fix = "; fix: correct the file named, then `systemctl reload ariesd` (docs/server.md, Sign-in)"
		}
		log.ErrorContext(ctx, "a login provider's files could not be read again; it keeps the ones it had", "event", logs.SignInProviderReloadFailed,
			"provider", p.Name(), "err", fmt.Errorf("%w%s", err, fix))
	}
	return failed
}
