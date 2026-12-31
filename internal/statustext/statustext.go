// Package statustext prints the daemon's status report
// (proto.StatusResult) as text: what `aries admin status` shows an admin
// over SSH and `ariesd status` shows the operator on the server, so
// the two cannot drift apart. Everything from the server goes through
// safetext, so a name cannot start a line of its own.
package statustext

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext"
)

// esc makes a string from the server safe to print on one line.
func esc(s string) string { return safetext.Line(s) }

// when prints a time to the minute, in UTC.
func when(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// Print renders a status report on w: the server's lines, when the
// caller was shown them, then a row for each project. A figure the
// server left out, as it does for a project whose store is closed, is a
// dash. Sessions the server could not read are "unknown", with a line
// below the rows that says why.
func Print(w io.Writer, res proto.StatusResult) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	if s := res.Server; s != nil {
		p("ariesd %s, up %s\n", esc(s.Version), uptime(s.UptimeSeconds))
		p("stores %d of %d, connections %d of %d\n", s.OpenStores, s.OpenStoresMax, s.Conns, s.ConnsMax)
		if tr := s.Transports; tr != nil {
			p("%s", transportsLine(*tr))
		}
		if k := s.KeysFile; k != nil {
			p("keys file %s: %s\n", esc(k.Path), keysFile(*k))
			if k.HeldBack > 0 {
				p("keys held back from it: %d, which the server's authorized_keys file gives to another principal; sshd takes that file's line for them, and ariesd's log names each\n", k.HeldBack)
			}
		}
		if c := s.Clock; c != nil {
			p("%s", clockLines(*c))
		}
		if tr := s.Traces; tr != nil {
			p("%s", tracesLine(*tr))
		}
		if ev := s.Events; ev != nil {
			p("%s", eventsLine(*ev))
		}
		p("ariesd's memory %d MiB in use, %d MiB from the system; %d goroutines\n", mib(s.HeapBytes), mib(s.SysBytes), s.Goroutines)
		if pg := s.Postgres; pg != nil {
			p("%s", postgresLines(*pg))
		}
		ids := ""
		if len(s.Identities) > 0 {
			ids = "; identities: " + byState(s.Identities)
		}
		if si := s.SignIn; si != nil {
			p("%s", signInLines(*si))
		}
		p("projects: %s; principals: %s%s\n", byState(s.Projects), byState(s.Principals), ids)
		if len(s.KeyTypes) > 0 {
			p("%s", keyTypesLines(s.KeyTypes, s.LegacySigning))
		}
		if s.LegacySigning == proto.LegacySigningAllowed {
			p("crypto: legacy_signing: allow: Ed25519 and P-256 signatures are taken (SSH keys, DPoP proofs and providers' tokens signed ES256, ACME) until a release by %s removes the setting; move off them, then remove it (docs/server.md, Moving off Ed25519 and P-256)\n",
				proto.LegacySigningRemoval)
		}
		p("\n")
	}
	if len(res.Projects) == 0 {
		p("no projects\n")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	// A schema's size shows when the server sent one.
	sizes := slices.ContainsFunc(res.Projects, func(pr proto.ProjectStatus) bool { return pr.SchemaBytes != nil })
	head := "PROJECT\tSTATE\tSTORE"
	if sizes {
		head += "\tSIZE"
	}
	_, _ = fmt.Fprintln(tw, head+"\tCONNS\tBY HAND\tSESSIONS\tWRITES/MIN\tP50\tP99\tLAST USED")
	byFile := false
	// Why sessions are unknown, in the order met, and for how many
	// projects each.
	var causes []string
	unknown := map[string]int64{}
	for _, pr := range res.Projects {
		store, file, sessions, writes, p50, p99, used := "closed", "-", "-", "-", "-", "-", "-"
		if pr.Open {
			store, file = "open", strconv.Itoa(pr.FileConns)
		}
		byFile = byFile || pr.FileConns > 0
		switch {
		case pr.Sessions != nil:
			sessions = strconv.Itoa(*pr.Sessions)
		case pr.SessionsUnknown != "":
			sessions = "unknown"
			if unknown[pr.SessionsUnknown] == 0 {
				causes = append(causes, pr.SessionsUnknown)
			}
			unknown[pr.SessionsUnknown]++
		}
		if ws := pr.Writes; ws != nil {
			writes = strconv.Itoa(ws.LastMinute)
			if ws.Samples > 0 {
				p50, p99 = latency(ws.P50Micros), latency(ws.P99Micros)
			}
		}
		if pr.LastUsed != nil {
			used = when(*pr.LastUsed)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s", esc(pr.Name), esc(pr.State), store)
		if sizes {
			sz := "-"
			if pr.SchemaBytes != nil {
				sz = size(*pr.SchemaBytes)
			}
			_, _ = fmt.Fprintf(tw, "\t%s", sz)
		}
		_, _ = fmt.Fprintf(tw, "\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", pr.Conns, file, sessions, writes, p50, p99, used)
	}
	_ = tw.Flush()
	if res.More > 0 {
		p("and %d more; list them with --after %s\n", res.More, esc(res.Projects[len(res.Projects)-1].Name))
	}
	for _, cause := range causes {
		p("sessions: unknown for %s (%s); the rest is what ariesd holds in memory. Check Postgres on the server (docs/server.md, Troubleshooting)\n", plural(unknown[cause], "project"), esc(cause))
	}
	if byFile {
		p("BY HAND: connections sshd let in by the server's hand-maintained authorized_keys file, not by a key from the store; `aries admin key remove` does not close them\n")
	}
}

// transportsLine says which transports the server serves: HTTPS with
// its address, URLs, TLS mode and the certificate's end when known, and
// SSH on or off, each with its connections; then, after the rest, the
// HTTPS listener's TLS handshakes and how many were classical, the
// clients a hybrid-only listener would refuse (docs/design/pqc.md §5.2).
func transportsLine(tr proto.Transports) string {
	out := "transports: https off"
	var handshakes string
	if h := tr.HTTPS; h != nil {
		urls := make([]string, len(h.URLs))
		for i, u := range h.URLs {
			urls[i] = esc(u)
		}
		how := esc(h.Mode)
		if h.CertNotAfter != nil {
			how += ", certificate ends " + h.CertNotAfter.UTC().Format(time.DateOnly)
		}
		out = fmt.Sprintf("transports: https on %s for %s (%s), %s", esc(h.Addr), strings.Join(urls, ", "), how, plural(int64(h.Conns), "connection"))
		// With TLS at ariesd the tail is always there, none yet included,
		// so the line's shape does not change; behind a proxy, which ends
		// TLS, ariesd counts none and says nothing.
		if h.Mode != "proxy" {
			handshakes = fmt.Sprintf("; %s, %d classical", plural(h.TLSHandshakes, "TLS handshake"), h.TLSClassical)
			if h.TLSClassical > 0 {
				handshakes += fmt.Sprintf(" (%.1f%%)", 100*float64(h.TLSClassical)/float64(h.TLSHandshakes))
			}
			// The listener's key_exchange (pqc.md §5.3), from a server
			// that sends it: under any, the classical handshakes above
			// are the clients hybrid would refuse.
			if h.KeyExchange != "" {
				handshakes += ", key_exchange " + esc(h.KeyExchange)
			}
		}
	}
	if !tr.SSH.On {
		return out + "; ssh off" + handshakes + "\n"
	}
	ssh := "; ssh on, " + plural(int64(tr.SSH.Conns), "connection")
	if tr.Profile != "" {
		// SSH has no ML-KEM-1024 exchange (pqc.md §5.0, PQ-0b).
		ssh += ", which cannot meet crypto profile " + esc(tr.Profile)
	}
	return out + ssh + handshakes + "\n"
}

// keysFile says what the server last did with the file of keys it
// writes for sshd: how many keys it holds and when it was written, or
// that the latest write failed and sshd may be reading an older list.
func keysFile(k proto.KeysFile) string {
	keys := fmt.Sprintf("%d keys", k.Keys)
	if k.Keys == 1 {
		keys = "1 key"
	}
	switch {
	case k.Failed && k.WrittenAt != nil:
		return fmt.Sprintf("THE LAST WRITE FAILED, so sshd may be reading an older list (%s, written %s); see ariesd's log", keys, when(*k.WrittenAt))
	case k.Failed:
		return "THE LAST WRITE FAILED, so sshd may be reading an older list; see ariesd's log"
	case k.WrittenAt == nil:
		return keys
	}
	return fmt.Sprintf("%s, written %s", keys, when(*k.WrittenAt))
}

// mib is n bytes in mebibytes, to the nearest one.
func mib(n uint64) uint64 { return (n + 1<<19) >> 20 }

// size prints n bytes as kibibytes below a mebibyte, and as mebibytes or
// gibibytes to a tenth from there.
func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KiB", (n+1<<9)>>10)
}

// postgresLines says what Postgres says of itself, and what ariesd's
// pool of connections to it holds, or why Postgres could not be read.
func postgresLines(pg proto.PostgresStatus) string {
	pool := fmt.Sprintf("ariesd's pool %d in use of %d held, at most %d, waited for %s", pg.PoolInUse, pg.PoolConns, pg.PoolMax, plural(pg.PoolWaits, "time"))
	if pg.Unknown != "" {
		return fmt.Sprintf("postgres: unknown (%s); %s. Check Postgres on the server (docs/server.md, Troubleshooting)\n", esc(pg.Unknown), pool)
	}
	link := ""
	switch pg.Link {
	case "unix":
		link = ", over a unix socket"
	case "tcp":
		link = ", over TCP without TLS"
	case "tls":
		link = ", over TLS (" + esc(pg.TLSGroup) + ")"
	}
	return fmt.Sprintf("postgres %s%s: connections %d of %d, %d in this database; %s\n", esc(pg.Version), link, pg.Conns, pg.ConnsMax, pg.DatabaseConns, pool) +
		fmt.Sprintf("postgres's database %s; since its statistics were reset, %d commits, %s, %s, %s, %s in temporary files\n",
			size(pg.DatabaseBytes), pg.Commits, plural(pg.Rollbacks, "rollback"), plural(pg.Deadlocks, "deadlock"), plural(pg.Conflicts, "conflict"), size(pg.TempBytes))
}

// latency prints a latency given in microseconds: to a tenth of a
// millisecond below a second, and to a hundredth of a second from there.
func latency(micros int64) string {
	d := time.Duration(micros) * time.Microsecond
	switch {
	case d >= time.Second:
		return d.Round(10 * time.Millisecond).String()
	case d >= time.Millisecond:
		return d.Round(100 * time.Microsecond).String()
	}
	return d.String()
}

// uptime prints a number of seconds in its two largest units, such as
// "3d 4h"; a unit that is zero is left out.
func uptime(secs int64) string {
	if secs <= 0 {
		return "0s"
	}
	units := []struct {
		name string
		secs int64
	}{{"d", 86400}, {"h", 3600}, {"m", 60}, {"s", 1}}
	var parts []string
	for i, u := range units {
		n := secs / u.secs
		if n == 0 {
			continue
		}
		parts = append(parts, strconv.FormatInt(n, 10)+u.name)
		if i+1 < len(units) {
			if rest := secs % u.secs / units[i+1].secs; rest > 0 {
				parts = append(parts, strconv.FormatInt(rest, 10)+units[i+1].name)
			}
		}
		break
	}
	return strings.Join(parts, " ")
}

// byState prints counts by state, such as "2 active, 1 archived", in
// the order of the states' names.
func byState(counts map[string]int) string {
	if len(counts) == 0 {
		return "none"
	}
	var parts []string
	for _, state := range slices.Sorted(maps.Keys(counts)) {
		parts = append(parts, fmt.Sprintf("%d %s", counts[state], esc(state)))
	}
	return strings.Join(parts, ", ")
}

// The key types refused (docs/design/pqc.md §5.4): Ed25519 and P-256
// unless crypto: legacy_signing: allow is set (P3 R2), and security
// keys after 31 December 2027.
var (
	legacyTypes  = []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256}
	securityKeys = []string{ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256}
)

