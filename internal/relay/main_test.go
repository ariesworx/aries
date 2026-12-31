package relay

import (
	"os"
	"testing"

	"github.com/ariesworx/aries/internal/clienttest"
)

func TestMain(m *testing.M) {
	// The relay dials with the client: no test here reads the real
	// ~/.ssh or ssh-agent.
	restore := clienttest.Isolate()
	code := m.Run()
	restore()
	os.Exit(code)
}
