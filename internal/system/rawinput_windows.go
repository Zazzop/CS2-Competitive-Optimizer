//go:build windows

package system

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                      = windows.NewLazySystemDLL("user32.dll")
	procRegisterClassExW        = user32.NewProc("RegisterClassExW")
	procUnregisterClassW        = user32.NewProc("UnregisterClassW")
	procCreateWindowExW         = user32.NewProc("CreateWindowExW")
	procDefWindowProcW          = user32.NewProc("DefWindowProcW")
	procGetMessageW             = user32.NewProc("GetMessageW")
	procTranslateMessage        = user32.NewProc("TranslateMessage")
	procDispatchMessageW        = user32.NewProc("DispatchMessageW")
	procDestroyWindow           = user32.NewProc("DestroyWindow")
	procPostQuitMessage         = user32.NewProc("PostQuitMessage")
	procSetTimer                = user32.NewProc("SetTimer")
	procShowWindow              = user32.NewProc("ShowWindow")
	procSetForegroundWindow     = user32.NewProc("SetForegroundWindow")
	procRegisterRawInputDevices = user32.NewProc("RegisterRawInputDevices")
	procGetRawInputData         = user32.NewProc("GetRawInputData")
	procGetRawInputDeviceInfoW  = user32.NewProc("GetRawInputDeviceInfoW")
	procGetModuleHandleW        = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmDestroy       = 0x0002
	wmTimer         = 0x0113
	wmInput         = 0x00FF
	ridInput        = 0x10000003
	ridiDeviceName  = 0x20000007
	rimTypeMouse    = 0
	ridevRemove     = 0x00000001
	wsOverlappedWin = 0x00CF0000
	wsVisible       = 0x10000000
	cwUseDefault    = 0x80000000
	rawHeaderSize   = 24 // RAWINPUTHEADER on 64-bit
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      [2]int32
	Private uint32
}

type rawInputDevice struct {
	UsagePage uint16
	Usage     uint16
	Flags     uint32
	Target    uintptr
}

type recState struct {
	hwnd     uintptr
	start    time.Time
	seconds  int
	counts   map[uintptr][]int
	fg       []bool
	lastSec  int
	status   func(string)
	finished int // seconds index at which recording stopped
	lastDone int
}

var (
	recMu    sync.Mutex
	rec      *recState
	wndProcC uintptr
	cbOnce   sync.Once
)

func wndProc(hwnd, m, wparam, lparam uintptr) uintptr {
	s := rec
	switch uint32(m) {
	case wmInput:
		if s != nil {
			var size uint32 = 64
			var buf [64]byte
			r, _, _ := procGetRawInputData.Call(lparam, ridInput, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), rawHeaderSize)
			if int32(r) > 0 && *(*uint32)(unsafe.Pointer(&buf[0])) == rimTypeMouse {
				dev := *(*uintptr)(unsafe.Pointer(&buf[8]))
				dx := *(*int32)(unsafe.Pointer(&buf[rawHeaderSize+12]))
				dy := *(*int32)(unsafe.Pointer(&buf[rawHeaderSize+16]))
				if dx != 0 || dy != 0 {
					sec := int(time.Since(s.start) / time.Second)
					cs := s.counts[dev]
					for len(cs) <= sec {
						cs = append(cs, 0)
					}
					cs[sec]++
					s.counts[dev] = cs
				}
			}
		}
	case wmTimer:
		if s != nil {
			sec := int(time.Since(s.start) / time.Second)
			for len(s.fg) <= sec {
				s.fg = append(s.fg, true)
			}
			if windows.GetForegroundWindow() != windows.HWND(hwnd) {
				s.fg[sec] = false
			}
			if sec != s.lastSec {
				s.lastSec = sec
				done := goodSeconds(s, sec)
				if s.status != nil && (done != s.lastDone || sec%5 == 0) {
					s.status(fmt.Sprintf("%d/%d s recorded (window must stay in front; move the mouse)", done, s.seconds))
				}
				s.lastDone = done
				if done >= s.seconds+1 || sec > s.seconds+25 {
					s.finished = sec
					procDestroyWindow.Call(hwnd)
				}
			}
		}
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wparam, lparam)
	return r
}

