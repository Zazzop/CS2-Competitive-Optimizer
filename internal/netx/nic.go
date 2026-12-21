package netx

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

// NIC advanced properties are identified by RegistryKeyword only: display
// names and values are localized by the driver (Turkish on the test PC).
// Standardized "*" keywords: docs/research/network.md §7.2 and
// https://learn.microsoft.com/en-us/windows-hardware/drivers/network/enumeration-keywords

// kwInfo classifies one keyword.
type kwInfo struct {
	Group   string
	Class   advice.Class
	Tune    string // "eee" | "power" | "im" | "" (report only)
	Desired string // value for the latency profile
	Note    string
}

var nicCatalog = map[string]kwInfo{
	// Energy-Efficient Ethernet / vendor "green" modes: µs-level wake latency, rare link issues.
	"*EEE":                 {"energy saving", advice.ClassHardware, "eee", "0", "IEEE 802.3az EEE; off avoids low-power-idle wake latency (µs) and rare link flaps"},
	"EEE":                  {"energy saving", advice.ClassHardware, "eee", "0", "vendor EEE switch"},
	"AdvancedEEE":          {"energy saving", advice.ClassHardware, "eee", "0", "Realtek advanced EEE"},
	"EnableGreenEthernet":  {"energy saving", advice.ClassHardware, "eee", "0", "Realtek Green Ethernet"},
	"GreenEthernet":        {"energy saving", advice.ClassHardware, "eee", "0", "Green Ethernet (cable-length power saving)"},
	"EEELinkAdvertisement": {"energy saving", advice.ClassHardware, "eee", "0", "Intel EEE link advertisement"},
	"GigaLite":             {"energy saving", advice.ClassHardware, "eee", "0", "Realtek Giga Lite (500 Mbps power mode)"},
	"PowerSavingMode":      {"energy saving", advice.ClassHardware, "eee", "0", "Realtek power saving mode"},
	// Device power saving.
	"*SelectiveSuspend": {"power", advice.ClassHardware, "power", "0", "USB selective suspend of a USB NIC can add wake delay after idle"},
	// Interrupt moderation: opt-in, experimental (µs gain, more CPU).
	"*InterruptModeration":    {"interrupts", advice.ClassExperimental, "im", "0", "off = lowest NIC latency (microseconds) at the cost of more interrupts/CPU; opt-in"},
	"ITR":                     {"interrupts", advice.ClassExperimental, "", "", "Intel interrupt moderation rate (vendor values; not changed automatically)"},
	"IMR":                     {"interrupts", advice.ClassExperimental, "", "", "vendor interrupt moderation rate (not changed automatically)"},
	"InterruptModerationRate": {"interrupts", advice.ClassExperimental, "", "", "vendor interrupt moderation rate (not changed automatically)"},
	// Report only.
	"*SpeedDuplex":       {"link", advice.ClassRegression, "", "", "forcing speed/duplex risks a duplex mismatch; keep Auto Negotiation (0)"},
	"*FlowControl":       {"link", advice.ClassNeutral, "", "", "pause frames only under congestion; no shown benefit from changing it"},
	"*RSS":               {"cpu", advice.ClassNeutral, "", "", "keep enabled (disabling concentrates receive work on one core)"},
	"*RscIPv4":           {"offload", advice.ClassNeutral, "", "", "TCP-only receive coalescing; no effect on CS2's UDP"},
	"*RscIPv6":           {"offload", advice.ClassNeutral, "", "", "TCP-only receive coalescing; no effect on CS2's UDP"},
	"*UdpRsc":            {"offload", advice.ClassExperimental, "", "", "UDP receive coalescing (Win11 24H2+); no evidence either way at game packet rates"},
	"*JumboPacket":       {"link", advice.ClassNeutral, "", "", "Internet path MTU is 1500; keep 1514"},
	"*ReceiveBuffers":    {"buffers", advice.ClassHardware, "", "", "low values can drop packets under heavy download+gaming; raising only costs RAM"},
	"*TransmitBuffers":   {"buffers", advice.ClassHardware, "", "", "transmit ring size"},
	"*LsoV2IPv4":         {"offload", advice.ClassNeutral, "", "", "TCP send offload; irrelevant to UDP, keep default"},
	"*LsoV2IPv6":         {"offload", advice.ClassNeutral, "", "", "TCP send offload; irrelevant to UDP, keep default"},
	"*PacketCoalescing":  {"wifi", advice.ClassNeutral, "", "", "filters broadcast/multicast in low-power states; unicast game traffic unaffected"},
	"*PMARPOffload":      {"sleep", advice.ClassNeutral, "", "", "sleep-state feature only"},
	"*PMNSOffload":       {"sleep", advice.ClassNeutral, "", "", "sleep-state feature only"},
	"*WakeOnMagicPacket": {"sleep", advice.ClassNeutral, "", "", "wake-on-LAN; no effect while awake"},
	"*WakeOnPattern":     {"sleep", advice.ClassNeutral, "", "", "wake-on-LAN; no effect while awake"},
	"RoamAggressiveness": {"wifi", advice.ClassExperimental, "", "", "Intel roaming; 'lowest' reduces roam scans on single-AP homes (no primary measurements)"},
	"MIMOPowerSaveMode":  {"wifi", advice.ClassExperimental, "", "", "Wi-Fi MIMO power save (vendor values)"},
}

