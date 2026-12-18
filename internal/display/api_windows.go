package display

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                           = windows.NewLazySystemDLL("user32.dll")
	procEnumDisplayDevicesW          = user32.NewProc("EnumDisplayDevicesW")
	procEnumDisplaySettingsExW       = user32.NewProc("EnumDisplaySettingsExW")
	procEnumDisplayMonitors          = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW              = user32.NewProc("GetMonitorInfoW")
	procSetThreadDpiAwarenessContext = user32.NewProc("SetThreadDpiAwarenessContext")
	shcore                           = windows.NewLazySystemDLL("shcore.dll")
	procGetDpiForMonitor             = shcore.NewProc("GetDpiForMonitor")
	dxva2                            = windows.NewLazySystemDLL("dxva2.dll")
	procGetNumberOfPhysicalMonitors  = dxva2.NewProc("GetNumberOfPhysicalMonitorsFromHMONITOR")
	procGetPhysicalMonitors          = dxva2.NewProc("GetPhysicalMonitorsFromHMONITOR")
	procGetVCPFeatureAndVCPReply     = dxva2.NewProc("GetVCPFeatureAndVCPFeatureReply")
	procDestroyPhysicalMonitors      = dxva2.NewProc("DestroyPhysicalMonitors")
	errNoDisplays                    = errors.New("no active displays reported by Windows")
)

const (
	enumCurrentSettings           = 0xFFFFFFFF // ENUM_CURRENT_SETTINGS
	displayAttachedToDesktop      = 0x00000001
	displayPrimaryDevice          = 0x00000004
	dpiAwarenessPerMonitorAwareV2 = ^uintptr(3) // (DPI_AWARENESS_CONTEXT)-4
)

// displayDevice mirrors DISPLAY_DEVICEW.
type displayDevice struct {
	Cb           uint32
	DeviceName   [32]uint16
	DeviceString [128]uint16
	StateFlags   uint32
	DeviceID     [128]uint16
	DeviceKey    [128]uint16
}

// devMode mirrors DEVMODEW (display variant), 220 bytes.
type devMode struct {
	DeviceName         [32]uint16
	SpecVersion        uint16
	DriverVersion      uint16
	Size               uint16
	DriverExtra        uint16
	Fields             uint32
	PositionX          int32
	PositionY          int32
	DisplayOrientation uint32
	DisplayFixedOutput uint32
	Color              int16
	Duplex             int16
	YResolution        int16
	TTOption           int16
	Collate            int16
	FormName           [32]uint16
	LogPixels          uint16
	BitsPerPel         uint32
	PelsWidth          uint32
	PelsHeight         uint32
	DisplayFlags       uint32
	DisplayFrequency   uint32
	ICMMethod          uint32
	ICMIntent          uint32
	MediaType          uint32
	DitherType         uint32
	Reserved1          uint32
	Reserved2          uint32
	PanningWidth       uint32
	PanningHeight      uint32
}

type monitorInfoEx struct {
	CbSize  uint32
	Monitor [4]int32
	Work    [4]int32
	Flags   uint32
	Device  [32]uint16
}

type winAPI struct{}

func modeOf(dm *devMode) Mode {
	return Mode{Width: int(dm.PelsWidth), Height: int(dm.PelsHeight), RefreshHz: int(dm.DisplayFrequency), BitsPerPixel: int(dm.BitsPerPel),
		Orientation: int(dm.DisplayOrientation), FixedOutput: int(dm.DisplayFixedOutput)}
}

