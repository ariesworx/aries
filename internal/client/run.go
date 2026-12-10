package client

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
)

// procSnap is one process the run walk read: its command name, parent
// and a start identity that does not change while it lives.
type procSnap struct {
	name  string
	ppid  int
	start string
}

// RunToken is a token for the agent run that started this process: the
// nearest ancestor that is not a shell, as a hash of its pid, its start
// and, on Linux, the boot. It is empty when that process cannot be
// named. It does not change for the life of this process.
//
// A shell command's parent is a new shell every time, so the walk skips
// shells and stops at the harness. Two agents are two processes, so two
// tokens. Two commands of one agent share the token, so a claim one
// takes is the next one's. The limit is a harness that runs every chat
// inside one process: those chats share the token. A hook that has the
// harness's own id stores it for the token (RunBound), and a cloud agent
// has its conversation id in the environment, so neither depends on the
// walk.
func RunToken() string {
	runOnce.Do(func() { runCached = processRun() })
	return runCached
}

var (
	runOnce   sync.Once
	runCached string
)

func processRun() string {
	boot := platformBoot()
	pid := osGetppid()
	for range 8 {
		if pid <= 1 {
			return ""
		}
		st, err := readProc(pid)
		if err != nil || st.start == "" || st.ppid <= 0 {
			return ""
		}
		if !shellCommand(st.name) {
			return hashRun(boot, pid, st.start)
		}
		pid = st.ppid
	}
	return ""
}

// osGetppid is os.Getppid, a variable so a test of the walk can stand
// in a parent. Production uses the process's parent.
var osGetppid = func() int { return stdGetppid() }

func hashRun(boot string, pid int, start string) string {
	h := sha256.New()
	h.Write([]byte(boot))
	h.Write([]byte{0})
	h.Write([]byte(strconv.Itoa(pid)))
	h.Write([]byte{0})
	h.Write([]byte(start))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// shellCommand reports whether name is a shell or a wrapper a command
// is started through, so the run walk looks past it. name may be a
// path or end in .exe.
func shellCommand(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.TrimSuffix(name, ".exe")
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	switch name {
	case "sh", "bash", "zsh", "dash", "fish", "ash", "ksh", "mksh", "csh", "tcsh",
		"pwsh", "powershell", "cmd", "busybox", "env", "nice", "nohup", "time",
		"su", "sudo", "doas":
		return true
	default:
		return false
	}
}
