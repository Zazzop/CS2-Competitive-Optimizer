package netx

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Win32 bindings. Everything here is read-only: ICMP echo (IcmpSendEcho2
// needs no administrator rights, unlike raw sockets), route lookup and
// Wi-Fi connection attributes.

var (
	iphlpapi            = windows.NewLazySystemDLL("iphlpapi.dll")
	procIcmpCreateFile  = iphlpapi.NewProc("IcmpCreateFile")
	procIcmpCloseHandle = iphlpapi.NewProc("IcmpCloseHandle")
	procIcmpSendEcho2   = iphlpapi.NewProc("IcmpSendEcho2")
	procGetBestRoute2   = iphlpapi.NewProc("GetBestRoute2")

	wlanapi                = windows.NewLazySystemDLL("wlanapi.dll")
	procWlanOpenHandle     = wlanapi.NewProc("WlanOpenHandle")
	procWlanCloseHandle    = wlanapi.NewProc("WlanCloseHandle")
	procWlanEnumInterfaces = wlanapi.NewProc("WlanEnumInterfaces")
	procWlanQueryInterface = wlanapi.NewProc("WlanQueryInterface")
	procWlanFreeMemory     = wlanapi.NewProc("WlanFreeMemory")
)

// IP_STATUS codes (ipexport.h).
const (
	ipSuccess            = 0
	ipDestNetUnreachable = 11002
	ipDestHostUnreach    = 11003
	ipReqTimedOut        = 11010
	ipTTLExpiredTransit  = 11013
	ipTTLExpiredReassem  = 11014
)

// ipOptionInformation mirrors IP_OPTION_INFORMATION (x64 layout: 16 bytes).
type ipOptionInformation struct {
	TTL         uint8
	TOS         uint8
	Flags       uint8
	OptionsSize uint8
	_           [4]byte
	OptionsData uintptr
}

// icmpEchoReplySize is sizeof(ICMP_ECHO_REPLY) on x64.
const icmpEchoReplySize = 40

type winPinger struct {
	once sync.Once
	h    uintptr
	err  error
}

func newWinPinger() *winPinger { return &winPinger{} }

func (p *winPinger) handle() (uintptr, error) {
	p.once.Do(func() {
		if err := procIcmpCreateFile.Find(); err != nil {
			p.err = err
			return
		}
		h, _, err := procIcmpCreateFile.Call()
		if h == uintptr(windows.InvalidHandle) || h == 0 {
			p.err = fmt.Errorf("IcmpCreateFile: %v", err)
			return
		}
		p.h = h
	})
	return p.h, p.err
}

// Ping sends one echo request. The handle is shared; IcmpSendEcho2 is
// thread-safe for synchronous calls on one handle.
func (p *winPinger) Ping(ctx context.Context, dst netip.Addr, o PingOpts) Reply {
	if !dst.Is4() {
		return Reply{Err: "only IPv4 targets are supported"}
	}
	if err := ctx.Err(); err != nil {
		return Reply{Err: err.Error()}
	}
	h, err := p.handle()
	if err != nil {
		return Reply{Err: err.Error()}
	}
	size := o.Size
	if size <= 0 {
		size = 32
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = time.Second
	}
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte('a' + i%23)
	}
	// Room for the reply struct, the echoed payload, an ICMP error's quoted
	// IP header + 8 bytes, and slack (documented minimum is +8).
	buf := make([]byte, icmpEchoReplySize+size+8+128)
	a4 := dst.As4()
	dstAddr := binary.LittleEndian.Uint32(a4[:]) // IPAddr is network-order bytes in memory
	var optPtr unsafe.Pointer                    // not uintptr: Go may move opt before the call
	opt := ipOptionInformation{}
	if o.TTL > 0 {
		opt.TTL = uint8(min(o.TTL, 255))
		optPtr = unsafe.Pointer(&opt)
	}
	start := time.Now()
	n, _, callErr := procIcmpSendEcho2.Call(h, 0, 0, 0,
		uintptr(dstAddr),
		uintptr(unsafe.Pointer(&payload[0])), uintptr(size),
		uintptr(optPtr),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
		uintptr(timeout/time.Millisecond))
	rtt := time.Since(start)
	r := Reply{RTT: rtt}
	status := binary.LittleEndian.Uint32(buf[4:8])
	if n == 0 {
		// GetLastError carries the IP_STATUS when no reply was stored.
		var errno windows.Errno
		if errors.As(callErr, &errno) && errno != 0 {
			status = uint32(errno)
		}
		if status == ipSuccess {
			status = ipReqTimedOut
		}
	}
	r.Status = status
	var from [4]byte
	copy(from[:], buf[0:4])
	r.From = netip.AddrFrom4(from)
	r.APIRTTms = binary.LittleEndian.Uint32(buf[8:12])
	switch status {
	case ipSuccess:
		r.OK = true
	case ipTTLExpiredTransit, ipTTLExpiredReassem:
		r.TTLExpired = true
	default:
		r.Err = ipStatusText(status)
		if status == ipReqTimedOut {
			r.From = netip.Addr{}
		}
	}
	return r
}

