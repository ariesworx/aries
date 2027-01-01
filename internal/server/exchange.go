package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ariesworx/aries/internal/dpop"
	"github.com/ariesworx/aries/internal/jose"
	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/oidc"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/telemetry"
)

// A service principal signs in with the token its platform already
// gives it (docs/design/identity.md §7, transport.md §7, slice N5): a
// CI job asks GitHub Actions for an OIDC token, a cloud workload its
// metadata server, and `aries login --workload` exchanges it at the
// token endpoint, by OAuth 2.0 Token Exchange (RFC 8693), with a DPoP
// proof by a key the job has just made:
//
//	POST /oauth/token
//	DPoP: <proof>
//	grant_type=urn:ietf:params:oauth:grant-type:token-exchange
//	subject_token=<the platform's token>
//	subject_token_type=urn:ietf:params:oauth:token-type:jwt
//
// The server gives the token to the workload provider its issuer names,
// which verifies it (internal/oidc) with the server's audience, bound to
// the proof's key where the platform lets the job choose its audience
// (AUDIENCE/n/THUMBPRINT), and at most workload: fresh old. A token is
// spent once: the server remembers each it exchanged for as long as it
// could still be taken, and refuses one bound to no key (Azure's) that
// was issued before the server started, whose spending a restart would
// have forgotten. The control store then finds the one service
// principal whose trust rules the token's claims satisfy, and grants a
// sign-in of scope ci for the rule's lifetime, DPoP-bound, with no
// refresh token. No secret is stored anywhere.
//
// A workload's sign-in is not announced in the principal's inbox, as a
// person's is: a CI job signs in at every run, and nobody reads a
// service's inbox. The audit stream has each, with the run it was.

// The names of RFC 8693.
//
//nolint:gosec // URNs, not credentials
const (
	grantTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	tokenTypeJWT       = "urn:ietf:params:oauth:token-type:jwt"
	tokenTypeIDToken   = "urn:ietf:params:oauth:token-type:id_token"
	tokenTypeAccess    = "urn:ietf:params:oauth:token-type:access_token"
)

// exchange is the token endpoint's token exchange: a workload's token,
// verified and matched against the trust rules, for a token of scope ci
// bound to the proof's key. The caller has checked the address and read
// the form.
func (a *authServer) exchange(rw http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	now := a.now()
	bad := func(code, why string) {
		a.refused(r, "", "exchange_request")
		oauthError(rw, http.StatusBadRequest, code, proto.Errf(proto.CodeInvalid, proto.FixUpgrade+" aries", why))
	}
	subject := f.Get("subject_token")
	switch stt := f.Get("subject_token_type"); {
	case subject == "" || len(subject) > jose.MaxToken:
		bad("invalid_request", fmt.Sprintf("subject_token, the platform's token of at most %d bytes, is required", jose.MaxToken))
		return
	case stt != tokenTypeJWT && stt != tokenTypeIDToken:
		bad("invalid_request", "subject_token_type must be "+tokenTypeJWT)
		return
	case f.Get("requested_token_type") != "" && f.Get("requested_token_type") != tokenTypeAccess:
		bad("invalid_request", "the server issues an access token alone")
		return
	case f.Get("actor_token") != "":
		bad("invalid_request", "the server takes no actor_token")
		return
	case f.Get("scope") != "" && f.Get("scope") != proto.ScopeCI:
		bad("invalid_scope", "a workload signs in for the scope ci alone")
		return
	}
	resource := a.base()
	for _, k := range []string{"resource", "audience"} {
		if v := f.Get(k); v != "" {
			if !slices.Contains(a.s.cfg.HTTPS.URLs, v) {
				bad("invalid_target", "the "+k+" is not this server")
				return
			}
			resource = v
		}
	}
	proof, err := dpop.Check(r.Header.Get("DPoP"), http.MethodPost, a.at(pathToken), "", now)
	if err != nil {
		e, _ := errors.AsType[*dpop.Error](err)
		a.refused(r, "", "dpop_"+string(e.Reason))
		a.failed(r)
		oauthError(rw, http.StatusBadRequest, "invalid_dpop_proof", proto.Errf(proto.CodeAuth, "run `aries login --workload` again; check this machine's clock", err.Error()))
		return
	}
	if perr := a.legacyProof(r, proof, "run `aries login --workload` again"); perr != nil {
		oauthError(rw, http.StatusBadRequest, "invalid_dpop_proof", perr)
		return
	}
	p, claims, perr := a.verifyWorkload(r.Context(), subject, proof.JKT)
	if perr == nil {
		perr = a.legacyToken(r.Context(), "workload_token", claims.Alg, p.Name())
	}
	if perr != nil {
		name := ""
		if p != nil {
			name = p.Name()
		}
		a.refused(r, name, "workload_"+string(perr.Code))
		status, code := http.StatusBadRequest, "invalid_grant"
		if perr.Code == proto.CodeUnavailable || perr.Code == proto.CodeBusy {
			status, code = http.StatusServiceUnavailable, "temporarily_unavailable"
		} else {
			a.failed(r)
		}
		oauthError(rw, status, code, perr)
		return
	}
	if err := a.proofs.Spend(proof, now); err != nil {
		e, _ := errors.AsType[*dpop.Error](err)
		a.refused(r, p.Name(), "dpop_"+string(e.Reason))
		if e.Reason == dpop.ReasonBusy {
			a.s.cfg.Telemetry.Count(telemetry.LimitRefusals, telemetry.LimitDPoPProofs)
			oauthError(rw, http.StatusServiceUnavailable, "temporarily_unavailable", proto.Errf(proto.CodeBusy, "run `aries login --workload` again in a minute", err.Error()))
			return
		}
		a.failed(r)
		oauthError(rw, http.StatusBadRequest, "invalid_dpop_proof", proto.Errf(proto.CodeAuth, "run `aries login --workload` again", err.Error()))
		return
	}
	key, perr := a.spendWorkload(p, subject, claims, now)
	if perr != nil {
		a.refused(r, p.Name(), "workload_"+string(perr.Code))
		status, code := http.StatusServiceUnavailable, "temporarily_unavailable"
		if perr.Code != proto.CodeBusy {
			status, code = http.StatusBadRequest, "invalid_grant"
			a.failed(r)
		}
		oauthError(rw, status, code, perr)
		return
	}
	if !a.grantWorkload(rw, r, p, claims, proof, resource) {
		// Refused for the server's sake, not the token's: the job may
		// send the same token again.
		a.spent.release(key)
	}
}

