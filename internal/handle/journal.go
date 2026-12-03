package handle

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/ariesworx/aries/internal/logs"
)

// Journal is the handler behind ariesd's stderr log. It writes the
// handle in place of every principal's name, and the session stand-in
// in place of every session id, before the line reaches the journal or
// the audit stream. With no [Namer], or none that has a key, it leaves
// those fields out: it never writes the name instead.
//
// Attributes given with With are rewritten when the line is written, so
// a connection's logger can be built before the key exists.
type Journal struct {
	next   slog.Handler
	names  *names
	attrs  []slog.Attr
	prefix string
}

// names is the namer a Journal and those derived from it share.
type names struct {
	mu sync.RWMutex
	n  Namer
}

// NewJournal returns a Journal over next. A nil next discards.
func NewJournal(next slog.Handler) *Journal {
	if next == nil {
		next = slog.DiscardHandler
	}
	return &Journal{next: next, names: &names{}}
}

// SetNamer makes lines written from now on use n. Nil clears it, and
// lines then leave out whoever they would have named.
func (j *Journal) SetNamer(n Namer) {
	j.names.mu.Lock()
	j.names.n = n
	j.names.mu.Unlock()
}

func (j *Journal) namer() Namer {
	j.names.mu.RLock()
	defer j.names.mu.RUnlock()
	return j.names.n
}

// Enabled reports whether next takes records at level.
func (j *Journal) Enabled(ctx context.Context, level slog.Level) bool {
	return j.next.Enabled(ctx, level)
}

// Handle rewrites r and writes it to next.
func (j *Journal) Handle(ctx context.Context, r slog.Record) error {
	all := make([]slog.Attr, 0, len(j.attrs)+r.NumAttrs())
	all = append(all, j.attrs...)
	r.Attrs(func(a slog.Attr) bool {
		all = append(all, j.qualified(a))
		return true
	})
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	out.AddAttrs(rewrite(j.namer(), all)...)
	return j.next.Handle(ctx, out)
}

// WithAttrs returns a Journal whose lines also carry attrs, rewritten
// when the line is written.
func (j *Journal) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return j
	}
	q := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		q[i] = j.qualified(a)
	}
	return &Journal{next: j.next, names: j.names, attrs: append(slices.Clip(j.attrs), q...), prefix: j.prefix}
}

// WithGroup returns a Journal that qualifies later keys with name.
func (j *Journal) WithGroup(name string) slog.Handler {
	if name == "" {
		return j
	}
	return &Journal{next: j.next, names: j.names, attrs: j.attrs, prefix: j.prefix + name + "."}
}

func (j *Journal) qualified(a slog.Attr) slog.Attr {
	if j.prefix != "" {
		a.Key = j.prefix + a.Key
	}
	return a
}