func catalogLookup(kw string) (kwInfo, bool) {
	for k, v := range nicCatalog {
		if strings.EqualFold(k, kw) {
			return v, true
		}
	}
	return kwInfo{}, false
}

// NICProperty is one advanced property with its classification.
type NICProperty struct {
	Keyword      string   `json:"keyword"`
	Value        string   `json:"value"`
	DisplayName  string   `json:"displayName,omitempty"`  // localized, label only
	DisplayValue string   `json:"displayValue,omitempty"` // localized, label only
	Valid        []string `json:"validValues,omitempty"`
	Group        string   `json:"group,omitempty"`
	Class        string   `json:"class,omitempty"`
	Note         string   `json:"note,omitempty"`
}

type rawProp struct {
	Keyword      string   `json:"Keyword"`
	Value        string   `json:"Value"`
	Display      string   `json:"Display"`
	DisplayValue string   `json:"DisplayValue"`
	Valid        []string `json:"Valid"`
}

func psNICProps(ifIndex uint32) string {
	return fmt.Sprintf(`$a = Get-NetAdapter -InterfaceIndex %d; Get-NetAdapterAdvancedProperty -Name $a.Name -AllProperties -ErrorAction SilentlyContinue | `+
		`Where-Object { $_.RegistryKeyword } | ForEach-Object { [pscustomobject]@{Keyword=$_.RegistryKeyword; Value=(@($_.RegistryValue) -join ','); `+
		`Display=[string]$_.DisplayName; DisplayValue=[string]$_.DisplayValue; Valid=@($_.ValidRegistryValues | ForEach-Object { [string]$_ })} }`, ifIndex)
}

func readNICProps(c *cli.Ctx, ifIndex uint32) ([]NICProperty, error) {
	var raw []rawProp
	if err := core.PowerShellJSON(c, c.Run, psNICProps(ifIndex), &raw); err != nil {
		return nil, fmt.Errorf("Get-NetAdapterAdvancedProperty: %w", err)
	}
	return classifyProps(raw), nil
}

func classifyProps(raw []rawProp) []NICProperty {
	var out []NICProperty
	for _, r := range raw {
		p := NICProperty{Keyword: r.Keyword, Value: r.Value, DisplayName: r.Display, DisplayValue: r.DisplayValue, Valid: r.Valid}
		if info, ok := catalogLookup(r.Keyword); ok {
			p.Group, p.Class, p.Note = info.Group, string(info.Class), info.Note
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Group == "") != (out[j].Group == "") {
			return out[i].Group != ""
		}
		return out[i].Keyword < out[j].Keyword
	})
	return out
}

