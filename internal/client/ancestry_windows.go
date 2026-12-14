package client

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ancestorReader reads processes from one toolhelp snapshot, taken
// here: each one's image name and parent. A process's command line,
// when the walk asks for it, comes from NtQueryInformationProcess
// (ProcessCommandLineInformation, Windows 8.1 and later). With no
// snapshot every read is an error, which stops the walk.
//
// A Windows parent id may be stale: once the parent exits, its id can
// be another process's. The walk then reads that process; it stops at
// its bound, and a harness it names would refuse cli, never grant it.
func ancestorReader() func(int) (ancestorProc, error) {
	type entry struct {
		name string
		ppid int
	}
	procs := map[int]entry{}
	if snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0); err == nil {
		var pe windows.ProcessEntry32
		pe.Size = uint32(unsafe.Sizeof(pe))
		for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
			procs[int(pe.ProcessID)] = entry{name: windows.UTF16ToString(pe.ExeFile[:]), ppid: int(pe.ParentProcessID)}
		}
		_ = windows.CloseHandle(snap)
	}
	return func(pid int) (ancestorProc, error) {
		e, ok := procs[pid]
		if !ok {
			return ancestorProc{}, errors.New("no such process")
		}
		return ancestorProc{name: e.name, ppid: e.ppid, args: func() []string { return windowsArgs(pid) }}, nil
	}
}

// maxCmdline bounds what is read of a process's command line.
const maxCmdline = 64 << 10

// windowsArgs is a process's command line split as Windows does, at
// most the first eight arguments; nil where it cannot be read, as for
// an elevated process.
func windowsArgs(pid int) []string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h) //nolint:errcheck // read only
	buf := make([]byte, 4096)
	var n uint32
	err = windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n)
	if err != nil && n > uint32(len(buf)) && n <= maxCmdline {
		buf = make([]byte, n)
		err = windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n)
	}
	if err != nil {
		return nil
	}
	u := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
	if u.Buffer == nil || u.Length == 0 {
		return nil
	}
	args, err := windows.DecomposeCommandLine(windows.UTF16ToString(unsafe.Slice(u.Buffer, u.Length/2)))
	if err != nil {
		return nil
	}
	return args[:min(len(args), 8)]
}
