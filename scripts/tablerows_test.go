package scripts_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fusedTableRows returns the 1-based lines of b where a table row's
// closing | is joined to the next row's opening | ("… || …"), which
// GitHub and the docs site render as one row, losing the second. Fenced
// and inline code are skipped, so a || in a shell example or a regex is
// not a fused row; so is an escaped \|.
func fusedTableRows(b []byte) []int {
	var out []int
	inFence := false
	var fenceMark byte
	for i, line := range bytes.Split(b, []byte("\n")) {
		s := bytes.TrimLeft(line, " \t")
		if len(s) >= 3 && (s[0] == '`' || s[0] == '~') && (!inFence || s[0] == fenceMark) &&
			bytes.HasPrefix(s, bytes.Repeat(s[:1], 3)) {
			inFence, fenceMark = !inFence, s[0]
			continue
		}
		if inFence || !bytes.HasPrefix(s, []byte("|")) {
			continue
		}
		code := stripInlineCode(s)
		for j := bytes.Index(code, []byte("||")); j >= 0; j = bytes.Index(code, []byte("||")) {
			if j == 0 || code[j-1] != '\\' {
				out = append(out, i+1)
				break
			}
			code = code[j+2:]
		}
	}
	return out
}

func TestFusedTableRows(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want []int
	}{
		{"rows apart", "| a | b |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |\n", nil},
		{"fused", "| a | b |\n|---|---|\n| 1 | 2 || 3 | 4 |\n", []int{3}},
		{"in inline code", "| a | b |\n|---|---|\n| `x || y` | 2 |\n", nil},
		{"in a fence", "```sh\n| a || b |\n```\n", nil},
		{"in a tilde fence", "~~~\n| a || b |\n~~~\n", nil},
		{"escaped pipe", "| a | b |\n|---|---|\n| x \\|| 2 |\n", nil},
		{"prose", "run a || b\n", nil},
		{"after a fence", "```\nx\n```\n| 1 || 2 |\n", []int{4}},
	}
	for _, tc := range cases {
		got := fusedTableRows([]byte(tc.in))
		if len(got) != len(tc.want) || (len(got) > 0 && got[0] != tc.want[0]) {
			t.Errorf("%s: fusedTableRows = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Every tracked Markdown file of the repository.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	cmd := exec.CommandContext(t.Context(), "git", "ls-files", "-z", "*.md")
	cmd.Dir = ".."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	for _, f := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(f))) //nolint:gosec // a file git tracks in this repository
		if err != nil {
			t.Errorf("read %s: %v", f, err)
			continue
		}
		for _, n := range fusedTableRows(b) {
			t.Errorf("%s:%d: two table rows on one line (|| between them); put the second on a line of its own", f, n)
		}
	}
}
