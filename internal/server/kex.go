package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"sync"

	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/pqtls"
)

// resolveKeyExchange checks setting's key_exchange: kex, under crypto:
// profile profile, and returns it with its default filled in.
func resolveKeyExchange(setting, kex, profile string) (string, error) {
	p, err := pqtls.Parse(kex, profile)
	if err != nil {
		return "", fmt.Errorf("%s: %w", setting, err)
	}
	return p.KeyExchange, nil
}

// peerKexFix is the fix for err, a request of the server's TLS client
// to a provider under login: key_exchange kex, when its handshake was
// refused for want of a post-quantum hybrid under hybrid, the default
// (pqtls.Refused): the provider's operator, or the opt-out (rule 11).
// It is "" for any other failure.
func peerKexFix(kex string, err error) string {
	if p, perr := pqtls.Parse(kex, ""); perr != nil || !p.IsHybrid() || !pqtls.Refused(err) {
		return ""
	}
	return "have the provider's operator offer X25519MLKEM768 and TLS 1.3, which login: key_exchange: hybrid, the default, requires; or the server's admin sets login: key_exchange: any until a release by " + pqtls.Removal + " removes it (docs/server.md, Key exchange)"
}

// tls is l.TLS, or, when the caller set none, l's policy with no
// warning.
func (l LoginSettings) tls() func(*tls.Config) {
	if l.TLS != nil {
		return l.TLS
	}
	return PeerTLS("login", l.KeyExchange, l.Profile, nil)
}

// PeerTLS is what the server's TLS clients of setting ("login", for the
// sign-in and workload providers, or "events", for the event sink)
// apply to their TLS: the policy of key_exchange kex and crypto: profile
// profile, as resolved, and, under any, a warning on log of each
// classical group a peer negotiated, once for each group however many
// configs it is applied to, so that what a hybrid key_exchange would refuse
// is seen before it is set (docs/design/pqc.md §5.3). The peer is not
// named: its host is the operator's text, and the group and the setting
// say where to look. A nil log warns of nothing.
func PeerTLS(setting, kex, profile string, log *slog.Logger) func(*tls.Config) {
	p, err := pqtls.Parse(kex, profile)
	if err != nil {
		// ResolveSettings refused it already.
		p = pqtls.Default
	}
	var onClassical func(tls.CurveID)
	if log != nil && !p.IsHybrid() {
		// Every config it is applied to (a provider's, again at each
		// reload) shares one memory of the groups warned of, bounded by
		// the groups crypto/tls has.
		var (
			mu     sync.Mutex
			warned = map[tls.CurveID]bool{}
		)
		onClassical = func(id tls.CurveID) {
			mu.Lock()
			first := !warned[id]
			warned[id] = true
			mu.Unlock()
			if !first {
				return
			}
			log.WarnContext(context.Background(), "a peer of the server's TLS client negotiated a classical key exchange, which key_exchange: hybrid, the default, refuses, and which the setting named lets through as any; fix: have the peer's operator offer X25519MLKEM768 and TLS 1.3, then remove key_exchange: any, which a release by 31 March 2027 removes (docs/server.md, Key exchange)",
				"event", logs.TLSPeerClassical, "setting", setting, "group", id.String(), "key_exchange", p.KeyExchange)
		}
	}
	return func(cfg *tls.Config) { p.Client(cfg, onClassical) }
}
