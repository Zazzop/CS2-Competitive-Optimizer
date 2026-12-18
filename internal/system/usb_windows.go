//go:build windows

package system

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modPowrprof            = windows.NewLazySystemDLL("powrprof.dll")
	procPowerGetActive     = modPowrprof.NewProc("PowerGetActiveScheme")
	procPowerReadACValueIx = modPowrprof.NewProc("PowerReadACValueIndex")
	procPowerReadDCValueIx = modPowrprof.NewProc("PowerReadDCValueIndex")
	usbSubgroup            = mustGUID("{2a737441-1930-4402-8d77-b2bebba308a3}")
	usbSelectiveSuspend    = mustGUID("{48e6b7a6-50f5-4782-a5d4-53bb8f07e226}")
)

func mustGUID(s string) windows.GUID {
	g, err := windows.GUIDFromString(s)
	if err != nil {
		panic(err)
	}
	return g
}

// readSelectiveSuspend is read-only: cs2opt never changes the power plan here.
func readSelectiveSuspend() (ac, dc uint32, err error) {
	if err := procPowerGetActive.Find(); err != nil {
		return 0, 0, err
	}
	var scheme *windows.GUID
	if r, _, _ := procPowerGetActive.Call(0, uintptr(unsafe.Pointer(&scheme))); r != 0 {
		return 0, 0, fmt.Errorf("PowerGetActiveScheme: %d", r)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(scheme)))
	if r, _, _ := procPowerReadACValueIx.Call(0, uintptr(unsafe.Pointer(scheme)), uintptr(unsafe.Pointer(&usbSubgroup)),
		uintptr(unsafe.Pointer(&usbSelectiveSuspend)), uintptr(unsafe.Pointer(&ac))); r != 0 {
		return 0, 0, fmt.Errorf("PowerReadACValueIndex: %d", r)
	}
	if r, _, _ := procPowerReadDCValueIx.Call(0, uintptr(unsafe.Pointer(scheme)), uintptr(unsafe.Pointer(&usbSubgroup)),
		uintptr(unsafe.Pointer(&usbSelectiveSuspend)), uintptr(unsafe.Pointer(&dc))); r != 0 {
		return ac, 0, fmt.Errorf("PowerReadDCValueIndex: %d", r)
	}
	return ac, dc, nil
}
