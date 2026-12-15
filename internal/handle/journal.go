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
// scrubbed for the names of principals, matched without regard to case
// and only as a whole word: every principal the control store knows,
// which [Journal.SetPrincipals] gives it, and every name that has
// appeared as a principal field in this process. Of the latter the
// journal remembers at most [rememberedNames] and forgets the least
// recently seen, so a forgotten name that is no principal the control
// store knows may appear again. A reserved principal, a name shorter
// than [minRemembered], and the words "to", "or", "admin" and "error"
// are handles in their fields and are not scrubbed, so a later
// sentence can still say them. Reserved principals are whatever set
// [SetReserved] was given, the store's own, not a list kept here. lock
// and check are left as logged. Any other word is left in the text:
// the journal does not guess which words are people.
//
// A word of free text is looked up, and a handle made only for a word
// that is a name, so a line costs a map lookup for each word, not a
// handle for each name.
type Journal struct {
	next   slog.Handler
	names  *names
	attrs  []slog.Attr
	prefix string
}

// rememberedNames is how many principal names seen as fields one
// journal keeps for scrubbing later lines: principals_per_server's
// default, so that a server of one project, which has no control store
// to give [Journal.SetPrincipals], keeps as many as a server of many
// may have. Past it, the least recently seen name is forgotten and may
// appear again in free text, unless the control store knows it.
const rememberedNames = 5000

// minRemembered is the shortest principal name scrubbed out of free
// text. A shorter name is still a handle in its field. Two characters
// is also a word ("to", "or"), and one character is a letter.
const minRemembered = 3

// reservedNames is the store's reserved principals, as given to
// [SetReserved], not a copy of that list.
var reservedNames struct {
	sync.RWMutex
	names []string
}

// SetReserved makes the journal treat names as reserved principals: a
// handle in the field, and not scrubbed from later text. names is the
// store's reserved set, kept as given and not copied, so a name added
// there is reserved here too. Nil reserves nothing.
func SetReserved(names []string) {
	reservedNames.Lock()
	reservedNames.names = names
	reservedNames.Unlock()
}

func isReserved(name string) bool {
	reservedNames.RLock()
	defer reservedNames.RUnlock()
	for _, reserved := range reservedNames.names {
		if strings.EqualFold(reserved, name) {
			return true
		}
	}
	return false
}

// stopWord reports whether name is a word a sentence uses, ignoring
// case: to, or, admin, error.
func stopWord(name string) bool {
	switch strings.ToLower(name) {
	case "to", "or", "admin", "error":
		return true
	default:
		return false
	}
}

// names is the namer a Journal and those derived from it share, the
// principal names already seen, and whether the missing-key warning
// has been written.
type names struct {
	mu     sync.RWMutex
	n      Namer
	byKey  map[string]*seenName
	head   *seenName // least recently seen
	tail   *seenName // most recently seen
	warned bool
	// known is the principals [Journal.SetPrincipals] last gave, each
	// spelling by its lowercased form, the rememberable ones only.
	known map[string]string
}