// propFindings turns classified properties into findings.
func propFindings(a Adapter, props []NICProperty) []advice.Finding {
	var fs []advice.Finding
	tune := "cs2opt network nic tune --profile latency"
	var eeeOn []string
	for _, p := range props {
		info, ok := catalogLookup(p.Keyword)
		if !ok {
			continue
		}
		switch {
		case info.Tune == "eee" && p.Value != info.Desired && validHas(p, info.Desired):
			eeeOn = append(eeeOn, p.Keyword+"="+p.Value)
		case info.Tune == "power" && p.Value != info.Desired && validHas(p, info.Desired):
			fs = append(fs, advice.Finding{ID: "nic-selective-suspend", Title: "USB selective suspend enabled on " + a.Name, Severity: advice.Suggest,
				Class: advice.ClassHardware, Current: p.Keyword + "=" + p.Value, Expected: "0", Detail: info.Note, Fix: tune, Sources: []string{srcPowerKW}})
		case strings.EqualFold(p.Keyword, "*SpeedDuplex") && p.Value != "0" && p.Value != "":
			fs = append(fs, advice.Finding{ID: "nic-forced-speed", Title: "Link speed/duplex is forced on " + a.Name, Severity: advice.Warning,
				Class: advice.ClassRegression, Current: "*SpeedDuplex=" + p.Value, Expected: "0 (Auto Negotiation)",
				Detail:  "Forcing speed against an auto-negotiating switch can cause a duplex mismatch and heavy loss. Set Auto Negotiation in the adapter properties.",
				Sources: []string{srcKeywords}})
		case strings.EqualFold(p.Keyword, "*RSS") && p.Value == "0":
			fs = append(fs, advice.Finding{ID: "nic-rss-off", Title: "Receive Side Scaling is disabled on " + a.Name, Severity: advice.Suggest,
				Class: advice.ClassNeutral, Current: "*RSS=0", Expected: "1",
				Detail:  "RSS spreads receive processing over cores; disabling it is a common 'tweak' with no shown benefit (class D). Re-enable in adapter properties.",
				Sources: []string{srcNICTune}})
		case strings.EqualFold(p.Keyword, "*JumboPacket") && p.Value != "" && p.Value != "1514" && p.Value != "0":
			fs = append(fs, advice.Finding{ID: "nic-jumbo", Title: "Jumbo frames enabled on " + a.Name, Severity: advice.Info,
				Class: advice.ClassNeutral, Current: "*JumboPacket=" + p.Value, Expected: "1514",
				Detail: "Internet path MTU is 1500 and game packets are small; jumbo frames bring nothing for CS2.", Sources: []string{srcKeywords}})
		}
	}
	if len(eeeOn) > 0 {
		fs = append(fs, advice.Finding{ID: "nic-eee", Title: "Energy-Efficient / Green Ethernet active on " + a.Name, Severity: advice.Suggest,
			Class: advice.ClassHardware, Current: strings.Join(eeeOn, ", "), Expected: "0",
			Detail: "Low-power idle adds microsecond-scale wake latency and occasionally causes link issues with some switches. Small, hardware-dependent gain; reversible.",
			Fix:    tune, Sources: []string{srcPowerKW, srcResearch}})
	}
	return fs
}