// goodSeconds counts completed seconds with movement while in the foreground.
func goodSeconds(s *recState, upto int) int {
	n := 0
	for i := 0; i < upto && i < len(s.fg); i++ {
		if !s.fg[i] {
			continue
		}
		for _, cs := range s.counts {
			if i < len(cs) && cs[i] > 0 {
				n++
				break
			}
		}
	}
	return n
}

func deviceName(h uintptr) string {
	var size uint32
	procGetRawInputDeviceInfoW.Call(h, ridiDeviceName, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 || size > 4096 {
		return fmt.Sprintf("device 0x%X", h)
	}
	buf := make([]uint16, size)
	if r, _, _ := procGetRawInputDeviceInfoW.Call(h, ridiDeviceName, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); int32(r) <= 0 {
		return fmt.Sprintf("device 0x%X", h)
	}
	return windows.UTF16ToString(buf)
}

// recordRawInput opens a visible window, registers for mouse Raw Input on it
// (no RIDEV_INPUTSINK: background delivery is throttled by Windows 11) and
// counts movement reports per device per second.
func recordRawInput(seconds int, status func(string)) (RawCounts, error) {
	recMu.Lock()
	defer recMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cbOnce.Do(func() { wndProcC = windows.NewCallback(wndProc) })

	inst, _, _ := procGetModuleHandleW.Call(0)
	cls, _ := windows.UTF16PtrFromString("cs2optMouseTest")
	wc := wndClassEx{WndProc: wndProcC, Instance: inst, ClassName: cls, Background: 6 /* COLOR_WINDOW+1 */}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, e := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 && !errors.Is(e, windows.ERROR_CLASS_ALREADY_EXISTS) {
		return RawCounts{}, fmt.Errorf("RegisterClassEx: %v", e)
	}
	defer procUnregisterClassW.Call(uintptr(unsafe.Pointer(cls)), inst)
	title, _ := windows.UTF16PtrFromString("cs2opt mouse test — click here, then move the mouse fast in circles")
	hwnd, _, e := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)), wsOverlappedWin|wsVisible,
		cwUseDefault, cwUseDefault, 720, 240, 0, 0, inst, 0)
	if hwnd == 0 {
		return RawCounts{}, fmt.Errorf("CreateWindowEx: %v", e)
	}
	rec = &recState{hwnd: hwnd, start: time.Now(), seconds: seconds, counts: map[uintptr][]int{}, status: status}
	defer func() { rec = nil }()
	procShowWindow.Call(hwnd, 5)
	procSetForegroundWindow.Call(hwnd)
	rid := rawInputDevice{UsagePage: 0x01, Usage: 0x02, Target: hwnd}
	if r, _, e := procRegisterRawInputDevices.Call(uintptr(unsafe.Pointer(&rid)), 1, unsafe.Sizeof(rid)); r == 0 {
		procDestroyWindow.Call(hwnd)
		return RawCounts{}, fmt.Errorf("RegisterRawInputDevices: %v", e)
	}
	procSetTimer.Call(hwnd, 1, 50, 0)
	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	remove := rawInputDevice{UsagePage: 0x01, Usage: 0x02, Flags: ridevRemove}
	procRegisterRawInputDevices.Call(uintptr(unsafe.Pointer(&remove)), 1, unsafe.Sizeof(remove))

	s := rec
	end := s.finished
	if end == 0 {
		end = int(time.Since(s.start) / time.Second) // window closed by the user
	}
	out := RawCounts{Devices: map[string][]int{}}
	for i := 0; i < end && i < len(s.fg); i++ {
		out.Foreground = append(out.Foreground, s.fg[i])
	}
	for h, cs := range s.counts {
		if len(cs) > end {
			cs = cs[:end] // drop the partial last second
		}
		out.Devices[deviceName(h)] = cs
	}
	return out, nil
}
