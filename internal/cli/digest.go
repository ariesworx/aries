package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/ariesworx/aries/internal/proto"
)

func cmdDigest(ctx context.Context, r *runner, args []string) error {
	const usage = "digest [--since 24h|7d|DATE|TIME] [--by PRINCIPAL] [--label L]..."
	fs := r.newFlags("digest")
	var in proto.DigestArgs
	fs.StringVar(&in.Since, "since", "", "window start: a duration back from now (24h, 7d), a date or an RFC 3339 time")
	fs.StringVar(&in.By, "by", "", "only what this principal did, and the issues assigned to them ("+byFilterNote+")")
	var labels listFlag
	fs.Var(&labels, "label", "only issues with this label; repeat or separate with commas for all of them")
	pos, err := parse(fs, args, usage)
	if err != nil {
		return err
	}
	in.Labels = labels
	if len(pos) > 0 {
		return usagef(usage, "digest takes no arguments")
	}
	var out proto.DigestResult
	r.cacheable = true // with the server away, this machine's copy (design §18.6)
	if err := r.call(ctx, proto.OpDigest, in, &out); err != nil {
		return err
	}
	if r.json {
		r.emit(out)
		return nil
	}
	printDigest(r.env.Stdout, out)
	return nil
}

// digestNoteLen is how many runes of a handoff note the terminal shows.
const digestNoteLen = 60

// printDigest renders a digest: a header line, then each section that has
// anything, with its total and one line per issue listed.
func printDigest(w io.Writer, d proto.DigestResult) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	p("since %s (%s): %d events", when(d.Since), proto.Span(d.Until.Sub(d.Since)), d.Totals.Events)
	if d.Truncated {
		p(", some totals partial")
	}
	p("\n")
	printDigestUsage(w, d.Usage)
	ago := func(it proto.DigestItem) string {
		return "\t" + esc(it.By) + "\t" + proto.Span(d.Until.Sub(it.At)) + " ago"
	}
	t := d.Totals
	for _, sec := range []struct {
		name  string
		total int
		items []proto.DigestItem
		extra func(proto.DigestItem) string
	}{
		{"closed", t.Closed, d.Closed, ago},
		{"started", t.Started, d.Started, ago},
		{"in progress", t.InProgress, d.InProgress, func(it proto.DigestItem) string {
			return "\t" + esc(it.By) + "\tfor " + proto.Span(d.Until.Sub(it.At))
		}},
		{"stalled", t.Stalled, d.Stalled, func(it proto.DigestItem) string {
			return "\t" + esc(it.By) + "\tidle " + proto.Span(d.Until.Sub(it.At))
		}},
		{"blocked", t.Blocked, d.Blocked, func(it proto.DigestItem) string {
			return "\tby " + strings.Join(escAll(it.BlockedBy), ", ")
		}},
		{"handed off", t.HandedOff, d.HandedOff, func(it proto.DigestItem) string {
			note := strings.Join(strings.Fields(it.Note), " ")
			if len([]rune(note)) > digestNoteLen {
				note = string([]rune(note)[:digestNoteLen]) + "…"
			}
			return ago(it) + "\t" + esc(note)
		}},
		{"created", t.Created, d.Created, ago},
		{"discovered", t.Discovered, d.Discovered, func(it proto.DigestItem) string {
			return ago(it) + "\tfrom " + esc(it.From)
		}},
		// Open past the server's conflict_age, whenever they were parked:
		// `aries conflicts` shows them.
		{"old conflicts", t.Conflicts, d.Conflicts, func(it proto.DigestItem) string {
			return "\t" + esc(it.By) + "\tparked " + proto.Span(d.Until.Sub(it.At)) + " ago\t" + esc(it.Note)
		}},
		// Dates, read at the server's time: what became ready in the
		// window because its defer_until passed, what is due within the
		// server's due_soon, and what is past its due date.
		{"ready since its date", t.Ready, d.Ready, func(it proto.DigestItem) string {
			return "\t" + esc(it.By) + "\tfrom " + when(it.At)
		}},
		{"due soon", t.DueSoon, d.DueSoon, func(it proto.DigestItem) string {
			return "\t" + esc(it.By) + "\tdue " + when(it.At) + ", in " + proto.Span(it.At.Sub(d.Until))
		}},
		{"overdue", t.Overdue, d.Overdue, func(it proto.DigestItem) string {
			return "\t" + esc(it.By) + "\tdue " + when(it.At) + ", " + proto.Span(d.Until.Sub(it.At)) + " ago"
		}},
		// Handed off done, waiting for a check the workflow requires
		// (design §21.5): it closes when the check passes.
		{"awaiting landing", t.Landing, d.Landing, func(it proto.DigestItem) string {
			return "\t" + esc(it.By) + "\thanded off " + proto.Span(d.Until.Sub(it.At)) + " ago\t" + esc(it.Note)
		}},
		// An epic whose last child closed (design §21.7): the lines of
		// its close-out, for whoever closes it.
		{"epics to close out", t.Closeout, d.Closeout, func(it proto.DigestItem) string {
			return "\t" + esc(it.Note)
		}},
	} {
		if sec.total == 0 {
			continue
		}
		p("%s %d", sec.name, sec.total)
		if len(sec.items) < sec.total {
			p(", %d shown", len(sec.items))
		}
		p("\n")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, it := range sec.items {
			_, _ = fmt.Fprintf(tw, "  %s\tP%d\t%s%s\n", esc(it.ID), it.Priority, esc(it.Title), sec.extra(it))
		}
		_ = tw.Flush()
	}
}
