package server

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/handle"
)

// JournalPrincipals gives ariesd's journal the control store's
// principals, so that a name never seen as a field on this run is
// scrubbed from free text; a logger that is not ariesd's has none.
func TestJournalPrincipals(t *testing.T) {
	t.Parallel()
	buf := &syncBuffer{}
	log, err := NewLogger(buf, "debug", "json")
	if err != nil {
		t.Fatal(err)
	}
	BindJournalNamer(log, handle.KeyNamer(journalKey))
	tell := JournalPrincipals(log)
	if tell == nil {
		t.Fatal("JournalPrincipals of ariesd's logger is nil")
	}
	tell([]string{"carol"})
	log.Info("carol is disabled", "event", "request.done")
	if out := buf.String(); strings.Contains(out, "carol") || !strings.Contains(out, loggedPerson("carol")+" is disabled") {
		t.Fatalf("the line:\n%s", out)
	}
	if JournalPrincipals(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))) != nil || JournalPrincipals(nil) != nil {
		t.Error("JournalPrincipals of a logger that is not ariesd's is not nil")
	}
}
