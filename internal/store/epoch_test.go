package store

import (
	"testing"
)

// validEpoch reports whether e has the form a log's epoch takes: 32
// lowercase hex digits.
func validEpoch(e string) bool {
	if len(e) != 32 {
		return false
	}
	for i := range len(e) {
		if c := e[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func TestEpochWrittenAtCreation(t *testing.T) {
	t.Parallel()
	a := openStore(t, newDSN(t), Options{})
	b := openStore(t, newDSN(t), Options{})
	ea, err := a.Epoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	eb, err := b.Epoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !validEpoch(ea) || !validEpoch(eb) {
		t.Fatalf("epochs %q and %q are not 32 lowercase hex digits", ea, eb)
	}
	if ea == eb {
		t.Errorf("two schemas made apart have the same epoch %q", ea)
	}
	// It is read, not made, by each call.
	again, err := a.Epoch(t.Context())
	if err != nil || again != ea {
		t.Errorf("second read = %q, %v; want %q", again, err, ea)
	}
}
