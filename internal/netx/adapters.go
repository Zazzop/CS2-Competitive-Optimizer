package netx

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// Adapter is one network adapter (MSFT_NetAdapter via Get-NetAdapter).
// Numeric enums are used instead of display strings (locale-independent).
type Adapter struct {
	Name          string `json:"Name"` // user alias; may be localized, used only as a label
	Description   string `json:"InterfaceDescription"`
	IfIndex       uint32 `json:"ifIndex"`
	GUID          string `json:"InterfaceGuid"`
	OperStatus    int    `json:"OperStatus"` // 1 = up
	MediaState    int    `json:"MediaState"` // 1 = connected
	RxBps         uint64 `json:"RxBps"`
	TxBps         uint64 `json:"TxBps"`
	FullDuplex    bool   `json:"FullDuplex"`
	Medium        int    `json:"Medium"` // NdisPhysicalMedium: 9 Wi-Fi, 14 802.3, 10 Bluetooth
	Hardware      bool   `json:"HardwareInterface"`
	Virtual       bool   `json:"Virtual"`
	PnPDeviceID   string `json:"PnPDeviceID"`
	DriverVendor  string `json:"DriverProvider"`
	DriverVersion string `json:"DriverVersionString"`
}

const psAdapters = `Get-NetAdapter | Select-Object Name,InterfaceDescription,ifIndex,InterfaceGuid,` +
	`@{n='OperStatus';e={[int]$_.InterfaceOperationalStatus}},@{n='MediaState';e={[int]$_.MediaConnectState}},` +
	`@{n='RxBps';e={[uint64]$_.ReceiveLinkSpeed}},@{n='TxBps';e={[uint64]$_.TransmitLinkSpeed}},FullDuplex,` +
	`@{n='Medium';e={[int]$_.NdisPhysicalMedium}},HardwareInterface,Virtual,PnPDeviceID,DriverProvider,DriverVersionString`

func listAdapters(c *cli.Ctx) ([]Adapter, error) {
	var out []Adapter
	if err := core.PowerShellJSON(c, c.Run, psAdapters, &out); err != nil {
		return nil, fmt.Errorf("Get-NetAdapter: %w", err)
	}
	return out, nil
}

// virtualHints are description fragments of tunnel/VM/virtual adapters.
var virtualHints = []string{"vpn", "virtual", "tap-", "tap ", "wireguard", "wintun", "cloudflare", "warp", "vmware", "hyper-v",
	"virtualbox", "fortinet", "zerotier", "tailscale", "openvpn", "nordlynx", "loopback", "wi-fi direct", "bluetooth", "npcap", "docker", "wsl"}

// IsPhysical reports a real NIC (hardware interface, not virtual, not a
// known tunnel/VM adapter).
func (a Adapter) IsPhysical() bool {
	if !a.Hardware || a.Virtual {
		return false
	}
	d := strings.ToLower(a.Description)
	for _, h := range virtualHints {
		if strings.Contains(d, h) {
			return false
		}
	}
	return a.Medium == 9 || a.Medium == 14 || a.Medium == 0
}

// Kind is "wifi", "ethernet", "bluetooth" or "other".
func (a Adapter) Kind() string {
	switch a.Medium {
	case 9:
		return "wifi"
	case 14:
		return "ethernet"
	case 10:
		return "bluetooth"
	}
	return "other"
}

// Up reports an operational, connected adapter.
func (a Adapter) Up() bool { return a.OperStatus == 1 }

// LinkLabel formats the link speed.
func (a Adapter) LinkLabel() string {
	sp := max(a.RxBps, a.TxBps)
	switch {
	case sp == 0:
		return "no link"
	case sp >= 1e9:
		return fmt.Sprintf("%.1f Gbps", float64(sp)/1e9)
	default:
		return fmt.Sprintf("%.0f Mbps", float64(sp)/1e6)
	}
}

func findAdapter(list []Adapter, ifIndex uint32) (Adapter, bool) {
	for _, a := range list {
		if a.IfIndex == ifIndex {
			return a, true
		}
	}
	return Adapter{}, false
}

var (
	reGUID  = regexp.MustCompile(`^\{[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}\}$`)
	rePnPID = regexp.MustCompile(`^[A-Za-z0-9\\&_.\-{}#]{3,200}$`)
)

// selectAdapter picks the adapter for a mutating/analysis command: the
// --adapter ifIndex if given, else the adapter carrying the default route.
// Virtual/tunnel adapters are refused unless allowVirtual.
func selectAdapter(c *cli.Ctx, ifIndex int, allowVirtual bool) (Adapter, []Adapter, error) {
	list, err := listAdapters(c)
	if err != nil {
		return Adapter{}, nil, err
	}
	idx := uint32(ifIndex)
	if ifIndex <= 0 {
		rt, err := defaultRoute()
		if err != nil {
			return Adapter{}, list, fmt.Errorf("cannot find the default-route adapter (%v); pass --adapter <ifIndex>", err)
		}
		idx = rt.IfIndex
	}
	a, ok := findAdapter(list, idx)
	if !ok {
		return Adapter{}, list, fmt.Errorf("%w: no adapter with ifIndex %d (see 'cs2opt network analyze')", cli.ErrUsage, idx)
	}
	if !allowVirtual && !a.IsPhysical() {
		return a, list, fmt.Errorf("adapter %d (%s) is virtual/VPN/tunnel — refusing to change it; pass --adapter <ifIndex> of the physical NIC", a.IfIndex, a.Description)
	}
	if !reGUID.MatchString(a.GUID) {
		return a, list, fmt.Errorf("adapter %d has an unexpected GUID %q", a.IfIndex, a.GUID)
	}
	return a, list, nil
}
