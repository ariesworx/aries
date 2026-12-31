package scripts_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/clienttest"
)

// modCache is the module cache go uses outside the tests, read before
// clienttest.Isolate gives HOME a temporary directory: a go command a test
// starts is given it, so that it reads, and fills, the real cache rather
// than one under the temporary home, which go writes read-only and which
// could then not be removed. Empty when go could not say.
var modCache string

// TestMain keeps every test here away from the real home directory and
// ssh-agent (clienttest): the operations skill's test runs aries's help
// in process, and aries is a client that could sign in.
func TestMain(m *testing.M) {
	if out, err := exec.Command("go", "env", "GOMODCACHE").Output(); err == nil {
		modCache = strings.TrimSpace(string(out))
	}
	restore := clienttest.Isolate()
	code := m.Run()
	restore()
	os.Exit(code)
}
