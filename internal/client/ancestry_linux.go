package client

import (
	"os"
	"strconv"
	"strings"
)

// ancestorReader reads a process from /proc: its comm and stat, and its
// cmdline when the walk asks for its arguments. A process /proc does
// not show (another PID namespace, hidepid) is an error, which stops
// the walk. Without hidepid, another user's comm, stat and cmdline are
// readable, and are matched as any other.
func ancestorReader() func(int) (ancestorProc, error) {
	return func(pid int) (ancestorProc, error) {
		st, err := readProc(pid)
		if err != nil {
			return ancestorProc{}, err
		}
		return ancestorProc{name: st.name, ppid: st.ppid, args: func() []string { return procArgs(pid) }}, nil
	}
}

// maxCmdline bounds what is read of a process's command line: enough
// for the first maxAncestorArgs arguments of a harness, its program
// and script paths.
const maxCmdline = 4 << 10

// procArgs is a process's arguments, from /proc/PID/cmdline, at most
// the first maxAncestorArgs; nil where it cannot be read. An argument
// cut at maxCmdline is kept as far as it was read.
func procArgs(pid int) []string {
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return nil
	}
	defer f.Close() //nolint:errcheck // read only
	buf := make([]byte, maxCmdline)
	n, _ := f.Read(buf)
	parts := strings.Split(strings.TrimRight(string(buf[:n]), "\x00"), "\x00")
	if len(parts) == 1 && parts[0] == "" {
		return nil
	}
	return parts[:min(len(parts), maxAncestorArgs)]
}
