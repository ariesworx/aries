package gitlab

import (
	"os"
	"testing"

	"github.com/ariesworx/aries/internal/clienttest"
)

// TestMain keeps the git these tests start (the force-push rule's, over
// a real repository) from the configuration of whoever runs them.
func TestMain(m *testing.M) {
	restore := clienttest.IsolateGit()
	code := m.Run()
	restore()
	os.Exit(code)
}
