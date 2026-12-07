package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/client"
)

// whoami is what `aries whoami` reports: who the server takes this
// connection for, and which sign-in or key let it in.
type whoami struct {
	// Principal is the name the server has for the key that signed in.
	Principal string `json:"principal"`
	// Project is the project's UUID, from .aries.yaml.
	Project string       `json:"project"`
	Server  whoamiServer `json:"server"`
	Session string       `json:"session"`
	// SignIn is the sign-in the connection presented, never its token;
	// nil when a key let it in.
	SignIn *whoamiSignIn `json:"signin,omitempty"`
	// Key is the key that signed in: a fingerprint, never the key.
	Key client.KeyInfo `json:"key"`
	// Skipped names each default identity file that was found and could
	// not be used, with the reason.
	Skipped []string `json:"skipped,omitempty"`
}

// whoamiSignIn is a sign-in as whoami shows it.
type whoamiSignIn struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"`
	TrustRule string    `json:"trust_rule,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	Scopes    []string  `json:"scopes"`
}

// whoamiServer is the server as the config names it, and the transport
// that reached it: https, by URL, or ssh. Its pinned host keys are as
// the config has them: host_key when one is pinned, else host_keys.
type whoamiServer struct {
	Transport string   `json:"transport"`
	URL       string   `json:"url,omitempty"`
	Host      string   `json:"host"`
	Port      int      `json:"port"`
	User      string   `json:"user"`
	HostKey   string   `json:"host_key,omitempty"`
	HostKeys  []string `json:"host_keys,omitempty"`
}

// cmdWhoami connects and says who the server answered for. The server
// takes the first key it knows among those offered, so this is how a
// person, or an agent, checks which principal its commands act as
// (design §14, decision 35). It needs no operation of its own: the
// welcome names the principal.
func cmdWhoami(ctx context.Context, r *runner, args []string) error {
	const usage = "whoami"
	fs := r.newFlags("whoami")
	pos, err := parse(fs, args, usage)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef(usage, "whoami takes no arguments")
	}
	cfg, err := client.LoadConfig(r.dir)
	if err != nil {
		return err
	}
	c, err := r.connect(ctx)
	if err != nil {
		return err
	}
	via, err := cfg.Transport(r.env.Getenv)
	if err != nil {
		return err
	}
	out := whoami{Principal: c.Principal(), Project: cfg.Project, Session: c.Session(), Key: c.Key(), Skipped: c.SkippedKeys(),
		Server: whoamiServer{Transport: via, URL: cfg.Server.URL, Host: cfg.Server.Host, Port: cfg.Server.Port, User: cfg.Server.User}}
	if s := c.SignIn(); s != nil {
		out.SignIn = &whoamiSignIn{ID: s.Grant, Provider: s.Provider, TrustRule: s.TrustRule, ExpiresAt: s.ExpiresAt, Scopes: s.Scopes}
	}
	if cfg.Server.Host != "" {
		if pinned := cfg.Pinned(); len(pinned) == 1 {
			out.Server.HostKey = pinned[0]
		} else {
			out.Server.HostKeys = pinned
		}
	}
	if r.json {
		r.emit(out)
		return nil
	}
	printWhoami(r.env.Stdout, out)
	return nil
}

func printWhoami(w io.Writer, me whoami) {
	p := func(label, format string, a ...any) {
		_, _ = fmt.Fprintf(w, "%-10s "+format+"\n", append([]any{label}, a...)...)
	}
	who := me.Principal
	if who == "" {
		who = "unknown (the server is older than this aries and does not say)"
	}
	p("principal", "%s", esc(who))
	p("project", "%s", esc(me.Project))
	if me.Server.Transport == client.TransportHTTPS {
		p("server", "%s, over HTTPS", esc(me.Server.URL))
	} else {
		keys := "host key " + esc(me.Server.HostKey)
		if n := len(me.Server.HostKeys); n > 0 {
			keys = "host keys " + esc(strings.Join(me.Server.HostKeys[:n-1], ", ")) + " and " + esc(me.Server.HostKeys[n-1])
		}
		p("server", "%s@%s:%d, %s", esc(me.Server.User), esc(me.Server.Host), me.Server.Port, keys)
	}
	p("session", "%s", esc(me.Session))
	if s := me.SignIn; s != nil {
		by := ""
		if s.TrustRule != "" {
			by = "by trust rule " + esc(s.TrustRule) + " "
		}
		p("signed in", "%sat %s, until %s (sign-in %s, scopes %s); `aries logout` ends it", by, esc(s.Provider), when(s.ExpiresAt), esc(s.ID),
			esc(strings.Join(s.Scopes, " ")))
		return
	}
	// How the key was chosen: named, and so the only one offered, or
	// found, among the default identities and ssh-agent's keys.
	chosen := ", which " + esc(me.Key.By) + " names"
	if me.Key.By == "default identity" {
		chosen = ", a default identity"
	}
	switch {
	case me.Key.Fingerprint == "":
		p("key", "unknown")
	case me.Key.By == client.EnvPrivateKey:
		// Nothing of the key but its fingerprint (docs/design/setup.md §5).
		p("key", "from %s (%s)", client.EnvPrivateKey, esc(me.Key.Fingerprint))
	case me.Key.Source == "file":
		p("key", "%s, from the file %s%s", esc(me.Key.Fingerprint), esc(me.Key.Path), chosen)
	case me.Key.Path != "":
		p("key", "%s, signed by ssh-agent for %s%s", esc(me.Key.Fingerprint), esc(me.Key.Path), chosen)
	default:
		p("key", "%s, from ssh-agent; no key is configured, so aries offered your default identities and then ssh-agent's keys", esc(me.Key.Fingerprint))
	}
	for _, s := range me.Skipped {
		p("skipped", "%s", esc(s))
	}
}
