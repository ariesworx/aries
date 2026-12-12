package store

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
// Its zero value keeps names, as a store with no [Names] does.
type nameMap struct{ n Names }

// stored is what an event keeps for principal: its handle, or the name
// itself when it is [Reserved] or has no row (a server admin the config
// file names, a bd import's author), as the decisions of 12 Dec 2026
// have it.
func (m nameMap) stored(principal string) string {
	if m.n == nil || Reserved(principal) {
		return principal
	}
	if h, ok := m.n.Handle(principal); ok {
		return h
	}
	return principal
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

// forms is every value an event may keep for principal: its handle and
// its name. A filter matches both, since a name an event kept before
// its principal had a row stays a name.
func (m nameMap) forms(principal string) []string {
	if s := m.stored(principal); s != principal {
		return []string{s, principal}
	}
	return []string{principal}
}