// keyTypesLines counts the store's keys by type, and says how many are
// of a type refused, or to be refused, and when, by legacy, the
// server's ServerStatus.LegacySigning: empty from a server from before
// P3 R2, which took them and said the next release refuses them.
func keyTypesLines(types map[string]int, legacy string) string {
	out := "keys by type: " + byState(types) + "\n"
	sum := func(of []string) int {
		n := 0
		for _, t := range of {
			n += types[t]
		}
		return n
	}
	if n := sum(legacyTypes); n > 0 {
		switch legacy {
		case proto.LegacySigningRefused:
			out += fmt.Sprintf("keys refused: %d Ed25519 or P-256, left out of the keys file and the key proof; have their holders add a P-384 key (docs/server.md, Moving off Ed25519 and P-256)\n", n)
		case proto.LegacySigningAllowed:
			out += fmt.Sprintf("keys taken only under crypto: legacy_signing: allow: %d Ed25519 or P-256; have their holders add a P-384 key before a release by %s removes the setting (docs/server.md, Moving off Ed25519 and P-256)\n",
				n, proto.LegacySigningRemoval)
		default:
			out += fmt.Sprintf("keys refused by default from the next release: %d Ed25519 or P-256; have their holders add a P-384 key (docs/server.md, Moving off Ed25519 and P-256)\n", n)
		}
	}
	if n := sum(securityKeys); n > 0 {
		out += fmt.Sprintf("security keys, refused from %s: %d\n", proto.SecurityKeysEnd.Format(time.DateOnly), n)
	}
	return out
}