// Displays enumerates attached displays with their modes (documented
// user32 APIs; read-only).
func (winAPI) Displays() ([]Display, error) {
	if err := procEnumDisplayDevicesW.Find(); err != nil {
		return nil, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if procSetThreadDpiAwarenessContext.Find() == nil {
		old, _, _ := procSetThreadDpiAwarenessContext.Call(dpiAwarenessPerMonitorAwareV2)
		if old != 0 {
			defer procSetThreadDpiAwarenessContext.Call(old)
		}
	}
	hmons := monitorHandles()
	var out []Display
	for i := uint32(0); i < 32; i++ {
		var ad displayDevice
		ad.Cb = uint32(unsafe.Sizeof(ad))
		if r, _, _ := procEnumDisplayDevicesW.Call(0, uintptr(i), uintptr(unsafe.Pointer(&ad)), 0); r == 0 {
			break
		}
		if ad.StateFlags&displayAttachedToDesktop == 0 {
			continue
		}
		d := Display{Device: windows.UTF16ToString(ad.DeviceName[:]), Adapter: windows.UTF16ToString(ad.DeviceString[:]),
			Primary: ad.StateFlags&displayPrimaryDevice != 0}
		// First monitor attached to this adapter output.
		var md displayDevice
		md.Cb = uint32(unsafe.Sizeof(md))
		if r, _, _ := procEnumDisplayDevicesW.Call(uintptr(unsafe.Pointer(&ad.DeviceName[0])), 0, uintptr(unsafe.Pointer(&md)), 0); r != 0 {
			d.MonitorName = windows.UTF16ToString(md.DeviceString[:])
			d.MonitorID = windows.UTF16ToString(md.DeviceID[:])
		}
		var dm devMode
		dm.Size = uint16(unsafe.Sizeof(dm))
		if r, _, _ := procEnumDisplaySettingsExW.Call(uintptr(unsafe.Pointer(&ad.DeviceName[0])), enumCurrentSettings, uintptr(unsafe.Pointer(&dm)), 0); r != 0 {
			d.Current = modeOf(&dm)
		}
		for m := uint32(0); m < 4096; m++ {
			var x devMode
			x.Size = uint16(unsafe.Sizeof(x))
			if r, _, _ := procEnumDisplaySettingsExW.Call(uintptr(unsafe.Pointer(&ad.DeviceName[0])), uintptr(m), uintptr(unsafe.Pointer(&x)), 0); r == 0 {
				break
			}
			d.Modes = append(d.Modes, modeOf(&x))
		}
		if h, ok := hmons[strings.ToUpper(d.Device)]; ok {
			d.hmon = h
			if procGetDpiForMonitor.Find() == nil {
				var dx, dy uint32
				if r, _, _ := procGetDpiForMonitor.Call(h, 0, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); r == 0 {
					d.DPI = int(dx)
				}
			}
		}
		out = append(out, d)
	}
	if len(out) == 0 {
		return nil, errNoDisplays
	}
	return out, nil
}

// The EnumDisplayMonitors callback is created once: Go never frees
// callbacks and limits a process to ~2000 of them (long-running menu).
var (
	monMu       sync.Mutex
	monTarget   map[string]uintptr
	monCallback = sync.OnceValue(func() uintptr {
		return windows.NewCallback(func(h, hdc, rect, lparam uintptr) uintptr {
			var mi monitorInfoEx
			mi.CbSize = uint32(unsafe.Sizeof(mi))
			if r, _, _ := procGetMonitorInfoW.Call(h, uintptr(unsafe.Pointer(&mi))); r != 0 && monTarget != nil {
				monTarget[strings.ToUpper(windows.UTF16ToString(mi.Device[:]))] = h
			}
			return 1
		})
	})
)

// monitorHandles maps \\.\DISPLAYn to HMONITOR.
func monitorHandles() map[string]uintptr {
	m := map[string]uintptr{}
	if procEnumDisplayMonitors.Find() != nil {
		return m
	}
	monMu.Lock()
	defer monMu.Unlock()
	monTarget = m
	procEnumDisplayMonitors.Call(0, 0, monCallback(), 0)
	monTarget = nil
	return m
}

type physicalMonitor struct {
	Handle      windows.Handle
	Description [128]uint16
}

// DDCProbe reads VCP 0x10 (luminance) over DDC/CI — read-only. It never
// writes VCP codes.
func (winAPI) DDCProbe(d Display) (string, error) {
	if d.hmon == 0 {
		return "", errors.New("no monitor handle")
	}
	if err := procGetNumberOfPhysicalMonitors.Find(); err != nil {
		return "", err
	}
	var n uint32
	if r, _, err := procGetNumberOfPhysicalMonitors.Call(d.hmon, uintptr(unsafe.Pointer(&n))); r == 0 || n == 0 {
		return "", fmt.Errorf("no physical monitor: %v", err)
	}
	pm := make([]physicalMonitor, n)
	if r, _, err := procGetPhysicalMonitors.Call(d.hmon, uintptr(n), uintptr(unsafe.Pointer(&pm[0]))); r == 0 {
		return "", fmt.Errorf("GetPhysicalMonitorsFromHMONITOR: %v", err)
	}
	defer procDestroyPhysicalMonitors.Call(uintptr(n), uintptr(unsafe.Pointer(&pm[0])))
	var typ, cur, max uint32
	if r, _, _ := procGetVCPFeatureAndVCPReply.Call(uintptr(pm[0].Handle), 0x10, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&cur)), uintptr(unsafe.Pointer(&max))); r == 0 {
		return "no DDC/CI reply (disabled in the monitor OSD, unsupported, or blocked by the cable/dock)", nil
	}
	return fmt.Sprintf("DDC/CI responds (brightness %d/%d)", cur, max), nil
}
