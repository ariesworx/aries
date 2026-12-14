package client

import (
	"errors"

	"golang.org/x/sys/unix"
)

// ancestorReader reads a process with sysctl: kern.proc.pid for its
// command name (p_comm) and parent, and kern.procargs2 for its
// arguments when the walk asks for them. A process sysctl refuses is an
// error, which stops the walk. kern.proc.pid answers for another user's
// process too, so its name is still matched where its arguments are
// refused.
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

// darwinArgs is a process's arguments from kern.procargs2
// (parseProcargs2); nil where they cannot be read, as for another
// user's process.
func darwinArgs(pid int) []string {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil
	}
	return parseProcargs2(b)
}
