package netx

import (
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"
)

// WLANInfo is the locale-independent view of one Wi-Fi interface, decoded
// from WLAN_INTERFACE_INFO and WLAN_CONNECTION_ATTRIBUTES (wlanapi.h).
// https://learn.microsoft.com/en-us/windows/win32/api/wlanapi/nf-wlanapi-wlanqueryinterface
type WLANInfo struct {
	GUID        string `json:"guid"` // {xxxxxxxx-...} upper-case
	Description string `json:"description"`
	State       int    `json:"state"` // WLAN_INTERFACE_STATE, 1 = connected
	Connected   bool   `json:"connected"`
	SSID        string `json:"ssid,omitempty"`
	BSSID       string `json:"bssid,omitempty"`
	PHYType     int    `json:"phyType,omitempty"`
	Radio       string `json:"radio,omitempty"`
	// SignalQuality 0..100 (0 ≈ -100 dBm, 100 ≈ -50 dBm per wlanapi docs).
	SignalQuality int     `json:"signalQuality,omitempty"`
	RxRateMbps    float64 `json:"rxRateMbps,omitempty"`
	TxRateMbps    float64 `json:"txRateMbps,omitempty"`
	Channel       int     `json:"channel,omitempty"`
	RSSIdBm       *int32  `json:"rssiDbm,omitempty"`
}

// Band derives the band from the channel number (2.4/5/6 GHz numbering
// overlaps for 6 GHz, so this is a best effort label).
func (w WLANInfo) Band() string {
	switch {
	case w.Channel == 0:
		return ""
	case w.Channel <= 14:
		return "2.4 GHz"
	case w.Channel >= 32 && w.Channel <= 177:
		return "5 GHz (or 6 GHz)"
	}
	return ""
}

// phyName maps DOT11_PHY_TYPE to the 802.11 generation.
func phyName(t int) string {
	switch t {
	case 4:
		return "802.11a"
	case 5:
		return "802.11b"
	case 6:
		return "802.11g"
	case 7:
		return "802.11n (Wi-Fi 4)"
	case 8:
		return "802.11ac (Wi-Fi 5)"
	case 10:
		return "802.11ax (Wi-Fi 6/6E)"
	case 11:
		return "802.11be (Wi-Fi 7)"
	case 0:
		return ""
	}
	return fmt.Sprintf("PHY type %d", t)
}

// guidString formats a Windows GUID stored little-endian.
func guidString(b []byte) string {
	if len(b) < 16 {
		return ""
	}
	return fmt.Sprintf("{%08X-%04X-%04X-%X-%X}",
		binary.LittleEndian.Uint32(b[0:4]), binary.LittleEndian.Uint16(b[4:6]),
		binary.LittleEndian.Uint16(b[6:8]), b[8:10], b[10:16])
}

func utf16z(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		v := binary.LittleEndian.Uint16(b[i:])
		if v == 0 {
			break
		}
		u = append(u, v)
	}
	return string(utf16.Decode(u))
}

// parseWLANInterfaceInfo decodes WLAN_INTERFACE_INFO (16+512+4 bytes).
func parseWLANInterfaceInfo(b []byte) WLANInfo {
	if len(b) < wlanInterfaceInfoSize {
		return WLANInfo{}
	}
	st := int(binary.LittleEndian.Uint32(b[528:532]))
	return WLANInfo{GUID: guidString(b[0:16]), Description: utf16z(b[16:528]), State: st, Connected: st == 1}
}

// applyConnection decodes WLAN_CONNECTION_ATTRIBUTES:
//
//	0   isState, 4 wlanConnectionMode, 8 strProfileName[256]WCHAR,
//	520 DOT11_SSID{uSSIDLength, ucSSID[32]}, 556 dot11BssType,
//	560 dot11Bssid[6], (pad) 568 dot11PhyType, 572 uDot11PhyIndex,
//	576 wlanSignalQuality, 580 ulRxRate (kbps), 584 ulTxRate (kbps).
func (w *WLANInfo) applyConnection(b []byte) {
	if len(b) < 588 {
		return
	}
	w.State = int(binary.LittleEndian.Uint32(b[0:4]))
	w.Connected = w.State == 1
	n := min(int(binary.LittleEndian.Uint32(b[520:524])), 32)
	w.SSID = string(b[524 : 524+n])
	var parts []string
	for _, x := range b[560:566] {
		parts = append(parts, fmt.Sprintf("%02x", x))
	}
	w.BSSID = strings.Join(parts, ":")
	w.PHYType = int(binary.LittleEndian.Uint32(b[568:572]))
	w.Radio = phyName(w.PHYType)
	w.SignalQuality = int(binary.LittleEndian.Uint32(b[576:580]))
	w.RxRateMbps = float64(binary.LittleEndian.Uint32(b[580:584])) / 1000
	w.TxRateMbps = float64(binary.LittleEndian.Uint32(b[584:588])) / 1000
}

// approxDBm converts wlanSignalQuality to dBm (linear mapping documented
// by Microsoft: 0 => -100 dBm, 100 => -50 dBm).
func approxDBm(q int) int { return q/2 - 100 }
