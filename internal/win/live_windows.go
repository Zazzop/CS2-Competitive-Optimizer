//go:build windows

package win

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                    = windows.NewLazySystemDLL("user32.dll")
	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
)

const (
	spiSetMouse       = 0x0004
	spiGetFilterKeys  = 0x0032
	spiSetFilterKeys  = 0x0033
	spiGetToggleKeys  = 0x0034
	spiSetToggleKeys  = 0x0035
	spiGetStickyKeys  = 0x003A
	spiSetStickyKeys  = 0x003B
	spifSendChange    = 0x0002
	hotkeyActiveFlags = 0x00000004 // SKF_/FKF_/TKF_HOTKEYACTIVE
)

type stickyKeys struct{ Size, Flags uint32 }
type filterKeys struct {
	Size, Flags                     uint32
	WaitMSec, DelayMSec, RepeatMSec uint32
	BounceMSec                      uint32
}

// spiLive applies already-written registry values to the running session
// with SystemParametersInfoW. SPIF_UPDATEINIFILE is deliberately NOT set:
// the registry was written (and journaled) by the tweak engine, so the SPI
// call must not create untracked registry writes.
type spiLive struct{}

func spi(action, param uint32, pv unsafe.Pointer) error {
	r, _, e := procSystemParametersInfoW.Call(uintptr(action), uintptr(param), uintptr(pv), spifSendChange)
	if r == 0 {
		return fmt.Errorf("SystemParametersInfo(0x%x): %v", action, e)
	}
	return nil
}

func (spiLive) Apply(id string) error {
	switch id {
	case "mouse-acceleration-off":
		v := [3]int32{0, 0, 0} // threshold1, threshold2, acceleration
		return spi(spiSetMouse, 0, unsafe.Pointer(&v[0]))
	case "sticky-keys-hotkey-off", "toggle-keys-hotkey-off":
		get, set := uint32(spiGetStickyKeys), uint32(spiSetStickyKeys)
		if id == "toggle-keys-hotkey-off" {
			get, set = spiGetToggleKeys, spiSetToggleKeys
		}
		s := stickyKeys{Size: uint32(unsafe.Sizeof(stickyKeys{}))}
		if err := spi(get, s.Size, unsafe.Pointer(&s)); err != nil {
			return err
		}
		s.Flags &^= hotkeyActiveFlags
		return spi(set, s.Size, unsafe.Pointer(&s))
	case "filter-keys-hotkey-off":
		f := filterKeys{Size: uint32(unsafe.Sizeof(filterKeys{}))}
		if err := spi(spiGetFilterKeys, f.Size, unsafe.Pointer(&f)); err != nil {
			return err
		}
		f.Flags &^= hotkeyActiveFlags
		return spi(spiSetFilterKeys, f.Size, unsafe.Pointer(&f))
	}
	return nil // other tweaks need no live push
}
