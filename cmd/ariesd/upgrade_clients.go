package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

// A release accepts a range of protocols, and refuses at the handshake
// a client outside it. The running binary does not know the target
// release's range, so `upgrade --check` asks the release itself
// (`ariesd protocols`, run in the staged, verified binary, as `ariesd
// migrations` is), then reads each project's registry for the sessions
// seen lately whose client spoke a protocol outside it.

// defaultClientsSince is the window `upgrade --check` reads the
// registry over when --since is not given: the agent_keep default,
// beyond which the registry keeps only each principal's latest session.
const defaultClientsSince = store.MaxAgentWindow

// clientsShown caps the lines of one project's report: the rest are
// counted.
const clientsShown = 20

// protoRange is the protocols a release accepts, lo to hi.
type protoRange struct{ lo, hi int }

// protocolsCmd runs `ariesd protocols`: one line, "protocols MIN MAX",
// the protocols this binary's server accepts. An older ariesd runs it
// in a release it is about to install.
func protocolsCmd(env adminEnv, args []string) error {
	if len(args) > 0 {
		return usageError("protocols takes no arguments")
	}
	_, _ = fmt.Fprintf(env.stdout, "protocols %d %d\n", proto.ProtoMin, proto.ProtoMax)
	return nil
}

// parseProtocols reads what `ariesd protocols` printed: exactly one
// line. A later release may print more after it only by a new command.
func parseProtocols(out []byte) (protoRange, error) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	var r protoRange
	lines := 0
	for sc.Scan() {
		if lines++; lines > 1 {
			return protoRange{}, fmt.Errorf("unexpected line %q", sc.Text())
		}
		f := strings.Fields(sc.Text())
		if len(f) != 3 || f[0] != "protocols" {
			return protoRange{}, fmt.Errorf("unexpected line %q", sc.Text())
		}
		lo, err1 := strconv.Atoi(f[1])
		hi, err2 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil || lo < 1 || hi < lo {
			return protoRange{}, fmt.Errorf("unexpected line %q", sc.Text())
		}
		r = protoRange{lo, hi}
	}
	if lines == 0 {
		return protoRange{}, errors.New("it printed nothing")
	}
	return r, nil
}

// runProtocols runs `<path> protocols`, path being the release's staged,
// verified binary. A release older than the command fails it.
func runProtocols(ctx context.Context, path string) (protoRange, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, path, "protocols") //nolint:gosec // path is the verified binary just staged
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return protoRange{}, fmt.Errorf("%w: %s", err, strings.TrimSpace(errOut.String()))
	}
	return parseProtocols(out.Bytes())
}

// clientsAt is what one project's registry holds of the sessions a
// release would refuse.
type clientsAt struct {
	// label names the project for people: "project NAME".
	label  string
	report store.ClientReport
}

// readClients reads, in each project's schema the restarted daemon
// would serve, the sessions seen within window whose protocol r
// excludes. Like readSchemas it changes nothing, beside the running
// daemon.
func readClients(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string, r protoRange, window time.Duration) ([]clientsAt, error) {
	var out []clientsAt
	err := eachSchema(ctx, env, fl, cfgPath, func(db *store.DB, label, schema string, control bool) error {
		if control {
			return nil
		}
		rep, err := db.ClientsOutside(ctx, schema, r.lo, r.hi, window, clientsShown)
		if err != nil {
			return err
		}
		out = append(out, clientsAt{label: label, report: rep})
		return nil
	})
	return out, err
}

// checkClients writes `upgrade --check`'s clients lines for the release
// tag staged at path.
func checkClients(ctx context.Context, w io.Writer, env adminEnv, d upgradeDeps, fl server.Settings, cfgPath, path, tag string, window time.Duration) {
	r, err := d.protocols(ctx, path)
	if err != nil {
		_, _ = fmt.Fprintf(w, "clients: not checked: %s cannot say which protocols it accepts (%v)\n", tag, err)
		return
	}
	projects, err := d.clients(ctx, env, fl, cfgPath, r, window)
	if err != nil {
		_, _ = fmt.Fprintf(w, "clients: not checked: %v\n", err)
		return
	}
	printClients(w, tag, r, window, projects)
}

// printClients writes the clients lines: one that says what the release
// accepts and whether it refuses any client seen, then, by project, a
// line for each principal's sessions of one client it refuses, the
// count of those past the cap, and the sessions whose protocol is not
// known.
func printClients(w io.Writer, tag string, r protoRange, window time.Duration, projects []clientsAt) {
	since := proto.Span(window)
	refused := false
	for _, p := range projects {
		refused = refused || len(p.report.Outside) > 0 || p.report.More > 0
	}
	if !refused {
		_, _ = fmt.Fprintf(w, "clients: %s accepts protocols %d to %d, and would refuse none of the clients seen in the last %s\n",
			tag, r.lo, r.hi, since)
	} else {
		_, _ = fmt.Fprintf(w, "clients: %s accepts protocols %d to %d, and would refuse these clients seen in the last %s; upgrade them (aries upgrade):\n",
			tag, r.lo, r.hi, since)
	}
	for _, p := range projects {
		for _, c := range p.report.Outside {
			v := "aries " + c.Version
			if c.Version == "" {
				v = "aries of unknown version"
			}
			_, _ = fmt.Fprintf(w, "  %s: %s, %s (protocol %d), %s, last seen %s\n",
				p.label, c.Principal, v, c.Proto, plural(c.Sessions, "session"), c.LastSeen.UTC().Format("2006-01-02 15:04 UTC"))
		}
		if p.report.More > 0 {
			_, _ = fmt.Fprintf(w, "  %s: %d more principals or versions\n", p.label, p.report.More)
		}
		if p.report.Unknown > 0 {
			_, _ = fmt.Fprintf(w, "  %s: %s of unknown protocol, seen before ariesd recorded it\n", p.label, plural(p.report.Unknown, "session"))
		}
	}
}

// plural is n and word, with an s unless n is 1.
func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}