// clockLines says what the server has seen of its clock, and nothing
// when it has seen no step and is not behind its history.
// tracesLine says how people appear in the server's traces: loudly when
// they are left out because the stand-in key is unavailable, which
// nobody chose.
func tracesLine(tr proto.TracesStatus) string {
	switch tr.People {
	case "pseudonym":
		return "traces: people are named by stand-ins (telemetry: principals: pseudonym)\n"
	case "name":
		return "traces: people are named by name (telemetry: principals: name)\n"
	case "omit":
		return "traces: nothing says who (telemetry: principals: omit)\n"
	case "unavailable":
		state := "is unavailable"
		if tr.Damaged {
			state = "CANNOT BE TRUSTED"
		}
		return fmt.Sprintf("TRACES SAY NOTHING ABOUT WHO: the key for stand-ins, %s, %s: %s. ariesd's log has the fix (`telemetry: spans say nothing about who`), and ariesd looks again every half minute\n",
			esc(tr.KeyFile), state, esc(tr.Cause))
	}
	return "traces: " + esc(tr.People) + "\n"
}

// eventsLine says where the event sink sends, what waits in its queue,
// and what it sent and dropped since the daemon started; ariesd's log
// says why it dropped any (events.dropped).
func eventsLine(ev proto.EventsStatus) string {
	return fmt.Sprintf("events: to %s, %d queued, %d sent, %d dropped since start\n", esc(ev.Host), ev.Queued, ev.Sent, ev.Dropped)
}

