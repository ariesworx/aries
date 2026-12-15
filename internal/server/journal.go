package server

import (
	"log/slog"

	"github.com/ariesworx/aries/internal/handle"
	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/telemetry"
)

// BindJournal makes log, a logger from [NewLogger], write the same
// handles tel uses for spans and exported records. A nil tel, or a
// logger that is not ariesd's, changes nothing.
func BindJournal(log *slog.Logger, tel *telemetry.Telemetry) {
	if tel == nil {
		return
	}
	BindJournalNamer(log, telNames{tel})
}

// BindJournalNamer is [BindJournal] for a namer the caller holds, which
// a test uses when the server exports no telemetry.
func BindJournalNamer(log *slog.Logger, n handle.Namer) {
	if n == nil {
		return
	}
	if j := journalOf(log); j != nil {
		j.SetNamer(n)
	}
}

// JournalPrincipals is what tells log, a logger from [NewLogger], the
// control store's principals, for store.ControlOptions.Principals: its
// journal then scrubs every one of them from free text, seen as a field
// in this process or not. It is nil for a logger that is not ariesd's.
func JournalPrincipals(log *slog.Logger) func(names []string) {
	j := journalOf(log)
	if j == nil {
		return nil
	}
	return j.SetPrincipals
}

// journalOf is the journal behind log, or nil when log is not ariesd's.
func journalOf(log *slog.Logger) *handle.Journal {
	if log == nil {
		return nil
	}
	h, ok := log.Handler().(*logs.Handler)
	if !ok {
		return nil
	}
	j, _ := h.Unwrap().(*handle.Journal)
	return j
}

// telNames is the server's key, as the journal's namer.
type telNames struct{ t *telemetry.Telemetry }

func (n telNames) Principal(name string) (handle.Handle, bool) {
	return n.t.PrincipalHandle(name)
}

func (n telNames) Session(id string) (handle.Handle, bool) {
	return n.t.SessionHandle(id)
}

func (n telNames) TrustRule(name string) (handle.Handle, bool) {
	return n.t.TrustRuleHandle(name)
}
