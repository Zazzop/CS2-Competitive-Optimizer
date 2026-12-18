package core

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Proc is a minimal process descriptor.
type Proc struct {
	PID     uint32 `json:"pid"`
	PPID    uint32 `json:"ppid"`
	Name    string `json:"name"`
	Threads uint32 `json:"threads"`
}

// ProcessLister enumerates processes (fakeable in tests).
type ProcessLister func() ([]Proc, error)

// ListProcesses uses a Toolhelp snapshot (no admin, locale independent).
func ListProcesses() ([]Proc, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []Proc
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		out = append(out, Proc{PID: e.ProcessID, PPID: e.ParentProcessID,
			Name: windows.UTF16ToString(e.ExeFile[:]), Threads: e.Threads})
	}
	return out, nil
}

// FindProcess returns processes whose image name equals name (case-insensitive).
func FindProcess(list ProcessLister, name string) []Proc {
	if list == nil {
		list = ListProcesses
	}
	ps, err := list()
	if err != nil {
		return nil
	}
	var out []Proc
	for _, p := range ps {
		if strings.EqualFold(p.Name, name) {
			out = append(out, p)
		}
	}
	return out
}
