package client

import (
	"bytes"
	"os"
	"strconv"
	"strings"
)

func stdGetppid() int { return os.Getppid() }

func platformBoot() string {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "0"
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "0"
	}
	return s
}

func readProc(pid int) (procSnap, error) {
	comm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return procSnap{}, err
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procSnap{}, err
	}
	ppid, start, err := parseStat(b)
	if err != nil {
		return procSnap{}, err
	}
	return procSnap{name: strings.TrimRight(string(comm), "\n"), ppid: ppid, start: strconv.FormatUint(start, 10)}, nil
}

// parseStat reads ppid and starttime from a /proc/pid/stat line. The
// command name is in parentheses and may itself contain spaces and
// parentheses; the last ')' ends it. starttime is field 22.
func parseStat(b []byte) (ppid int, start uint64, err error) {
	end := bytes.LastIndexByte(b, ')')
	if end < 0 || end+2 >= len(b) {
		return 0, 0, errStat
	}
	fields := strings.Fields(string(b[end+2:]))
	// fields[0] is state, field 3 of the line. ppid is field 4, so
	// index 1. starttime is field 22, so index 19.
	if len(fields) < 20 {
		return 0, 0, errStat
	}
	ppid, err = strconv.Atoi(fields[1])
	if err != nil {
		return 0, 0, errStat
	}
	start, err = strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, 0, errStat
	}
	return ppid, start, nil
}

var errStat = errString("stat")

type errString string

func (e errString) Error() string { return string(e) }