// verifyWorkload checks subject, a workload's token presented with a
// proof by the key whose thumbprint is jkt: the provider its issuer
// names, and the provider's verifier. It returns the provider, once
// known, and the token's claims, or a refusal. Nothing is remembered of
// it here.
func (a *authServer) verifyWorkload(ctx context.Context, subject, jkt string) (*oidc.Workload, *oidc.Claims, *proto.Error) {
	again := "run `aries login --workload` again; if it recurs, ask the server's admin to check the provider under workload: providers"
	iss, err := oidc.PeekIssuer(subject)
	if err != nil {
		return nil, nil, proto.Errf(proto.CodeAuth, again, "the platform's token is not a signed JWT: "+err.Error())
	}
	p := a.workloads[iss]
	if p == nil {
		// The issuer is the token's, unverified: it is the requester's own
		// to see, and is cleaned before it is.
		return nil, nil, proto.Errf(proto.CodeForbidden,
			"ask the server's operator to add the platform under workload: providers (docs/server.md, Service principals)",
			fmt.Sprintf("this server signs in no workload of issuer %s", safetext.Line(iss)))
	}
	c, err := p.Verify(ctx, subject, jkt)
	var kexFix string
	if errors.Is(err, oidc.ErrUnavailable) {
		kexFix = peerKexFix(a.workload.KeyExchange, err)
	}
	switch {
	case kexFix != "":
		a.providerKexRefused(ctx, p.Name(), kexFix)
		return p, nil, proto.Errf(proto.CodeUnavailable, kexFix,
			fmt.Sprintf("the server could not check the token of %s: its TLS offers no post-quantum key exchange", p.Name()))
	case errors.Is(err, oidc.ErrUnavailable):
		a.workloadFailed(ctx, p, err)
		return p, nil, proto.Errf(proto.CodeUnavailable, "retry; if it persists, the server's admin checks the provider in `aries admin status`",
			fmt.Sprintf("the server could not check the token of %s", p.Name()))
	case err != nil:
		return p, nil, proto.Errf(proto.CodeAuth, again, fmt.Sprintf("the token of %s did not verify: %s", p.Name(), strings.TrimPrefix(err.Error(), oidc.ErrInvalidToken.Error()+": ")))
	}
	return p, c, nil
}

