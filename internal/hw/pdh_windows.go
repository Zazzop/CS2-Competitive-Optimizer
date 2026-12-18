package hw

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Counters samples Windows performance counters through PDH using
// *English* counter paths (PdhAddEnglishCounterW), so it works on every
// display language (Turkish included). Wildcard instances are supported.
type Counters interface {
	// Sample collects once and returns values keyed by "path" for
	// single-instance counters or "path|instance" for wildcard counters.
	Sample() (map[string]float64, error)
	Close()
}

// CounterOpener creates a Counters for the given English paths. It is a
// variable so tests and other packages can substitute a fake.
type CounterOpener func(paths []string) (Counters, error)

// OpenCounters is the real PDH implementation.
var OpenCounters CounterOpener = openPDH

var (
	modPdh                         = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQueryW              = modPdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounterW      = modPdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData        = modPdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterArrW = modPdh.NewProc("PdhGetFormattedCounterArrayW")
	procPdhCloseQuery              = modPdh.NewProc("PdhCloseQuery")
)

const (
	pdhFmtDouble   = 0x00000200
	pdhFmtNoCap100 = 0x00008000
	pdhMoreData    = 0x800007D2
	pdhCstatusOK   = 0x00000000
	pdhCstatusNew  = 0x00000001
)

type pdhQuery struct {
	mu       sync.Mutex
	h        uintptr
	counters map[string]uintptr
	primed   bool
}

func openPDH(paths []string) (Counters, error) {
	if err := procPdhOpenQueryW.Find(); err != nil {
		return nil, fmt.Errorf("pdh.dll unavailable: %w", err)
	}
	q := &pdhQuery{counters: map[string]uintptr{}}
	if r, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&q.h))); r != 0 {
		return nil, fmt.Errorf("PdhOpenQuery: 0x%x", r)
	}
	var errs []error
	for _, p := range paths {
		ptr, err := windows.UTF16PtrFromString(p)
		if err != nil {
			continue
		}
		var hc uintptr
		if r, _, _ := procPdhAddEnglishCounterW.Call(q.h, uintptr(unsafe.Pointer(ptr)), 0, uintptr(unsafe.Pointer(&hc))); r != 0 {
			errs = append(errs, fmt.Errorf("counter %s: 0x%x", p, r))
			continue
		}
		q.counters[p] = hc
	}
	if len(q.counters) == 0 {
		q.Close()
		return nil, fmt.Errorf("no performance counters available: %w", errors.Join(errs...))
	}
	return q, nil
}

// counterItem mirrors PDH_FMT_COUNTERVALUE_ITEM_W on 64-bit Windows.
type counterItem struct {
	Name    *uint16
	CStatus uint32
	_       uint32
	Value   float64
}

func (q *pdhQuery) Sample() (map[string]float64, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.primed {
		// Rate counters need two collections.
		procPdhCollectQueryData.Call(q.h)
		q.primed = true
		windows.SleepEx(250, false)
	}
	if r, _, _ := procPdhCollectQueryData.Call(q.h); r != 0 {
		return nil, fmt.Errorf("PdhCollectQueryData: 0x%x", r)
	}
	out := map[string]float64{}
	for path, hc := range q.counters {
		var size, count uint32
		r, _, _ := procPdhGetFormattedCounterArrW.Call(hc, pdhFmtDouble|pdhFmtNoCap100,
			uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
		if uint32(r) != pdhMoreData || size == 0 {
			continue
		}
		buf := make([]byte, size)
		r, _, _ = procPdhGetFormattedCounterArrW.Call(hc, pdhFmtDouble|pdhFmtNoCap100,
			uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
		if r != 0 {
			continue
		}
		items := unsafe.Slice((*counterItem)(unsafe.Pointer(&buf[0])), count)
		wildcard := containsWildcard(path)
		for _, it := range items {
			if it.CStatus != pdhCstatusOK && it.CStatus != pdhCstatusNew {
				continue
			}
			key := path
			if wildcard {
				key = path + "|" + windows.UTF16PtrToString(it.Name)
				out[key] += it.Value // duplicate instance names are summed
				continue
			}
			out[key] = it.Value
		}
	}
	return out, nil
}

func containsWildcard(p string) bool {
	for _, r := range p {
		if r == '*' {
			return true
		}
	}
	return false
}

func (q *pdhQuery) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.h != 0 {
		procPdhCloseQuery.Call(q.h)
		q.h = 0
	}
}

// FakeCounters is a scripted Counters for tests.
type FakeCounters struct {
	Samples []map[string]float64
	i       int
}

func (f *FakeCounters) Sample() (map[string]float64, error) {
	if len(f.Samples) == 0 {
		return nil, errors.New("fake counters: no samples")
	}
	s := f.Samples[min(f.i, len(f.Samples)-1)]
	f.i++
	return s, nil
}

func (f *FakeCounters) Close() {}
