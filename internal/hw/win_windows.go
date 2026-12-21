package hw

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modPowrprof                = windows.NewLazySystemDLL("powrprof.dll")
	procCallNtPowerInformation = modPowrprof.NewProc("CallNtPowerInformation")
)

// systemPowerCapabilities is POWER_INFORMATION_LEVEL SystemPowerCapabilities.
const systemPowerCapabilities = 4

// aoacOffset is the byte offset of SYSTEM_POWER_CAPABILITIES.AoAc (winnt.h):
// 15 BOOLEANs, 2 BYTEs (min/max throttle), FastSystemS4, Hiberboot,
// WakeAlarmPresent, then AoAc.
const aoacOffset = 20

// ModernStandby reports whether the platform uses S0 Low Power Idle
// ("Modern Standby", AoAc) via the documented CallNtPowerInformation API.
// On such systems Windows only allows Balanced-derived power plans.
func ModernStandby() (bool, error) {
	if err := procCallNtPowerInformation.Find(); err != nil {
		return false, err
	}
	var buf [128]byte // sizeof(SYSTEM_POWER_CAPABILITIES) is 76
	r, _, _ := procCallNtPowerInformation.Call(systemPowerCapabilities, 0, 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(76))
	if r != 0 {
		return false, fmt.Errorf("CallNtPowerInformation: NTSTATUS 0x%x", r)
	}
	return buf[aoacOffset] != 0, nil
}

// DisplayDevice is a hardware GPU adapter reported by DXGI.
type DisplayDevice struct {
	Name     string
	VendorID uint32
	DeviceID uint32
	SubSysID uint32
	VRAM     uint64 // DedicatedVideoMemory
	Software bool
}

var (
	modDXGI                = windows.NewLazySystemDLL("dxgi.dll")
	procCreateDXGIFactory1 = modDXGI.NewProc("CreateDXGIFactory1")
	iidIDXGIFactory1       = windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba,
		Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
)

// dxgiAdapterDesc1 mirrors DXGI_ADAPTER_DESC1 (64-bit).
type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	LuidLow               uint32
	LuidHigh              int32
	Flags                 uint32
}

const dxgiAdapterFlagSoftware = 2

// The directive keeps the variables behind the uintptr arguments on the heap:
// Go may move the stack during the call, and COM would write to the old place.
//
//go:uintptrescapes
func comCall(obj unsafe.Pointer, index int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, uintptr(index)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

// EnumDisplayAdapters lists GPU adapters through DXGI (milliseconds, unlike
// SetupDi/WMI which take 15+ s on some hybrid laptops). It also sees the
// render-only dGPU of Optimus laptops. Variable so tests can substitute it.
var EnumDisplayAdapters = func() ([]DisplayDevice, error) {
	if err := procCreateDXGIFactory1.Find(); err != nil {
		return nil, err
	}
	var factory unsafe.Pointer
	if hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory))); hr != 0 {
		return nil, fmt.Errorf("CreateDXGIFactory1: 0x%x", hr)
	}
	defer comCall(factory, 2) // Release
	var out []DisplayDevice
	for i := uintptr(0); i < 16; i++ {
		var adapter unsafe.Pointer
		if hr := comCall(factory, 12, i, uintptr(unsafe.Pointer(&adapter))); hr != 0 { // EnumAdapters1
			break // DXGI_ERROR_NOT_FOUND ends the list
		}
		var d dxgiAdapterDesc1
		hr := comCall(adapter, 10, uintptr(unsafe.Pointer(&d))) // GetDesc1
		comCall(adapter, 2)
		if hr != 0 {
			continue
		}
		out = append(out, DisplayDevice{Name: windows.UTF16ToString(d.Description[:]), VendorID: d.VendorID,
			DeviceID: d.DeviceID, SubSysID: d.SubSysID, VRAM: uint64(d.DedicatedVideoMemory),
			Software: d.Flags&dxgiAdapterFlagSoftware != 0 || d.VendorID == 0x1414})
	}
	return out, nil
}
