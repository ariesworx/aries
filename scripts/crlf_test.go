package scripts_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A checkout with core.autocrlf=true ends each line of docs/ci.md and
// the workflows in "\r\n"; the tests that compare them read them as a
// checkout with "\n" would (ar-tpn57soh).
func TestFencedBlocksCRLF(t *testing.T) {
	t.Parallel()
	const lf = "# Guide\n\n1. The job:\n\n   ```yaml\n   name: aries-landed\n   on: push\n   ```\n\n```sh\naries land\n```\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	for _, lang := range []string{"yaml", "sh"} {
		want := fencedBlocks(lf, lang)
		if len(want) != 1 {
			t.Fatalf("fencedBlocks(LF, %s) = %q; want one block", lang, want)
		}
		if got := fencedBlocks(crlf, lang); !slices.Equal(got, want) {
			t.Errorf("fencedBlocks(CRLF, %s) = %q; want %q, as from LF", lang, got, want)
		}
	}

	path := filepath.Join(t.TempDir(), "ci.md")
	if err := os.WriteFile(path, []byte(crlf), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readLF(t, path); got != lf {
		t.Errorf("readLF of a CRLF file = %q; want %q", got, lf)
	}
}