// rewrite returns attrs with every principal and session replaced.
func rewrite(n Namer, attrs []slog.Attr) []slog.Attr {
	op := attrText(attrs, logs.KeyOp)
	// repl maps a name on the line to the handle written for it, or to
	// "" when there is no key: the name is then left out, not written.
	repl := map[string]string{}
	remember := func(name string) {
		if name == "" {
			return
		}
		if n != nil {
			if h, ok := n.Principal(name); ok && !h.IsZero() {
				repl[name] = h.String()
				return
			}
		}
		repl[name] = ""
	}
	for _, a := range attrs {
		if logs.KindOf(a.Key) == logs.KindPrincipal {
			if s, ok := textOf(a.Value); ok {
				remember(s)
			}
		}
		if a.Key == "admins" {
			for _, name := range stringList(a.Value) {
				remember(name)
			}
		}
		if a.Key == logs.KeyTarget {
			if s, ok := textOf(a.Value); ok {
				if principal, _, ok := TargetPrincipal(op, s); ok {
					remember(principal)
				}
			}
		}
	}
	out := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		switch {
		case logs.KindOf(a.Key) == logs.KindPrincipal:
			s, ok := textOf(a.Value)
			if !ok {
				continue
			}
			h, ok := repl[s]
			if !ok || h == "" {
				continue
			}
			a.Value = slog.StringValue(h)
		case logs.KindOf(a.Key) == logs.KindSession:
			s, ok := textOf(a.Value)
			if !ok {
				continue
			}
			if n == nil {
				continue
			}
			h, ok := n.Session(s)
			if !ok || h.IsZero() {
				continue
			}
			a.Value = slog.StringValue(h.String())
		case a.Key == "admins":
			names := stringList(a.Value)
			if names == nil {
				out = append(out, a)
				continue
			}
			next := make([]string, 0, len(names))
			for _, name := range names {
				if h := repl[name]; h != "" {
					next = append(next, h)
				}
			}
			a.Value = slog.AnyValue(next)
		case a.Key == logs.KeyTarget:
			s, ok := textOf(a.Value)
			if !ok {
				out = append(out, a)
				continue
			}
			next, drop := rewriteTarget(op, s, repl)
			if drop {
				continue
			}
			a.Value = slog.StringValue(next)
		case scrubbed(a.Key):
			if s, ok := textOf(a.Value); ok {
				a.Value = slog.StringValue(scrub(s, repl))
			}
		}
		out = append(out, a)
	}
	return out
}

// rewriteTarget is an audit target with its principal replaced. drop
// says the target names a principal and there is no handle for it, so
// the field is left out rather than written as the name.
func rewriteTarget(op, target string, repl map[string]string) (string, bool) {
	principal, project, ok := TargetPrincipal(op, target)
	if !ok {
		return target, false
	}
	h, ok := repl[principal]
	if !ok || h == "" {
		return "", true
	}
	if project != "" {
		return project + "/" + h, false
	}
	return h, false
}

// scrubbed is a field whose text may quote a principal the line also
// names. The name is replaced with the handle. A field that is not one
// of these is left as it was logged: a machine name, which can contain
// a person's name, is not one of them.
func scrubbed(key string) bool {
	switch key {
	case logs.KeyErr, logs.KeyFix, logs.KeyCause, logs.KeyDetail, logs.KeyEffect:
		return true
	default:
		return false
	}
}

// scrub replaces each name in repl where it stands as its own word.
// A replacement of "" removes it. A name of one letter is left: it is
// also an English word.
func scrub(text string, repl map[string]string) string {
	if text == "" || len(repl) == 0 {
		return text
	}
	names := make([]string, 0, len(repl))
	for name := range repl {
		if len(name) >= 2 {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	for _, name := range names {
		text = replaceToken(text, name, repl[name])
	}
	return text
}

func replaceToken(text, name, handle string) string {
	var b strings.Builder
	b.Grow(len(text))
	i := 0
	for i < len(text) {
		j := strings.Index(text[i:], name)
		if j < 0 {
			b.WriteString(text[i:])
			return b.String()
		}
		j += i
		end := j + len(name)
		if (j == 0 || !nameByte(text[j-1])) && (end == len(text) || !nameByte(text[end])) {
			b.WriteString(text[i:j])
			b.WriteString(handle)
			i = end
			continue
		}
		b.WriteString(text[i:end])
		i = end
	}
	return b.String()
}

// nameByte is a byte that can continue a principal's name.
func nameByte(c byte) bool {
	return c == '.' || c == '_' || c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')
}

func attrText(attrs []slog.Attr, key string) string {
	for _, a := range attrs {
		if a.Key == key {
			s, _ := textOf(a.Value)
			return s
		}
	}
	return ""
}

func textOf(v slog.Value) (string, bool) {
	v = v.Resolve()
	if v.Kind() == slog.KindString {
		return v.String(), true
	}
	return "", false
}

func stringList(v slog.Value) []string {
	v = v.Resolve()
	if v.Kind() != slog.KindAny {
		return nil
	}
	s, _ := v.Any().([]string)
	return s
}
