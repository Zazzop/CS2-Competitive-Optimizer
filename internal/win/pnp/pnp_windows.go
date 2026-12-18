//go:build windows

package pnp

import (
	"errors"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modSetupAPI                 = windows.NewLazySystemDLL("setupapi.dll")
	procSetupDiGetDevicePropW   = modSetupAPI.NewProc("SetupDiGetDevicePropertyW")
	devpkeyDeviceParent         = windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID(guid("4340a6c5-93fa-4706-972c-7b648008a5a7")), PID: 8}
	devpkeyFriendly             = windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID(guid(devBase)), PID: 14}
	devpkeyDesc                 = windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID(guid(devBase)), PID: 2}
	devpkeyClass                = windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID(guid(devBase)), PID: 9}
	devpkeyService              = windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID(guid(devBase)), PID: 6}
	devpkeyHardwareIDs          = windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID(guid(devBase)), PID: 3}
	devpkeyCompatibleIDs        = windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID(guid(devBase)), PID: 4}
	devpkeyDeviceLastRemoval    = windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID(guid("83da6326-97a6-4088-9453-a1923f573b29")), PID: 103}
	errUnsupportedPropertyValue = errors.New("unsupported property")
)

func guid(s string) windows.GUID {
	g, err := windows.GUIDFromString("{" + s + "}")
	if err != nil {
		panic(err)
	}
	return g
}

const (
	devBase              = "a45c254e-df1c-4efd-8020-67d146a850e0"
	devpropTypeFiletime  = 0x00000010
	devpropTypeString    = 0x00000012
	devpropTypeStringLst = 0x00002012
)

func enumerate(all bool) ([]Device, error) {
	flags := windows.DIGCF_ALLCLASSES
	if !all {
		flags |= windows.DIGCF_PRESENT
	}
	set, err := windows.SetupDiGetClassDevsEx(nil, "", 0, flags, 0, "")
	if err != nil {
		return nil, err
	}
	defer set.Close()
	var out []Device
	for i := 0; ; i++ {
		data, err := set.EnumDeviceInfo(i)
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
				break
			}
			continue
		}
		id, err := set.DeviceInstanceID(data)
		if err != nil {
			continue
		}
		d := Device{InstanceID: id}
		// DEVPKEY-based reads are much faster than SPDRP registry reads.
		d.Class = firstString(prop(set, data, &devpkeyClass))
		d.Name = firstString(prop(set, data, &devpkeyFriendly))
		// Reading DeviceDesc of a powered-down hybrid-graphics GPU wakes it
		// from D3cold (measured: ~8-10 s on an Optimus laptop). Display
		// adapters are irrelevant to the USB/ghost features, so skip them.
		if d.Name == "" && !strings.EqualFold(d.Class, "Display") {
			d.Name = firstString(prop(set, data, &devpkeyDesc))
		}
		d.Service = firstString(prop(set, data, &devpkeyService))
		d.HardwareIDs = prop(set, data, &devpkeyHardwareIDs)
		d.CompatibleIDs = prop(set, data, &devpkeyCompatibleIDs)
		d.Parent = firstString(prop(set, data, &devpkeyDeviceParent))
		var st, prob uint32
		d.Present = windows.CM_Get_DevNode_Status(&st, &prob, data.DevInst, 0) == nil
		if !d.Present {
			if t, err := propFiletime(set, data, &devpkeyDeviceLastRemoval); err == nil {
				d.LastRemoval = t
			}
		}
		out = append(out, d)
	}
	return out, nil
}

func firstString(ss []string) string {
	if len(ss) > 0 {
		return ss[0]
	}
	return ""
}

// prop reads a string or string-list device property (nil if absent).
func prop(set windows.DevInfo, data *windows.DevInfoData, key *windows.DEVPROPKEY) []string {
	if procSetupDiGetDevicePropW.Find() != nil {
		return nil
	}
	buf := make([]byte, 512)
	for tries := 0; tries < 3; tries++ {
		var typ, req uint32
		r, _, e := procSetupDiGetDevicePropW.Call(uintptr(set), uintptr(unsafe.Pointer(data)), uintptr(unsafe.Pointer(key)),
			uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&req)), 0)
		if r == 0 {
			if errors.Is(e, windows.ERROR_INSUFFICIENT_BUFFER) && req > uint32(len(buf)) {
				buf = make([]byte, req)
				continue
			}
			return nil
		}
		if typ != devpropTypeString && typ != devpropTypeStringLst {
			return nil
		}
		u := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[0])), int(req)/2)
		var out []string
		start := 0
		for i, c := range u {
			if c == 0 {
				if i > start {
					out = append(out, windows.UTF16ToString(u[start:i]))
				}
				start = i + 1
			}
		}
		return out
	}
	return nil
}

func propFiletime(set windows.DevInfo, data *windows.DevInfoData, key *windows.DEVPROPKEY) (time.Time, error) {
	if err := procSetupDiGetDevicePropW.Find(); err != nil {
		return time.Time{}, err
	}
	var typ uint32
	var ft windows.Filetime
	var req uint32
	r, _, e := procSetupDiGetDevicePropW.Call(uintptr(set), uintptr(unsafe.Pointer(data)), uintptr(unsafe.Pointer(key)),
		uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&ft)), unsafe.Sizeof(ft), uintptr(unsafe.Pointer(&req)), 0)
	if r == 0 {
		return time.Time{}, e
	}
	if typ != devpropTypeFiletime {
		return time.Time{}, errUnsupportedPropertyValue
	}
	return time.Unix(0, ft.Nanoseconds()), nil
}