// seenName is one remembered principal. key is the name folded to
// lower case, and name is the spelling first seen, which is what the
// handle is made from.
type seenName struct {
	key, name  string
	prev, next *seenName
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

// note records a principal name so a later line can scrub it. A
// reserved principal, a short name and a stop word are not recorded.
// A name already recorded becomes the most recently seen.
func (s *names) note(name string) {
	if !rememberable(name) {
		return
	}
	key := strings.ToLower(name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byKey == nil {
		s.byKey = make(map[string]*seenName)
	}
	if rec, ok := s.byKey[key]; ok {
		s.promote(rec)
		return
	}
	if len(s.byKey) >= rememberedNames {
		s.evict()
	}
	rec := &seenName{key: key, name: name}
	s.byKey[key] = rec
	s.push(rec)
}

// SetPrincipals makes the journal scrub every name in principals from
// free text, from the next line on, whether or not it has been a field
// in this process. It replaces the set given before, and is shared by
// every journal derived from j. The daemon gives it the control store's
// principals each time they change (store.ControlOptions.Principals),
// so the set is bounded by principals_per_server. A name that is not
// rememberable (reserved, short or a stop word) is left out, as it is
// from the names seen as fields. Nil clears the set.
func (j *Journal) SetPrincipals(principals []string) {
	known := make(map[string]string, len(principals))
	for _, name := range principals {
		if rememberable(name) {
			known[strings.ToLower(name)] = name
		}
	}
	j.names.mu.Lock()
	j.names.known = known
	j.names.mu.Unlock()
}

// lookup returns the spelling of the principal whose lowercased name is
// low, from the names seen as fields and then the control store's.
// Looking a name up does not make it recent.
func (s *names) lookup(low string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if rec, ok := s.byKey[low]; ok {
		return rec.name, true
	}
	name, ok := s.known[low]
	return name, ok
}

func (s *names) promote(rec *seenName) {
	if s.tail == rec {
		return
	}
	s.unlink(rec)
	s.push(rec)
}

func (s *names) push(rec *seenName) {
	rec.prev, rec.next = s.tail, nil
	if s.tail != nil {
		s.tail.next = rec
	} else {
		s.head = rec
	}
	s.tail = rec
}

func (s *names) unlink(rec *seenName) {
	if rec.prev != nil {
		rec.prev.next = rec.next
	} else {
		s.head = rec.next
	}
	if rec.next != nil {
		rec.next.prev = rec.prev
	} else {
		s.tail = rec.prev
	}
	rec.prev, rec.next = nil, nil
}

func (s *names) evict() {
	old := s.head
	if old == nil {
		return
	}
	s.unlink(old)
	delete(s.byKey, old.key)
}

// rememberable reports whether name may be scrubbed from a later line.
func rememberable(name string) bool {
	if len(name) < minRemembered {
		return false
	}
	if stopWord(name) || isReserved(name) {
		return false
	}
	return true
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
	// repl maps a name or a session id to the text written for its field.
	repl := map[string]string{}
	// text maps a lowercased name or session id to the handle scrubbed
	// into free text. A reserved, short or stop-word principal is absent.
	text := map[string]string{}
	var missing bool
	put := func(name string, kind Kind, principal bool) {
		if name == "" {
			return
		}
		if _, ok := repl[name]; ok {
			return
		}
		h, ok := standIn(n, kind, name)
		repl[name] = h
		if !ok {
			missing = true
		}
		if principal {
			ns.note(name)
			if rememberable(name) {
				text[strings.ToLower(name)] = h
			}
			return
		}
		if len(name) >= 2 {
			text[strings.ToLower(name)] = h
		}
	}
	// rules maps a trust rule's name to its stand-in. It is apart from
	// repl, so a rule named as a principal on the same line is written
	// as the rule's stand-in and the principal as the principal's
	// handle. In free text a principal's handle wins: put overwrites,
	// putRule does not.
	rules := map[string]string{}
	putRule := func(name string) {
		if name == "" {
			return
		}
		if _, ok := rules[name]; ok {
			return
		}
		h, ok := standIn(n, TrustRule, name)
		rules[name] = h
		if !ok {
			missing = true
		}
		if low := strings.ToLower(name); len(name) >= 2 {
			if _, taken := text[low]; !taken {
				text[low] = h
			}
		}
	}
	for _, a := range attrs {
		key := fieldKey(a.Key)
		if key == logs.KeyTrustRule || (key == logs.KeyTarget && TargetTrustRule(op)) {
			if s, ok := textOf(a.Value); ok {
				putRule(s)
			}
			continue
		}
		switch logs.KindOf(key) {
		case logs.KindPrincipal:
			if s, ok := textOf(a.Value); ok {
				put(s, Person, true)
			}
		case logs.KindSession:
			if s, ok := textOf(a.Value); ok {
				put(s, Session, false)
			}
		default:
			switch key {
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
	}
	// find is what a word of free text is replaced with: a name on this
	// line first, then a name seen before or a principal the control
	// store knows, whose handle is made once per line on its first use.
	find := func(low string) (string, bool) {
		if h, ok := text[low]; ok {
			return h, true
		}
		name, ok := ns.lookup(low)
		if !ok {
			return "", false
		}
		h, _ := standIn(n, Person, name)
		text[low] = h
		return h, true
	}
	out := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		key := fieldKey(a.Key)
		if key == logs.KeyTrustRule || (key == logs.KeyTarget && TargetTrustRule(op)) {
			s, ok := textOf(a.Value)
			if !ok || s == "" {
				out = append(out, a)
				continue
			}
			h, ok := rules[s]
			if !ok || h == "" {
				h = Unavailable
				missing = true
			}
			a.Value = slog.StringValue(h)
			out = append(out, a)
			continue
		}
		switch kind := logs.KindOf(key); {
		case kind == logs.KindPrincipal || kind == logs.KindSession:
			s, ok := textOf(a.Value)
			if !ok || s == "" {
				continue
			}
			h, ok := repl[s]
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
				h, ok := repl[name]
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
				scrubbedText, gap := scrub(s, find)
				if gap {
					missing = true
				}
				a.Value = slog.StringValue(scrubbedText)
			}
		}
		out = append(out, a)
	}
	msg, gap := scrub(msg, find)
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
	switch kind {
	case Session:
		h, ok = n.Session(value)
	case TrustRule:
		h, ok = n.TrustRule(value)
	default:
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
	h, ok := repl[principal]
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

// scrub replaces each word that find knows where it stands as its own
// word. find is given the word lowercased, so the match ignores case,
// and the walk is one pass over the text. gap says a replacement was
// [Unavailable].
func scrub(text string, find func(low string) (string, bool)) (string, bool) {
	if text == "" {
		return text, false
	}
	var b strings.Builder
	b.Grow(len(text))
	var gap bool
	i := 0
	for i < len(text) {
		if !nameByte(text[i]) {
			b.WriteByte(text[i])
			i++
			continue
		}
		j := i + 1
		for j < len(text) && nameByte(text[j]) {
			j++
		}
		word := text[i:j]
		if h, ok := find(strings.ToLower(word)); ok && h != "" {
			b.WriteString(h)
			if h == Unavailable {
				gap = true
			}
		} else {
			b.WriteString(word)
		}
		i = j
	}
	return b.String(), gap
}

// nameByte is a byte that can continue a principal's name.
func nameByte(c byte) bool {
	return c == '.' || c == '_' || c == '-' || (c >= '0' && c <= '9') ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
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
// []string, or a []any of those. A comma-separated string is several
// names. single says the value was one name, written back as a string.
func nameList(v slog.Value) (items []string, single, ok bool) {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindString:
		s := v.String()
		return splitNames(s), !strings.Contains(s, ","), true
	case slog.KindAny:
		switch x := v.Any().(type) {
		case string:
			return splitNames(x), !strings.Contains(x, ","), true
		case []string:
			return flattenNames(x), false, true
		case []any:
			out := make([]string, 0, len(x))
			for _, e := range x {
				switch s := e.(type) {
				case string:
					out = append(out, splitNames(s)...)
				case fmt.Stringer:
					out = append(out, splitNames(s.String())...)
				}
			}
			return out, false, true
		}
	}
	return nil, false, false
}

// splitNames is one principal, or several separated by commas.
func splitNames(s string) []string {
	if !strings.Contains(s, ",") {
		return []string{s}
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func flattenNames(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, splitNames(s)...)
	}
	return out
}
