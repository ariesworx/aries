//go:build windows

package client

import (
	"os"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

func stdGetppid() int { return os.Getppid() }

func platformBoot() string { return "0" }

func readProc(pid int) (procSnap, error) {
	name, ppid, err := windowsParent(pid)
	if err != nil {
		return procSnap{}, err
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return procSnap{}, err
	}
	defer windows.CloseHandle(h)
	var create, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &create, &exit, &kernel, &user); err != nil {
		return procSnap{}, err
	}
	return procSnap{name: name, ppid: ppid, start: strconv.FormatInt(create.Nanoseconds(), 10)}, nil
}

func windowsParent(pid int) (name string, ppid int, err error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return "", 0, err
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err = windows.Process32First(snap, &pe); err != nil {
		return "", 0, err
	}
	for {
		if pe.ProcessID == uint32(pid) {
			return windows.UTF16ToString(pe.ExeFile[:]), int(pe.ParentProcessID), nil
		}
		if err = windows.Process32Next(snap, &pe); err != nil {
			return "", 0, err
		}
	}
}
