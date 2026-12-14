package client

import (
	"bytes"
	"encoding/binary"
)

// maxAncestorArgs is how many of a process's arguments the walk reads.
const maxAncestorArgs = 8

// procargsAlign is the alignment of the arguments after the executable's
// path in macOS's kern.procargs2: the kernel pads the path's area with
// NULs to the process's pointer size (exec_extract_strings), 8 for
// every process macOS runs now.
const procargsAlign = 8

// parseProcargs2 reads the arguments, at most maxAncestorArgs, from a
// kern.procargs2 buffer: argc as a 32-bit little-endian integer (macOS
// is little-endian on both its architectures), the executable's path
// and its NUL, NUL padding, then the arguments, each ending in a NUL,
// then the environment, which it never reads. The arguments begin at
// the path's area rounded up to procargsAlign when only NULs come
// before it and an argument's first byte is there; otherwise, where
// the padding is shorter or longer than that, every NUL after the path
// is skipped, as Apple's ps does. So a padding of any length is read
// right, and an empty argv[0] at a longer padding is lost, shifting the
// rest by one, which costs at worst a harness not found. It is another
// process's memory:
// a buffer too short, with no NUL or an argc past what it holds gives
// what it holds, never more than its own bytes.
func parseProcargs2(b []byte) []string {
	if len(b) < 4 {
		return nil
	}
	argc := maxAncestorArgs
	if n := binary.LittleEndian.Uint32(b); n < maxAncestorArgs {
		argc = int(n)
	}
	b = b[4:]
	end := bytes.IndexByte(b, 0)
	if end < 0 {
		return nil
	}
	start := (end + procargsAlign) / procargsAlign * procargsAlign
	if start < len(b) && b[start] != 0 && len(bytes.Trim(b[end:start], "\x00")) == 0 {
		b = b[start:]
	} else {
		b = bytes.TrimLeft(b[end:], "\x00")
	}
	var args []string
	for len(args) < argc && len(b) > 0 {
		i := bytes.IndexByte(b, 0)
		if i < 0 {
			args = append(args, string(b))
			break
		}
		args = append(args, string(b[:i]))
		b = b[i+1:]
	}
	return args
}
