//go:build windows

package system

import (
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Zazzop/cs2opt/internal/core"
)

var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	procGetProcessIoCounters  = kernel32.NewProc("GetProcessIoCounters")
	procK32GetProcessMemInfo  = kernel32.NewProc("K32GetProcessMemoryInfo")
	procGetProcessAffinityMsk = kernel32.NewProc("GetProcessAffinityMask")
	procSetProcessAffinityMsk = kernel32.NewProc("SetProcessAffinityMask")

	modPdh                       = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQueryW            = modPdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounterW    = modPdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData      = modPdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterAr = modPdh.NewProc("PdhGetFormattedCounterArrayW")
	procPdhCloseQuery            = modPdh.NewProc("PdhCloseQuery")
)

type winSampler struct{}

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

// Snapshot opens every process with PROCESS_QUERY_LIMITED_INFORMATION only:
// never VM_READ or more (anti-cheat products watch handles to the game).
func (winSampler) Snapshot() ([]RawProc, error) {
	ps, err := core.ListProcesses()
	if err != nil {
		return nil, err
	}
	out := make([]RawProc, 0, len(ps))
	for _, p := range ps {
		r := RawProc{PID: p.PID, Name: p.Name}
		if p.PID == 0 {
			out = append(out, r)
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, p.PID)
		if err != nil {
			out = append(out, r)
			continue
		}
		r.Access = true
		var c, e, k, u windows.Filetime
		if windows.GetProcessTimes(h, &c, &e, &k, &u) == nil {
			r.CPU100ns = uint64(k.HighDateTime)<<32 | uint64(k.LowDateTime) + uint64(u.HighDateTime)<<32 | uint64(u.LowDateTime)
		}
		var mc processMemoryCounters
		mc.CB = uint32(unsafe.Sizeof(mc))
		if r1, _, _ := procK32GetProcessMemInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&mc)), uintptr(mc.CB)); r1 != 0 {
			r.WorkingSet, r.Private = uint64(mc.WorkingSetSize), uint64(mc.PrivateUsage)
		}
		var io windows.IO_COUNTERS
		if r1, _, _ := procGetProcessIoCounters.Call(uintptr(h), uintptr(unsafe.Pointer(&io))); r1 != 0 {
			r.IOBytes = io.ReadTransferCount + io.WriteTransferCount + io.OtherTransferCount
		}
		if pc, err := windows.GetPriorityClass(h); err == nil {
			r.Priority = pc
		}
		var pm, sm uintptr
		if r1, _, _ := procGetProcessAffinityMsk.Call(uintptr(h), uintptr(unsafe.Pointer(&pm)), uintptr(unsafe.Pointer(&sm))); r1 != 0 {
			r.Affinity = uint64(pm)
		}
		buf := make([]uint16, windows.MAX_LONG_PATH)
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
			r.Path = windows.UTF16ToString(buf[:n])
		}
		windows.CloseHandle(h)
		out = append(out, r)
	}
	return out, nil
}

type winControl struct{}

func (winControl) SetPriority(pid uint32, class uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_INFORMATION|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("open process %d: %w (an anti-cheat may protect it; use --persist instead)", pid, err)
	}
	defer windows.CloseHandle(h)
	return windows.SetPriorityClass(h, class)
}

func (winControl) SetAffinity(pid uint32, mask uint64) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_INFORMATION|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(h)
	if r1, _, e := procSetProcessAffinityMsk.Call(uintptr(h), uintptr(mask)); r1 == 0 {
		return e
	}
	return nil
}

// ------------------------------------------------------------ GPU (PDH)

const (
	pdhFmtDouble   = 0x00000200
	pdhFmtNoCap100 = 0x00008000
	pdhMoreData    = 0x800007D2
)

type pdhItem struct {
	Name    *uint16
	CStatus uint32
	_       uint32
	Value   float64
}

type pdhGPU struct {
	mu      sync.Mutex
	q, ctr  uintptr
	primed  bool
	lastErr error
}

// newGPUCounter uses the English counter path (PdhAddEnglishCounterW), so it
// works on every display language; wildcard instances are read as an array.
func newGPUCounter() (GPUCounter, error) {
	if err := procPdhOpenQueryW.Find(); err != nil {
		return nil, err
	}
	g := &pdhGPU{}
	if r, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&g.q))); r != 0 {
		return nil, fmt.Errorf("PdhOpenQuery: 0x%x", r)
	}
	path, _ := windows.UTF16PtrFromString(`\GPU Engine(*)\Utilization Percentage`)
	if r, _, _ := procPdhAddEnglishCounterW.Call(g.q, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&g.ctr))); r != 0 {
		procPdhCloseQuery.Call(g.q)
		return nil, fmt.Errorf("GPU Engine counter unavailable: 0x%x", r)
	}
	procPdhCollectQueryData.Call(g.q)
	return g, nil
}

// Sample returns GPU utilisation per PID (max over engine types of the
// per-engine-type sum, like Task Manager). Needs a prior collection.
func (g *pdhGPU) Sample() (map[uint32]float64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r, _, _ := procPdhCollectQueryData.Call(g.q); r != 0 {
		return nil, fmt.Errorf("PdhCollectQueryData: 0x%x", r)
	}
	var size, count uint32
	r, _, _ := procPdhGetFormattedCounterAr.Call(g.ctr, pdhFmtDouble|pdhFmtNoCap100, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if uint32(r) != pdhMoreData || size == 0 {
		return map[uint32]float64{}, nil
	}
	buf := make([]byte, size)
	r, _, _ = procPdhGetFormattedCounterAr.Call(g.ctr, pdhFmtDouble|pdhFmtNoCap100, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
	if r != 0 {
		return nil, fmt.Errorf("PdhGetFormattedCounterArray: 0x%x", r)
	}
	items := unsafe.Slice((*pdhItem)(unsafe.Pointer(&buf[0])), count)
	var samples []GPUSample
	for _, it := range items {
		if it.CStatus > 1 {
			continue
		}
		samples = append(samples, GPUSample{Instance: windows.UTF16PtrToString(it.Name), Value: it.Value})
	}
	return AggregateGPU(samples), nil
}

func (g *pdhGPU) Close() { procPdhCloseQuery.Call(g.q) }