func ipStatusText(s uint32) string {
	switch s {
	case ipReqTimedOut:
		return "timed out"
	case ipDestHostUnreach:
		return "destination host unreachable"
	case ipDestNetUnreachable:
		return "destination net unreachable"
	}
	return fmt.Sprintf("IP_STATUS %d", s)
}

// ---------------------------------------------------------------- route

type winRoute struct{}

// sockaddrInet is SOCKADDR_INET (28 bytes).
type sockaddrInet [28]byte

func toSockaddr(a netip.Addr) sockaddrInet {
	var s sockaddrInet
	if a.Is4() {
		binary.LittleEndian.PutUint16(s[0:2], windows.AF_INET)
		b := a.As4()
		copy(s[4:8], b[:])
	} else {
		binary.LittleEndian.PutUint16(s[0:2], windows.AF_INET6)
		b := a.As16()
		copy(s[8:24], b[:])
	}
	return s
}

func fromSockaddr(s []byte) netip.Addr {
	switch binary.LittleEndian.Uint16(s[0:2]) {
	case windows.AF_INET:
		var b [4]byte
		copy(b[:], s[4:8])
		return netip.AddrFrom4(b)
	case windows.AF_INET6:
		var b [16]byte
		copy(b[:], s[8:24])
		return netip.AddrFrom16(b)
	}
	return netip.Addr{}
}

func (winRoute) BestRoute(dst netip.Addr) (Route, error) {
	if err := procGetBestRoute2.Find(); err != nil {
		return Route{}, err
	}
	d := toSockaddr(dst)
	var row windows.MibIpForwardRow2
	var src sockaddrInet
	r, _, _ := procGetBestRoute2.Call(0, 0, 0, uintptr(unsafe.Pointer(&d)), 0,
		uintptr(unsafe.Pointer(&row)), uintptr(unsafe.Pointer(&src)))
	if r != 0 {
		return Route{}, fmt.Errorf("GetBestRoute2: %w", windows.Errno(r))
	}
	nh := (*[28]byte)(unsafe.Pointer(&row.NextHop))
	out := Route{IfIndex: row.InterfaceIndex, NextHop: fromSockaddr(nh[:]), Source: fromSockaddr(src[:])}
	if out.NextHop.IsValid() && out.NextHop.IsUnspecified() {
		out.NextHop = netip.Addr{}
	}
	return out, nil
}

// ---------------------------------------------------------------- WLAN

type winWLAN struct{}

const (
	wlanOpcodeCurrentConnection = 7
	wlanOpcodeChannelNumber     = 8
	wlanOpcodeRSSI              = 0x10000102
	wlanInterfaceInfoSize       = 16 + 512 + 4
)

func (winWLAN) Interfaces() ([]WLANInfo, error) {
	if err := procWlanOpenHandle.Find(); err != nil {
		return nil, fmt.Errorf("wlanapi.dll not available (WLAN AutoConfig not installed): %w", err)
	}
	var negotiated uint32
	var h uintptr
	if r, _, _ := procWlanOpenHandle.Call(2, 0, uintptr(unsafe.Pointer(&negotiated)), uintptr(unsafe.Pointer(&h))); r != 0 {
		return nil, fmt.Errorf("WlanOpenHandle: %w", windows.Errno(r))
	}
	defer procWlanCloseHandle.Call(h, 0)
	var list unsafe.Pointer
	if r, _, _ := procWlanEnumInterfaces.Call(h, 0, uintptr(unsafe.Pointer(&list))); r != 0 {
		return nil, fmt.Errorf("WlanEnumInterfaces: %w", windows.Errno(r))
	}
	defer procWlanFreeMemory.Call(uintptr(list))
	count := *(*uint32)(list)
	var out []WLANInfo
	for i := uint32(0); i < count; i++ {
		base := unsafe.Add(list, 8+uintptr(i)*wlanInterfaceInfoSize)
		raw := unsafe.Slice((*byte)(base), wlanInterfaceInfoSize)
		info := parseWLANInterfaceInfo(raw)
		guid := (*windows.GUID)(base)
		if data, ok := wlanQuery(h, guid, wlanOpcodeCurrentConnection); ok {
			info.applyConnection(data)
		}
		if data, ok := wlanQuery(h, guid, wlanOpcodeChannelNumber); ok && len(data) >= 4 {
			info.Channel = int(binary.LittleEndian.Uint32(data))
		}
		if data, ok := wlanQuery(h, guid, wlanOpcodeRSSI); ok && len(data) >= 4 {
			v := int32(binary.LittleEndian.Uint32(data))
			info.RSSIdBm = &v
		}
		out = append(out, info)
	}
	return out, nil
}

func wlanQuery(h uintptr, guid *windows.GUID, opcode uint32) ([]byte, bool) {
	var size uint32
	var data unsafe.Pointer
	r, _, _ := procWlanQueryInterface.Call(h, uintptr(unsafe.Pointer(guid)), uintptr(opcode), 0,
		uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&data)), 0)
	if r != 0 || data == nil {
		return nil, false
	}
	defer procWlanFreeMemory.Call(uintptr(data))
	b := make([]byte, size)
	copy(b, unsafe.Slice((*byte)(data), size))
	return b, true
}