// spendWorkload spends subject, a token of p's that verified with claims
// c, at now, and returns the key it is remembered by: the hash of its
// header and payload, so that another signature of the same claims is
// the same token. It is remembered for as long as the verifier would
// take it, from an iat as far ahead as the skew allows; and one bound
// to no key is refused unless issued, past any skew, after the server
// started, whose memory a restart lost.
func (a *authServer) spendWorkload(p *oidc.Workload, subject string, c *oidc.Claims, now time.Time) (string, *proto.Error) {
	wl, iat := a.workload, time.Unix(c.Iat, 0)
	if !p.Bound() && !iat.After(a.started.Add(wl.Skew)) {
		return "", proto.Errf(proto.CodeAuth, "ask the platform for a new token and run `aries login --workload` again",
			fmt.Sprintf("the token of %s was issued before the server started, and is bound to no key, so it may have been exchanged already", p.Name()))
	}
	key := hashOf(subject[:strings.LastIndex(subject, ".")])
	from := now
	if iat.After(now) {
		from = iat
	}
	until := from.Add(wl.Fresh + wl.Skew)
	switch a.spent.spend(key, now, until) {
	case errTokenSpent:
		return "", proto.Errf(proto.CodeAuth, "ask the platform for a new token and run `aries login --workload` again",
			fmt.Sprintf("the token of %s was exchanged already", p.Name()))
	case errSpentFull:
		a.s.cfg.Telemetry.Count(telemetry.LimitRefusals, telemetry.LimitWorkloadTokens)
		return "", proto.Errf(proto.CodeBusy, "run `aries login --workload` again in a minute",
			fmt.Sprintf("the server holds the %d workload tokens it remembers as exchanged; the oldest age out within %s",
				a.spent.most, proto.Span(wl.Fresh+2*wl.Skew)))
	}
	return key, nil
}

// grantWorkload has the store match the token's claims to a trust rule
// and record the sign-in, and answers with its token.
//
// It reports false when the refusal was the server's (busy, unavailable),
// not the token's, so that the token may be sent again.
func (a *authServer) grantWorkload(rw http.ResponseWriter, r *http.Request, p *oidc.Workload, c *oidc.Claims, proof dpop.Verified, resource string) bool {
	jkt := proof.JKT
	machine := cmp.Or(r.PostForm.Get("machine"), "unknown")
	if !validActorPart(machine) || len(machine) > 255 {
		machine = "unknown"
	}
	machine = a.s.recordMachine(machine)
	claims := oidc.FlatClaims(c.All)
	launch := map[string]string{}
	for _, k := range p.Launch() {
		if v, ok := claims[k]; ok {
			launch[k] = v
		}
	}
	tok := rand.Text() + rand.Text() // 256 random bits and more, base32
	g, rule, err := a.s.cfg.Control.WorkloadSignIn(r.Context(), store.WorkloadSignIn{Provider: p.Name(), Claims: claims, Launch: launch, Required: p.Required(),
		ClientID: ClientCLI, Scopes: []string{proto.ScopeCI}, JKT: jkt, Resource: resource, Machine: machine,
		MaxLifetime: a.workload.MaxTokenLifetime, TokenHash: hashOf(tok)})
	if err != nil {
		e := a.workloadErr(r.Context(), p, claims, err)
		a.refusedSignIn(r.Context(), p.Name(), e)
		status := http.StatusForbidden
		ours := e.Code == proto.CodeUnavailable || e.Code == proto.CodeBusy
		if ours {
			status = http.StatusServiceUnavailable
		}
		oauthError(rw, status, "access_denied", e)
		return !ours
	}
	a.s.Audit(r.Context())
	a.s.cfg.Logger.InfoContext(r.Context(), "signed in", "event", logs.SignInGranted, "principal", g.Principal, "provider", g.Provider,
		"grant", g.ID, "flow", g.Flow, logs.KeyTrustRule, rule.Name)
	a.legacyAlgOnce(r.Context(), proof.Alg, g.Principal, g.Provider, g.ID)
	a.legacyAlg(r.Context(), "workload_token", c.Alg, g.Principal, g.Provider, g.ID)
	writeJSON(rw, http.StatusOK, map[string]any{
		"access_token": tok, "issued_token_type": tokenTypeAccess, "token_type": "DPoP", "expires_in": int(g.EndsAt.Sub(a.now()).Seconds()),
		"expires_at": g.EndsAt.Format(time.RFC3339), "scope": strings.Join(g.Scopes, " "),
		"principal": g.Principal, "provider": g.Provider, "grant": g.ID, "trust_rule": rule.Name,
	})
	return true
}

