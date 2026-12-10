//go:build darwin

package client

import (
	"os"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func stdGetppid() int { return os.Getppid() }

func platformBoot() string { return "0" }

func readProc(pid int) (procSnap, error) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return procSnap{}, err
	}
	start := strconv.FormatInt(k.Proc.P_starttime.Sec, 10) + "." + strconv.FormatInt(int64(k.Proc.P_starttime.Usec), 10)
	return procSnap{name: darwinComm(pid), ppid: int(k.Eproc.Ppid), start: start}, nil
}

// darwinComm is the process's command name. The kernel info has no
// command, and proc_pidpath needs cgo, which the release build does not
// use. ps is the name the shell walk needs; a failure leaves the name
// empty, and an empty name is not a shell, so the walk stops here.
func darwinComm(pid int) string {
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output() //nolint:gosec // a fixed program, the pid is an integer
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
