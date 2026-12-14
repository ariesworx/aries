package guard

import (
	"os"
	"testing"

	"github.com/ariesworx/aries/internal/clienttest"
)

// TestMain keeps the git that tests start (a real linked worktree,
// TestHookOtherRepository) from the developer's git configuration.
func TestMain(m *testing.M) {
	restore := clienttest.IsolateGit()
	code := m.Run()
	restore()
	os.Exit(code)
}
