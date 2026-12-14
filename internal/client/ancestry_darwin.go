package client

import (
	"bytes"
	"encoding/binary"
	"errors"

	"golang.org/x/sys/unix"
)

// ancestorReader reads a process with sysctl: kern.proc.pid for its
// command name (p_comm) and parent, and kern.procargs2 for its
// arguments when the walk asks for them. A process sysctl refuses is an
// error, which stops the walk.
func ancestorReader() func(int) (ancestorProc, error) {
	return func(pid int) (ancestorProc, error) {
		k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if err != nil {
			return ancestorProc{}, err
		}
		if int(k.Proc.P_pid) != pid {
			return ancestorProc{}, errors.New("no such process")
		}
		return ancestorProc{name: unix.ByteSliceToString(k.Proc.P_comm[:]), ppid: int(k.Eproc.Ppid),
			args: func() []string { return darwinArgs(pid) }}, nil
	}
}

// darwinArgs is a process's arguments from kern.procargs2, at most the
// first eight; nil where they cannot be read, as for another user's
// process. The buffer is argc, the executable's path, NUL padding, then
// the arguments, each ending in a NUL; macOS is little-endian on both
// its architectures.
func darwinArgs(pid int) []string {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil
	}
	return parseProcargs2(b)
}

func parseProcargs2(b []byte) []string {
	if len(b) < 4 {
		return nil
	}
	argc := int(binary.LittleEndian.Uint32(b))
	b = b[4:]
	i := bytes.IndexByte(b, 0)
	if i < 0 {
		return nil
	}
	b = bytes.TrimLeft(b[i:], "\x00")
	var args []string
	for len(args) < min(argc, 8) && len(b) > 0 {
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
