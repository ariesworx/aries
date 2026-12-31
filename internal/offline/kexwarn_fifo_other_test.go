//go:build !unix

package offline

import "testing"

// makeFIFO skips: there are no FIFOs to make here.
func makeFIFO(t *testing.T, _ string) {
	t.Helper()
	t.Skip("no FIFOs on this system")
}
