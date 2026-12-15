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
	if log == nil || n == nil {
		return
	}
	h, ok := log.Handler().(*logs.Handler)
	if !ok {
		return
	}
	j, ok := h.Unwrap().(*handle.Journal)
	if !ok {
		return
	}
	j.SetNamer(n)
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
