package handle

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ariesworx/aries/internal/logs"
)

// Journal is the handler behind ariesd's stderr log. It writes the
// handle in place of every principal's name, and the session stand-in
// in place of every session id, before the line reaches the journal or
// the audit stream. A group is flattened and the kind is the last
// segment of the key, so g.principal is a principal. With no [Namer],
// or none that has a key, the field is [Unavailable] and the journal
// warns once: the name is not written, and the actor is not dropped.
//
// Attributes given with With are rewritten when the line is written, so
// a connection's logger can be built before the key exists.
//
// Free text (the message, and err, fix, cause, detail, effect) is
// scrubbed for principal names that have appeared as a principal field
// in this process, matched without regard to case and only as a whole
// word. lock and check are left as logged. A name that has never been
// a field is left in the text: the journal does not guess which words
// are people.
type Journal struct {
	next   slog.Handler
	names  *names
	attrs  []slog.Attr
	prefix string
}

// names is the namer a Journal and those derived from it share, the
// principal names already seen, and whether the missing-key warning
// has been written.
type names struct {
	mu     sync.RWMutex
	n      Namer
	seen   []string
	warned bool
}

// NewJournal returns a Journal over next. A nil next discards.
func NewJournal(next slog.Handler) *Journal {
	if next == nil {
		next = slog.DiscardHandler
	}
	return &Journal{next: next, names: &names{}}
}

// SetNamer makes lines written from now on use n. Nil clears it, and
// lines then use [Unavailable] rather than a name.
func (j *Journal) SetNamer(n Namer) {
	j.names.mu.Lock()
	j.names.n = n
	j.names.mu.Unlock()
}

func (s *names) namer() Namer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.n
}

// note records a principal name so a later line can scrub it.
func (s *names) note(name string) {
	if name == "" || len(name) < 2 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, have := range s.seen {
		if strings.EqualFold(have, name) {
			return
		}
	}
	s.seen = append(s.seen, name)
}

func (s *names) known() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.seen)
}

// warnOnce writes one line the first time a field had to say
// [Unavailable]. The line goes to next, not back through the journal.
func (s *names) warnOnce(ctx context.Context, next slog.Handler) {
	s.mu.Lock()
	if s.warned {
		s.mu.Unlock()
		return
	}
	s.warned = true
	s.mu.Unlock()
	rec := slog.NewRecord(time.Now(), slog.LevelWarn, "the stand-in key is not there, so a principal is unavailable", 0)
	rec.AddAttrs(slog.String(logs.KeyEvent, string(logs.TelemetryKeyUnavailable)))
	_ = next.Handle(ctx, rec)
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
	msg, attrs, missing := rewrite(j.names, r.Message, all)
	out := slog.NewRecord(r.Time, r.Level, msg, r.PC)
	out.AddAttrs(attrs...)
	err := j.next.Handle(ctx, out)
	if missing {
		j.names.warnOnce(ctx, j.next)
	}
	return err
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

// rewrite returns the message and attrs with every principal and
// session replaced. missing says a field or the text had to use
// [Unavailable].
func rewrite(ns *names, msg string, attrs []slog.Attr) (string, []slog.Attr, bool) {
	n := ns.namer()
	attrs = flatten(attrs)
	op := attrText(attrs, logs.KeyOp)
	// repl maps a name or a session id to the text written for it.
	repl := map[string]string{}
	var missing bool
	put := func(name string, kind Kind, principal bool) {
		if name == "" {
			return
		}
		if _, ok := lookup(repl, name); ok {
			return
		}
		h, ok := standIn(n, kind, name)
		repl[name] = h
		if !ok {
			missing = true
		}
		if principal {
			ns.note(name)
		}
	}
	for _, a := range attrs {
		switch fieldKey(a.Key) {
		case logs.KeyPrincipal, logs.KeyBy, logs.KeySubject, "admin", "created_by", "added_by":
			if s, ok := textOf(a.Value); ok {
				put(s, Person, true)
			}
		case logs.KeySession:
			if s, ok := textOf(a.Value); ok {
				put(s, Session, false)
			}
		case "admins":
			if items, _, ok := nameList(a.Value); ok {
				for _, name := range items {
					put(name, Person, true)
				}
			}
		case logs.KeyTarget:
			if s, ok := textOf(a.Value); ok {
				if principal, _, ok := TargetPrincipal(op, s); ok {
					put(principal, Person, true)
				}
			}
		}
	}
	for _, name := range ns.known() {
		if _, ok := lookup(repl, name); ok {
			continue
		}
		h, _ := standIn(n, Person, name)
		repl[name] = h
	}
	out := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		key := fieldKey(a.Key)
		switch {
		case key == logs.KeyPrincipal || key == logs.KeyBy || key == logs.KeySubject || key == "admin" || key == "created_by" || key == "added_by" || key == logs.KeySession:
			s, ok := textOf(a.Value)
			if !ok || s == "" {
				continue
			}
			h, ok := lookup(repl, s)
			if !ok || h == "" {
				h = Unavailable
				missing = true
			}
			a.Value = slog.StringValue(h)
		case key == "admins":
			items, single, ok := nameList(a.Value)
			if !ok {
				out = append(out, a)
				continue
			}
			next := make([]string, len(items))
			for i, name := range items {
				h, ok := lookup(repl, name)
				if !ok || h == "" {
					h = Unavailable
					missing = true
				}
				next[i] = h
			}
			if single && len(next) == 1 {
				a.Value = slog.StringValue(next[0])
			} else {
				a.Value = slog.AnyValue(next)
			}
		case key == logs.KeyTarget:
			s, ok := textOf(a.Value)
			if !ok {
				out = append(out, a)
				continue
			}
			next, gap := rewriteTarget(op, s, repl)
			if gap {
				missing = true
			}
			a.Value = slog.StringValue(next)
		case scrubbed(key):
			if s, textOK := textOf(a.Value); textOK {
				scrubbedText, gap := scrub(s, repl)
				if gap {
					missing = true
				}
				a.Value = slog.StringValue(scrubbedText)
			}
		}
		out = append(out, a)
	}
	msg, gap := scrub(msg, repl)
	if gap {
		missing = true
	}
	return msg, out, missing
}

