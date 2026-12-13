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

// stateKeysAtMigration are the keys project migration 0009 and control
// migration 0012 rewrite, frozen as those migrations were written (rule
// 9): a key added to stateKeys later changes what a new event keeps,
// never what an old migration does. stateKeys only ever gains keys, so
// what a migration wrote always reads back.
var stateKeysAtMigration = []string{
	"principal", "by", "created_by", "updated_by", "owner", "author", "assignee",
	"added_by", "set_by", "granted_by", "invited_by", "resolved_by", "theirs_by",
	"to", "from", "admin", "name",
}

// listKeys are the keys of an event's states whose value may be a list
// of principals' names: a gate's approvers, a plan's principals, and the
// workflow's ci list and each profile's approvers, wherever a state
// holds a workflow. A string of such a list is kept as its principal's
// handle when it is a principal's name with a row, and left as it is
// otherwise (a role such as @admins, a name with no row).
// TestStatesKeepNoName fails when a test's write leaves a principal's
// name in a list under a key this does not list.
var listKeys = []string{"approvers", "ci", "principals"}

// listKeysAtMigration are the keys project migration 0010 and control
// migration 0013 rewrite, frozen as those migrations were written, as
// stateKeysAtMigration is for 0009 and 0012.
var listKeysAtMigration = []string{"approvers", "ci", "principals"}

// stateRule is how a state keeps principals for its keys: pair finds a
// "key":"value" whose value could be a principal's name, and back a
// "key":"value" whose value is a handle, to read back; list finds a
// "key":["value",...] of strings, either way. back matches "name" too,
// which a principal's own events keep it under; that is accepted: what
// reads back is only a handle of a principal's row, which no other
// value of "name" can be, a colon being in no name. A rule with no keys
// of a kind has nil for its expressions.
type stateRule struct{ pair, back, list *lazyregexp.Regexp }

func newStateRule(keys, lists []string) stateRule {
	var r stateRule
	if len(keys) > 0 {
		k := strings.Join(keys, "|")
		r.pair = lazyregexp.New(`"(` + k + `)":"([a-z][a-z0-9._-]{0,63})"`)
		r.back = lazyregexp.New(`"(` + k + `)":"(u:[0-9a-f]{16})"`)
	}
	if len(lists) > 0 {
		// Strings with no escape alone: a principal's name and a handle
		// have none, and a list with any other string is no list of
		// principals' names.
		r.list = lazyregexp.New(`"(` + strings.Join(lists, "|") + `)":\[("[^"\\]*"(?:,"[^"\\]*")*)\]`)
	}
	return r
}

// listString is one string of a list a stateRule's list found.
var listString = lazyregexp.New(`"([^"\\]*)"`)

var (
	// liveState is what a new event keeps, and how every state reads.
	liveState = newStateRule(stateKeys, listKeys)
	// migrationState is what migrations 0009 and 0012 rewrite.
	migrationState = newStateRule(stateKeysAtMigration, nil)
	// migrationLists is what migrations 0010 and 0013 rewrite.
	migrationLists = newStateRule(nil, listKeysAtMigration)
)

// mapLists rewrites each string of each list r finds in s through f.
func (r stateRule) mapLists(s []byte, f func(string) string) []byte {
	if r.list == nil {
		return s
	}
	return r.list.ReplaceAllFunc(s, func(l []byte) []byte {
		sub := r.list.FindSubmatch(l)
		elems := sub[2]
		mapped := listString.ReplaceAllFunc(elems, func(q []byte) []byte {
			v := string(q[1 : len(q)-1])
			if to := f(v); to != v {
				return []byte(`"` + to + `"`)
			}
			return q
		})
		if string(mapped) == string(elems) {
			return l
		}
		return []byte(`"` + string(sub[1]) + `":[` + string(mapped) + `]`)
	})
}

// storedState is what an event keeps of a state s, compact JSON or "":
// each principal's name under a key of stateKeys, or in a list under a
// key of listKeys, becomes its handle, as stored does for the event's
// principal. The rest of s is kept byte for
// byte: a "key":"value" inside a string is escaped (\"), so text never
// matches.
func (m nameMap) storedState(s string) string { return m.storedStateBy(liveState, s) }

// storedStateBy is storedState under rule r.
func (m nameMap) storedStateBy(r stateRule, s string) string {
	if m.n == nil || s == "" {
		return s
	}
	if r.pair != nil {
		s = r.pair.ReplaceAllStringFunc(s, func(pair string) string {
			sub := r.pair.FindStringSubmatch(pair)
			if h := m.stored(sub[2]); h != sub[2] {
				return `"` + sub[1] + `":"` + h + `"`
			}
			return pair
		})
	}
	if r.list == nil {
		return s
	}
	return string(r.mapLists([]byte(s), m.stored))
}

// storedState is nameMap.storedState for a pending event's state, which
// jsonOrNull made: a string, or nil for NULL.
func (w *wtx) storedState(v any) any {
	if s, ok := v.(string); ok {
		return w.names.storedState(s)
	}
	return v
}

// shownState is a stored state as it reads: each handle under a key of
// stateKeys, or in a list under a key of listKeys, is its principal's
// name again. A handle anywhere else, such
// as a title someone made of one, is text, and reads as written.
func (m nameMap) shownState(b []byte) []byte {
	if m.n == nil || len(b) == 0 {
		return b
	}
	back := liveState.back
	b = back.ReplaceAllFunc(b, func(q []byte) []byte {
		sub := back.FindSubmatch(q)
		if name, ok := m.n.HandleName(string(sub[2])); ok {
			return []byte(`"` + string(sub[1]) + `":"` + name + `"`)
		}
		return q
	})
	return liveState.mapLists(b, m.shown)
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