// workloadErr words the store's refusal of a workload's sign-in at p, for
// the job: the claims of its own token that a rule would have to pin.
func (a *authServer) workloadErr(ctx context.Context, p *oidc.Workload, claims map[string]string, err error) *proto.Error {
	if te, ok := errors.AsType[*store.TrustError](err); ok {
		switch te.Reason {
		case store.TrustAmbiguous:
			return proto.Errf(proto.CodeForbidden, "ask a server admin to narrow one of them with `aries admin trust set`, so that one principal's rules match", te.Error())
		case store.TrustDisabledPrincipal:
			return disabledErr(te.Principal)
		case store.TrustNotService:
			return proto.Errf(proto.CodeForbidden, "ask a server admin to make it a service, or to remove the rule", te.Error())
		case store.TrustShort:
			// VALUE, never the token's own: the token is the one the rule
			// is short for, and may be anyone's.
			var flags []string
			for _, k := range te.Missing {
				flags = append(flags, "--claim "+k+"=VALUE")
			}
			return proto.Errf(proto.CodeForbidden,
				fmt.Sprintf("ask a server admin to pin it: `aries admin trust set %s %s` with the rule's other claims too, since set replaces them all, VALUE the platform's id (or remove the rule)",
					te.Rules[0], strings.Join(flags, " ")),
				te.Error())
		}
		var pins, flags []string
		for _, k := range p.Required() {
			v := claims[k]
			pins = append(pins, k+"="+v)
			flags = append(flags, "--claim "+k+"="+v)
		}
		return proto.Errf(proto.CodeForbidden,
			fmt.Sprintf("ask a server admin to add a trust rule: `aries admin trust add NAME --principal SERVICE --provider %s %s`", p.Name(), strings.Join(flags, " ")),
			fmt.Sprintf("%s; the token's %s", te.Error(), strings.Join(pins, ", ")))
	}
	if ce, ok := errors.AsType[*store.ControlLimitError](err); ok {
		a.s.cfg.Telemetry.Count(telemetry.LimitRefusals, ce.Limit)
		return proto.Errf(proto.CodeBusy,
			fmt.Sprintf("end each job's sign-in with `aries logout` in a step that always runs, or wait for one to end; or ask the server's operator to raise %s under limits: in ariesd's config", ce.Limit),
			strings.TrimPrefix(ce.Error(), store.ErrInvalid.Error()+": "))
	}
	a.s.cfg.Logger.ErrorContext(ctx, "record a workload's sign-in", "event", logs.RequestFailed, "provider", p.Name(), "err", err)
	return proto.Errf(proto.CodeUnavailable, "retry; if it persists, the server's admin should check the ariesd log", "the server could not record the sign-in")
}

// workloadFailed logs a workload provider that could not be reached or
// read.
func (a *authServer) workloadFailed(ctx context.Context, p *oidc.Workload, err error) {
	a.s.refusals.line(ctx, a.s.cfg.Logger, "provider:"+p.Name(), a.s.now(), slog.LevelWarn, logs.SignInProviderFailed,
		"the provider could not be reached or read", "provider", p.Name(), "err", oneLine(err))
}

// oneLine is err's text for a log line. A verifier's error can carry
// a claim of a token that is the requester's own and not yet verified
// (an issuer, an audience), so the text is escaped to one line, with no
// control or bidirectional character (safetext). The line breaks are
// replaced again by name: safetext has done it, and that form is the one
// CodeQL's go/log-injection query recognizes.
func oneLine(err error) string {
	s := strings.ReplaceAll(safetext.Line(err.Error()), "\n", `\n`)
	return strings.ReplaceAll(s, "\r", `\r`)
}

// The refusals of spentTokens.spend.
var (
	errTokenSpent = errors.New("spent")
	errSpentFull  = errors.New("full")
)

// spentTokens are the workload tokens exchanged, by hash, each until the
// time it could no longer be taken: bounded by most, and forgotten in the
// order they were spent, which is the order their times come, since
// each is the store's time (rule 19) and nearly a fixed window: one
// whose iat runs ahead is kept a little longer, and is forgotten only
// once those before it are, which holds it longer still and never less.
type spentTokens struct {
	most int

	mu    sync.Mutex
	until map[string]time.Time // guarded by mu
	order []string             // guarded by mu: hashes, oldest first, from head
	head  int                  // guarded by mu
}

func newSpentTokens(most int) *spentTokens {
	return &spentTokens{most: most, until: map[string]time.Time{}}
}

// spend remembers hash until until, at now: errTokenSpent when it is
// remembered already, and errSpentFull when most are, none past its
// time.
func (s *spentTokens) spend(hash string, now, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire(now)
	if _, ok := s.until[hash]; ok {
		return errTokenSpent
	}
	if len(s.until) >= s.most {
		return errSpentFull
	}
	s.until[hash] = until
	s.order = append(s.order, hash)
	return nil
}

// release forgets hash, a token whose exchange the server refused for
// its own sake, so that it may be sent again.
func (s *spentTokens) release(hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.until, hash) // its place in order is passed over when reached
}

// prune forgets the tokens past their time at now.
func (s *spentTokens) prune(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire(now)
}

// expire forgets, from the front, the tokens past their time. The caller
// holds mu.
func (s *spentTokens) expire(now time.Time) {
	for s.head < len(s.order) {
		h := s.order[s.head]
		if until, ok := s.until[h]; ok && now.Before(until) {
			break
		}
		delete(s.until, h)
		s.head++
	}
	if s.head > 0 && s.head*2 >= len(s.order) {
		s.order = append(s.order[:0], s.order[s.head:]...)
		s.head = 0
	}
}
