//go:build unix

package gitx

import (
	"os/exec"
	"syscall"
)

// ownGroup starts cmd in a process group of its own and has the
// context's end kill the whole group: a transport git started (ssh,
// git-remote-https, upload-pack for a local path) dies with it rather
// than outliving ReadRemoteFile's bound.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
