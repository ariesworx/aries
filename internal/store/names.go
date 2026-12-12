package store

import (
	"strings"

	"github.com/ariesworx/aries/internal/lazyregexp"
)

// Names maps a principal's name to the handle the event log keeps for
// it, and back (design §17.7, exit criterion I4). A server of many
// projects answers from its control store's index ([Control.Handle],
// [Control.HandleName]); a server of one project has none, and its log
// keeps names. Both methods must be fast, read no database, and be safe
// for concurrent use.
type Names interface {
	// Handle returns name's handle, and false when name has no row.
	Handle(name string) (string, bool)
	// HandleName returns the name whose handle h is, and false when it
	// is nobody's.
	HandleName(h string) (string, bool)
}

// NamesOf is a [Names] that does not follow the control store: the
// handles of ps as they were read, for a command that opens a project's
// store beside the daemon (`ariesd import-bd`, `export-bd`).
func NamesOf(ps []Principal) Names {
	m := staticNames{byName: make(map[string]string, len(ps)), byHandle: make(map[string]string, len(ps))}
	for _, p := range ps {
		if p.Handle != "" {
			m.byName[p.Name], m.byHandle[p.Handle] = p.Handle, p.Name
		}
	}
	return m
}

type staticNames struct{ byName, byHandle map[string]string }

func (m staticNames) Handle(name string) (string, bool) { h, ok := m.byName[name]; return h, ok }

func (m staticNames) HandleName(h string) (string, bool) { n, ok := m.byHandle[h]; return n, ok }

// nameMap is how a store writes and reads the principal of an event.
// Its zero value keeps names, as a store with no [Names] does. made holds
// the handles a control write made for the principals it adds, which
// its index learns only once the write commits.
type nameMap struct {
	n    Names
	made map[string]string
}

// stored is what an event keeps for principal: its handle, or the name
// itself when it is [Reserved] or has no row (a server admin the config
// file names, a bd import's author), as the decisions of 12 Dec 2026
// have it.
func (m nameMap) stored(principal string) string {
	if m.n == nil || Reserved(principal) {
		return principal
	}
	if h, ok := m.made[principal]; ok {
		return h
	}
	if h, ok := m.n.Handle(principal); ok {
		return h
	}
	return principal
}

// madeHandle records that this write made principal's row with handle
// h, so that its own events keep h: the control store's index learns
// it only once the write commits. A write is attempted afresh on a
// retry, with none recorded.
func (w *wtx) madeHandle(principal, h string) {
	if w.names.made == nil {
		w.names.made = map[string]string{}
	}
	w.names.made[principal] = h
}

// shown is the name an event's stored principal v stands for: the
// principal whose handle it is, or v itself, a name the log kept.
func (m nameMap) shown(v string) string {
	if m.n == nil || !ValidHandle(v) {
		return v
	}
	if name, ok := m.n.HandleName(v); ok {
		return name
	}
	return v
}

// stateKeys are the keys of an event's before and after states whose
// string value may be a principal's name: who made, holds, owns, wrote,
// set or was sent something. A value under one of them is kept as its
// principal's handle when it is a principal's name with a row, and left
// as it is otherwise (an issue's id under to, a lock's name under name):
// the key alone does not say, and only a principal has a handle.
// TestStatesKeepNoName fails when a test's write leaves a principal's
// name under a key this does not list.
var stateKeys = []string{
	"principal", "by", "created_by", "updated_by", "owner", "author", "assignee",
	"added_by", "set_by", "granted_by", "invited_by", "resolved_by", "theirs_by",
	"to", "from", "admin", "name",
}

// statePair is one "key":"value" of a compact state whose key is one of
// stateKeys and whose value could be a principal's name.
var statePair = lazyregexp.New(`"(` + strings.Join(stateKeys, "|") + `)":"([a-z][a-z0-9._-]{0,63})"`)

// stateHandle is one string of a state that is exactly a handle: none
// can be anything else, so every one is read back as its name.
var stateHandle = lazyregexp.New(`"(u:[0-9a-f]{16})"`)

// storedState is what an event keeps of a state s, compact JSON or "":
// each principal's name under a key of stateKeys becomes its handle, as
// stored does for the event's principal. The rest of s is kept byte for
// byte.
func (m nameMap) storedState(s string) string {
	if m.n == nil || s == "" {
		return s
	}
	return statePair.ReplaceAllStringFunc(s, func(pair string) string {
		sub := statePair.FindStringSubmatch(pair)
		if h := m.stored(sub[2]); h != sub[2] {
			return `"` + sub[1] + `":"` + h + `"`
		}
		return pair
	})
}

// storedState is nameMap.storedState for a pending event's state, which
// jsonOrNull made: a string, or nil for NULL.
func (w *wtx) storedState(v any) any {
	if s, ok := v.(string); ok {
		return w.names.storedState(s)
	}
	return v
}

// shownState is a stored state as it reads: each handle in it is its
// principal's name again.
func (m nameMap) shownState(b []byte) []byte {
	if m.n == nil || len(b) == 0 {
		return b
	}
	return stateHandle.ReplaceAllFunc(b, func(q []byte) []byte {
		if name, ok := m.n.HandleName(string(q[1 : len(q)-1])); ok {
			return []byte(`"` + name + `"`)
		}
		return q
	})
}

// forms is every value an event may keep for principal: its handle and
// its name. A filter matches both, since a name an event kept before
// its principal had a row stays a name.
func (m nameMap) forms(principal string) []string {
	if s := m.stored(principal); s != principal {
		return []string{s, principal}
	}
	return []string{principal}
}