func validHas(p NICProperty, v string) bool {
	if len(p.Valid) == 0 {
		// Standardized "*" keywords define 0 = disabled even without a list.
		return strings.HasPrefix(p.Keyword, "*")
	}
	for _, x := range p.Valid {
		if strings.TrimSpace(x) == v {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- power management

type powerState struct {
	InstanceName string `json:"InstanceName"`
	Enable       bool   `json:"Enable"`
}

// psPowerDevice finds the power setting of the device whose id is in $id.
const psPowerDevice = "Get-CimInstance -Namespace root\\wmi -ClassName MSPower_DeviceEnable -ErrorAction SilentlyContinue | " +
	"Where-Object { $_.InstanceName.StartsWith($id + '_', [StringComparison]::OrdinalIgnoreCase) }"

const psPower = psPowerDevice + " | Select-Object InstanceName,Enable"

func pnpFilter(pnp string) string { return "$id = " + psQuote(pnp) + "; " + psPowerDevice }

// allowTurnOff returns nil when the device exposes no such setting.
func allowTurnOff(ps []powerState) *bool {
	if len(ps) == 0 {
		return nil
	}
	return &ps[0].Enable
}

// readPowerMgmt reads "Allow the computer to turn off this device".
func readPowerMgmt(c *cli.Ctx, pnp string) (*bool, error) {
	if !rePnPID.MatchString(pnp) {
		return nil, fmt.Errorf("unexpected PnP device id %q", pnp)
	}
	var out []powerState
	if err := core.PowerShellJSON(c, c.Run, pnpFilter(pnp)+" | Select-Object InstanceName,Enable", &out); err != nil {
		return nil, err
	}
	return allowTurnOff(out), nil
}

// ---------------------------------------------------------------- journal

const (
	kindNIC      = "netx-nic"
	powerKeyword = "MSPower_DeviceEnable"
)

var reNICValue = regexp.MustCompile(`^[0-9]{1,6}$`)

// NICState is the journaled value of one adapter property.
type NICState struct {
	GUID    string `json:"guid"`
	Desc    string `json:"desc"`
	Keyword string `json:"keyword"`
	Value   string `json:"value"`
	PnP     string `json:"pnp,omitempty"` // power management only
}

func (s NICState) validate() error {
	if !reGUID.MatchString(s.GUID) {
		return fmt.Errorf("invalid adapter GUID %q", s.GUID)
	}
	if s.Keyword == powerKeyword {
		if !rePnPID.MatchString(s.PnP) || (s.Value != "true" && s.Value != "false") {
			return fmt.Errorf("invalid power-management change")
		}
		return nil
	}
	info, ok := catalogLookup(s.Keyword)
	if !ok || info.Tune == "" {
		return fmt.Errorf("keyword %q is not managed by cs2opt", s.Keyword)
	}
	if !reNICValue.MatchString(s.Value) {
		return fmt.Errorf("invalid value %q for %s", s.Value, s.Keyword)
	}
	return nil
}

func nicScript(s NICState, noRestart bool) (string, error) {
	if err := s.validate(); err != nil {
		return "", err
	}
	if s.Keyword == powerKeyword {
		return pnpFilter(s.PnP) + " | Set-CimInstance -Property @{Enable=$" + s.Value + "}", nil
	}
	nr := ""
	if noRestart {
		nr = " -NoRestart"
	}
	return "$a = @(Get-NetAdapter | Where-Object { $_.InterfaceGuid -eq " + psQuote(s.GUID) + " }); if ($a.Count -ne 1) { throw 'adapter " + s.GUID + " not found' }; " +
		"Set-NetAdapterAdvancedProperty -Name $a[0].Name -RegistryKeyword " + psQuote(s.Keyword) + " -RegistryValue " + psQuote(s.Value) + nr, nil
}

func applyNIC(ctx context.Context, run core.Runner, s NICState, noRestart bool) error {
	script, err := nicScript(s, noRestart)
	if err != nil {
		return err
	}
	_, err = core.PowerShell(core.WithTimeout(ctx, core.TimeoutChange), run, script)
	return err
}

type nicHandler struct{}

func (nicHandler) Validate(e *journal.Entry) error {
	var b, a NICState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if err := json.Unmarshal(e.After, &a); err != nil {
		return err
	}
	if b.GUID != a.GUID || b.Keyword != a.Keyword {
		return fmt.Errorf("NIC entry before/after mismatch")
	}
	if err := b.validate(); err != nil {
		return err
	}
	return a.validate()
}

func (nicHandler) Revert(ctx context.Context, env journal.Env, e *journal.Entry) error {
	var b NICState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	return applyNIC(ctx, env.Run, b, false)
}

// ---------------------------------------------------------------- commands

// NICReport is the result of `network nic`.
type NICReport struct {
	Adapter    Adapter          `json:"adapter"`
	Properties []NICProperty    `json:"properties"`
	PowerOff   *bool            `json:"allowTurnOff,omitempty"`
	Findings   []advice.Finding `json:"findings"`
}

func (r NICReport) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, p := range r.Properties {
		rows = append(rows, []string{p.Keyword, p.Value, strings.Join(p.Valid, " "), p.Group, p.Class, p.Note})
	}
	return []string{"keyword", "value", "valid_values", "group", "class", "note"}, rows
}

func runNIC(c *cli.Ctx, args []string) error {
	fs := c.Flags("network nic", "Lists advanced properties of a NIC by RegistryKeyword (locale-independent) with evidence classes.")
	adapter := fs.Int("adapter", 0, "ifIndex (default: adapter carrying the default route)")
	all := fs.Bool("all", false, "also list properties not in the catalogue")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	a, _, err := selectAdapter(c, *adapter, true)
	if err != nil {
		return err
	}
	props, err := readNICProps(c, a.IfIndex)
	if err != nil {
		return err
	}
	rep := NICReport{Adapter: a, Findings: propFindings(a, props)}
	for _, p := range props {
		if *all || p.Group != "" {
			rep.Properties = append(rep.Properties, p)
		}
	}
	if v, err := readPowerMgmt(c, a.PnPDeviceID); err == nil && v != nil {
		rep.PowerOff = v
		if *v {
			rep.Findings = append(rep.Findings, powerFinding(a))
		}
	}
	return c.Emit(rep, func() {
		c.UI.Header(fmt.Sprintf("NIC %s — %s (ifIndex %d)", a.Name, a.Description, a.IfIndex))
		if !a.IsPhysical() {
			c.UI.Warn("this is a virtual/VPN/tunnel adapter; tuning is refused for it")
		}
		var rows [][]string
		for _, p := range rep.Properties {
			rows = append(rows, []string{p.Keyword, p.Value, c.UI.Dim(p.DisplayValue), p.Class, p.Note})
		}
		c.UI.Table([]string{"KEYWORD", "VALUE", "DRIVER LABEL", "CLASS", "NOTE"}, rows)
		if rep.PowerOff != nil {
			c.UI.KV([][2]string{{"Allow the computer to turn off this device", fmt.Sprint(*rep.PowerOff)}})
		}
		advice.Render(c, rep.Findings, false)
		c.UI.Info("Nagle/TcpAckFrequency/TCPNoDelay, TCP autotuning and NetworkThrottlingIndex do not affect CS2's UDP traffic (class C) and are not offered.")
	})
}

func powerFinding(a Adapter) advice.Finding {
	return advice.Finding{ID: "nic-power-off-allowed", Title: "Windows may power down " + a.Name + " to save energy", Severity: advice.Suggest,
		Class: advice.ClassHardware, Current: "allowed", Expected: "not allowed",
		Detail: "Prevents idle power-down/wake drops (mostly laptops and USB NICs). Reversible.", Fix: "cs2opt network nic tune --profile latency",
		Sources: []string{"https://learn.microsoft.com/en-us/troubleshoot/windows-client/networking/power-management-on-network-adapter"}}
}

// buildNICTune returns [before, after] pairs for the latency profile.
func buildNICTune(a Adapter, props []NICProperty, powerAllowed *bool, withIM bool) ([][2]NICState, []string) {
	var pairs [][2]NICState
	var skipped []string
	for _, p := range props {
		info, ok := catalogLookup(p.Keyword)
		if !ok || info.Tune == "" || (info.Tune == "im" && !withIM) {
			continue
		}
		if p.Value == info.Desired {
			continue
		}
		if !validHas(p, info.Desired) || !reNICValue.MatchString(p.Value) {
			skipped = append(skipped, fmt.Sprintf("%s (current %q; driver does not list %q as a valid value)", p.Keyword, p.Value, info.Desired))
			continue
		}
		b := NICState{GUID: a.GUID, Desc: a.Description, Keyword: p.Keyword, Value: p.Value}
		af := b
		af.Value = info.Desired
		pairs = append(pairs, [2]NICState{b, af})
	}
	if powerAllowed != nil && *powerAllowed && rePnPID.MatchString(a.PnPDeviceID) {
		b := NICState{GUID: a.GUID, Desc: a.Description, Keyword: powerKeyword, Value: "true", PnP: a.PnPDeviceID}
		af := b
		af.Value = "false"
		pairs = append(pairs, [2]NICState{b, af})
	}
	return pairs, skipped
}

func runNICTune(c *cli.Ctx, args []string) error {
	fs := c.Flags("network nic tune", "Latency profile for the physical NIC: Energy-Efficient/Green Ethernet off, USB selective suspend off,\n"+
		"'allow the computer to turn off this device' off. Interrupt moderation off only with --experimental-interrupt-moderation.\n"+
		"Every previous RegistryValue is journaled; undo with 'cs2opt rollback'. The adapter resets briefly (1-5 s link drop).")
	profile := fs.String("profile", "latency", "only 'latency' is available")
	adapter := fs.Int("adapter", 0, "ifIndex (default: adapter carrying the default route)")
	withIM := fs.Bool("experimental-interrupt-moderation", false, "also disable *InterruptModeration (class E: µs gain, more CPU)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if !strings.EqualFold(*profile, "latency") {
		return fmt.Errorf("%w: --profile must be latency", cli.ErrUsage)
	}
	a, _, err := selectAdapter(c, *adapter, false)
	if err != nil {
		return err
	}
	props, err := readNICProps(c, a.IfIndex)
	if err != nil {
		return err
	}
	pw, perr := readPowerMgmt(c, a.PnPDeviceID)
	if perr != nil {
		c.UI.Warn("power-management setting not readable (%v); leaving it unchanged", perr)
		pw = nil
	}
	pairs, skipped := buildNICTune(a, props, pw, *withIM)
	for _, s := range skipped {
		c.UI.Warn("skipping %s", s)
	}
	plan := cli.Plan{Title: fmt.Sprintf("NIC latency profile for %s (%s)", a.Name, a.Description),
		Warning: "The adapter restarts once to apply driver properties: ~1-5 s disconnect. Do not run during a match."}
	for _, p := range pairs {
		cls := "B"
		if p[0].Keyword == "*InterruptModeration" {
			cls = "E"
		}
		plan.Changes = append(plan.Changes, cli.Change{Target: p[0].Keyword, From: p[0].Value, To: p[1].Value, Note: "class " + cls})
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	restart := false
	for _, p := range pairs {
		after := p[1]
		if after.Keyword != powerKeyword {
			restart = true
		}
		target := fmt.Sprintf("%s %s", a.Description, after.Keyword)
		if err := ss.Do(c, kindNIC, target, p[0], after, func() error { return applyNIC(c, c.Run, after, true) }); err != nil {
			return err
		}
	}
	if restart {
		c.UI.Info("restarting adapter %s to apply…", a.Name)
		if _, err := core.PowerShell(core.WithTimeout(c, core.TimeoutChange), c.Run, "$a = @(Get-NetAdapter | Where-Object { $_.InterfaceGuid -eq "+psQuote(a.GUID)+" }); if ($a.Count -eq 1) { Restart-NetAdapter -Name $a[0].Name -Confirm:$false }"); err != nil {
			c.UI.Warn("adapter restart failed (%v): changes apply after the next reboot or manual disable/enable", err)
		}
	}
	c.UI.OK("applied %d change(s) — measure with 'cs2opt network ping' before/after; keep them only if you see a difference", len(pairs))
	return nil
}
