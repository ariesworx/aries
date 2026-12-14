package client

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strings"
	"testing"
)

// procargs builds a kern.procargs2 buffer: argc, the path, its NUL,
// pad NULs, the arguments each with its NUL, and the environment.
func procargs(argc uint32, path string, pad int, args, env []string) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, argc)
	b.WriteString(path)
	b.WriteByte(0)
	b.Write(make([]byte, pad))
	for _, a := range append(slices.Clone(args), env...) {
		b.WriteString(a)
		b.WriteByte(0)
	}
	return b.Bytes()
}

// alignedPad is the padding the kernel adds after a path of n bytes.
func alignedPad(n int) int { return (procargsAlign - (n+1)%procargsAlign) % procargsAlign }

// parseProcargs2 reads macOS's kern.procargs2 for the walk. It is
// another process's memory, so a short, hostile or truncated buffer
// gives what it holds and no more (ar-p4dnz5v4).
func TestParseProcargs2(t *testing.T) {
	t.Parallel()
	claude := "/Users/alice/.local/bin/claude"
	node := "/usr/local/bin/node"
	tests := []struct {
		name string
		b    []byte
		want []string
	}{
		{"one argument", procargs(1, claude, alignedPad(len(claude)), []string{"claude"}, []string{"HOME=/Users/alice"}), []string{"claude"}},
		{"node and a script", procargs(3, node, alignedPad(len(node)), []string{"node", "/usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js", "-p"}, []string{"TERM=xterm"}),
			[]string{"node", "/usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js", "-p"}},
		{"a path that fills its area", procargs(1, "/bin/abc", alignedPad(len("/bin/abc")), []string{"abc"}, nil), []string{"abc"}},
		{"an empty argv[0] is taken for padding", procargs(2, node, alignedPad(len(node)), []string{"", "/opt/claude/cli.js"}, []string{"HOME=/"}),
			[]string{"/opt/claude/cli.js", "HOME=/"}},
		{"no padding", procargs(1, node, 0, []string{"node"}, nil), []string{"node"}},
		{"padding past the alignment", procargs(1, "/x", 20, []string{"claude"}, nil), []string{"claude"}},
		{"padding past the alignment, a longer path", procargs(2, node, alignedPad(len(node))+16, []string{"node", "cli.js"}, nil), []string{"node", "cli.js"}},
		{"argc past the arguments reads into the environment, at most 8",
			procargs(1<<31, node, alignedPad(len(node)), []string{"a", "b"}, []string{"E1=1", "E2=2", "E3=3", "E4=4", "E5=5", "E6=6", "E7=7"}),
			[]string{"a", "b", "E1=1", "E2=2", "E3=3", "E4=4", "E5=5", "E6=6"}},
		{"argc 0", procargs(0, node, alignedPad(len(node)), []string{"node"}, nil), nil},
		{"the last argument has no NUL", append(procargs(2, node, alignedPad(len(node)), []string{"node"}, nil), "trunc"...), []string{"node", "trunc"}},
		{"no NUL after the path", append(binary.LittleEndian.AppendUint32(nil, 1), "/usr/bin/node"...), nil},
		{"only argc", binary.LittleEndian.AppendUint32(nil, 3), nil},
		{"shorter than argc", []byte{1, 0}, nil},
		{"empty", nil, nil},
		{"a path and nothing after it", append(binary.LittleEndian.AppendUint32(nil, 3), "/bin/x\x00"...), nil},
	}
	for _, tc := range tests {
		if got := parseProcargs2(tc.b); !slices.Equal(got, tc.want) {
			t.Errorf("%s: parseProcargs2 = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// FuzzParseProcargs2 holds the parser to its bounds on any input: no
// panic, at most maxAncestorArgs arguments, and no more bytes than it
// was given.
func FuzzParseProcargs2(f *testing.F) {
	f.Add(procargs(2, "/usr/local/bin/node", 4, []string{"node", "cli.js"}, []string{"HOME=/"}))
	f.Add(procargs(1<<32-1, "/x", 0, []string{"", ""}, nil))
	f.Add([]byte{})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0})
	f.Add(append(binary.LittleEndian.AppendUint32(nil, 9), strings.Repeat("\x00", 40)...))
	f.Fuzz(func(t *testing.T, b []byte) {
		args := parseProcargs2(b)
		if len(args) > maxAncestorArgs {
			t.Fatalf("%d arguments, want at most %d", len(args), maxAncestorArgs)
		}
		n := 0
		for _, a := range args {
			n += len(a)
		}
		if n > len(b) {
			t.Fatalf("%d bytes of arguments from %d bytes", n, len(b))
		}
	})
}