// standIn is the handle for value, or [Unavailable] when there is no
// key. ok is false in that case.
func standIn(n Namer, kind Kind, value string) (string, bool) {
	if value == "" {
		return "", true
	}
	if n == nil {
		return Unavailable, false
	}
	var h Handle
	var ok bool
	if kind == Session {
		h, ok = n.Session(value)
	} else {
		h, ok = n.Principal(value)
	}
	if !ok || h.IsZero() {
		return Unavailable, false
	}
	return h.String(), true
}

// flatten walks groups so a nested principal is a key whose last
// segment is principal. An empty group key inlines its attrs.
func flatten(attrs []slog.Attr) []slog.Attr {
	var out []slog.Attr
	var walk func(prefix string, list []slog.Attr)
	walk = func(prefix string, list []slog.Attr) {
		for _, a := range list {
			a.Value = a.Value.Resolve()
			key := a.Key
			switch {
			case prefix != "" && key != "":
				key = prefix + "." + key
			case key == "":
				key = prefix
			}
			if a.Value.Kind() == slog.KindGroup {
				walk(key, a.Value.Group())
				continue
			}
			a.Key = key
			out = append(out, a)
		}
	}
	walk("", attrs)
	return out
}

// fieldKey is the last segment of key, which is what [logs.KindOf] knows.
func fieldKey(key string) string {
	if i := strings.LastIndex(key, "."); i >= 0 {
		return key[i+1:]
	}
	return key
}

// rewriteTarget is an audit target with its principal replaced. gap
// says the replacement is [Unavailable].
func rewriteTarget(op, target string, repl map[string]string) (string, bool) {
	principal, project, ok := TargetPrincipal(op, target)
	if !ok {
		return target, false
	}
	h, ok := lookup(repl, principal)
	if !ok || h == "" {
		h = Unavailable
	}
	if project != "" {
		h = project + "/" + h
	}
	return h, h == Unavailable || strings.HasSuffix(h, "/"+Unavailable)
}

// scrubbed is a field whose text may quote a principal. lock and check
// are not among them: they are text a person chose and stay as logged.
func scrubbed(key string) bool {
	switch key {
	case logs.KeyErr, logs.KeyFix, logs.KeyCause, logs.KeyDetail, logs.KeyEffect:
		return true
	default:
		return false
	}
}

// scrub replaces each name in repl where it stands as its own word,
// ignoring case. A name of one letter is left. gap says a replacement
// was [Unavailable].
func scrub(text string, repl map[string]string) (string, bool) {
	if text == "" || len(repl) == 0 {
		return text, false
	}
	names := make([]string, 0, len(repl))
	for name := range repl {
		if len(name) >= 2 {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	var gap bool
	for _, name := range names {
		var used bool
		text, used = replaceToken(text, name, repl[name])
		if used && repl[name] == Unavailable {
			gap = true
		}
	}
	return text, gap
}

func replaceToken(text, name, handle string) (string, bool) {
	if name == "" || len(text) < len(name) {
		return text, false
	}
	var b strings.Builder
	b.Grow(len(text))
	used := false
	i := 0
	for i < len(text) {
		end := i + len(name)
		if end <= len(text) && strings.EqualFold(text[i:end], name) &&
			(i == 0 || !nameByte(text[i-1])) &&
			(end == len(text) || !nameByte(text[end])) {
			b.WriteString(handle)
			used = true
			i = end
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String(), used
}

// nameByte is a byte that can continue a principal's name.
func nameByte(c byte) bool {
	return c == '.' || c == '_' || c == '-' || (c >= '0' && c <= '9') ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func lookup(repl map[string]string, name string) (string, bool) {
	if h, ok := repl[name]; ok {
		return h, true
	}
	for k, h := range repl {
		if strings.EqualFold(k, name) {
			return h, true
		}
	}
	return "", false
}

func attrText(attrs []slog.Attr, key string) string {
	for _, a := range attrs {
		if fieldKey(a.Key) == key {
			s, _ := textOf(a.Value)
			return s
		}
	}
	return ""
}

// textOf is v as text. A LogValuer is resolved first. An error is its
// Error string, which is what slog writes for one, and a Stringer is
// its String. Anything else is not text this package will guess at.
func textOf(v slog.Value) (string, bool) {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return v.String(), true
	case slog.KindAny:
		switch x := v.Any().(type) {
		case error:
			return x.Error(), true
		case fmt.Stringer:
			return x.String(), true
		case string:
			return x, true
		}
	}
	return "", false
}

// nameList is the principal names in an admins value: a string, a
// []string, or a []any of those. single says the value was one string.
func nameList(v slog.Value) (items []string, single, ok bool) {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return []string{v.String()}, true, true
	case slog.KindAny:
		switch x := v.Any().(type) {
		case string:
			return []string{x}, true, true
		case []string:
			return x, false, true
		case []any:
			out := make([]string, 0, len(x))
			for _, e := range x {
				switch s := e.(type) {
				case string:
					out = append(out, s)
				case fmt.Stringer:
					out = append(out, s.String())
				}
			}
			return out, false, true
		}
	}
	return nil, false, false
}