func clockLines(c proto.ClockStatus) string {
	var b strings.Builder
	if n := c.StepsForward + c.StepsBackward; n > 0 {
		last := ""
		if c.LastStepAt != nil {
			dir, by := "forward", c.LastStepSeconds
			if by < 0 {
				dir, by = "back", -by
			}
			last = fmt.Sprintf(", the last %s by %s at %s", dir, time.Duration(by*float64(time.Second)).Round(time.Second), when(*c.LastStepAt))
		}
		times := "times"
		if n == 1 {
			times = "time"
		}
		fmt.Fprintf(&b, "clock: set %d %s since ariesd started (%d forward, %d back)%s; see ariesd's log for `clock stepped`\n",
			n, times, c.StepsForward, c.StepsBackward, last)
	}
	if h := c.Behind; h != nil {
		restart := ""
		if h.RefusesStart {
			restart = " ARIESD WILL NOT START AGAIN until the clock is corrected (clock_behind: stop)."
		}
		fmt.Fprintf(&b, "CLOCK BEHIND HISTORY: the server's clock is %s behind the latest event of %s (%s), since %s. ariesd's time runs on from there at half speed until the clock has caught up.%s On the server, check `timedatectl`\n",
			(time.Duration(h.Seconds) * time.Second).String(), esc(h.Log), when(h.History), when(h.Since), restart)
	}
	return b.String()
}

// plural prints n and noun, with an s unless n is 1.
func plural(n int64, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.FormatInt(n, 10) + " " + noun + "s"
}

// signInLines are the server's sign-in: how many are live, and a line
// for each provider and each workload provider, with where its keys
// come from.
func signInLines(s proto.SignInStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "sign-in: %d live\n", s.Live)
	for _, pr := range s.Providers {
		providerLine(&b, "provider", pr)
	}
	for _, pr := range s.Workloads {
		providerLine(&b, "workload", pr)
	}
	return b.String()
}

// providerLine writes pr's line, under what, and a failure's line when
// the last read of its endpoints or keys failed.
func providerLine(b *strings.Builder, what string, pr proto.ProviderStatus) {
	keys := "keys fetched from the provider"
	if pr.Keys == "file" {
		keys = "keys from a file, nothing fetched"
	}
	switch n := len(pr.KeyIDs); {
	case pr.KeysReadAt == nil:
		keys += ", not read yet"
	case n == 1:
		keys += fmt.Sprintf(", 1 key, read %s", when(*pr.KeysReadAt))
	default:
		keys += fmt.Sprintf(", %d keys, read %s", n, when(*pr.KeysReadAt))
	}
	endpoints := "endpoints written out"
	if pr.Discovery != "static" {
		endpoints = "endpoints discovered"
		if !pr.Discovered {
			endpoints = "endpoints not discovered yet"
		}
	}
	fmt.Fprintf(b, "  %s %s (%s) %s: %s; %s\n", what, esc(pr.Name), esc(pr.Kind), esc(pr.Issuer), endpoints, keys)
	if pr.Error != "" {
		fmt.Fprintf(b, "    failed: %s\n", esc(pr.Error))
	}
}
