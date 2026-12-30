package cli

import (
	"context"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/ariesworx/aries/internal/proto"
)

const eventsUsage = "events [--after N] [--limit N]"

// cmdEvents prints one page of the project's event log after a seq, as a
// feed reads it (docs/design/event-export.md §4.1): for an operator
// checking one. Each event is what an export carries, never its text; an
// event the caller may not see whole shows its seq and op alone.
func cmdEvents(ctx context.Context, r *runner, args []string) error {
	fs := r.newFlags("events")
	after := fs.Int64("after", 0, "the seq to read after (default 0, the log's start)")
	limit := fs.Int("limit", 0, "how many events (default 100, at most 1000)")
	pos, err := parse(fs, args, eventsUsage)
	if err != nil {
		return err
	}
	switch {
	case len(pos) > 0:
		return usagef(eventsUsage, "events takes no arguments")
	case *after < 0:
		return usagef(eventsUsage, "--after is a seq, 0 or more")
	case *limit < 0:
		return usagef(eventsUsage, "--limit is a count, 0 or more")
	}
	var out proto.EventsResult
	if err := r.call(ctx, proto.OpEvents, proto.EventsArgs{After: *after, Limit: *limit}, &out); err != nil {
		return err
	}
	if out.Events == nil {
		out.Events = []proto.LogEvent{}
	}
	if r.json {
		r.emit(out)
		return nil
	}
	return printEvents(r.env.Stdout, out)
}

// printEvents prints the page's epoch and head, then one line per event.
func printEvents(w io.Writer, out proto.EventsResult) error {
	_, _ = fmt.Fprintf(w, "epoch %s  head %d\n", esc(out.Epoch), out.Head)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, e := range out.Events {
		if e.At == nil {
			_, _ = fmt.Fprintf(tw, "#%d\t-\t%s\t(not shown)\t-\t-\n", e.Seq, esc(e.Op))
			continue
		}
		_, _ = fmt.Fprintf(tw, "#%d\t%s\t%s\t%s\t%s\t%s\n", e.Seq, when(*e.At), esc(e.Op), esc(e.TargetKind), orDash(e.Issue), orDash(e.Principal))
	}
	return tw.Flush()
}

// orDash is s escaped, or - when it is empty.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return esc(s)
}
