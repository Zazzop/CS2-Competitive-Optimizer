// Package hw detects the hardware the optimizer has to adapt to: OS build,
// CPU (incl. AMD X3D topology), GPUs (vendor, driver, VRAM, hybrid laptops),
// RAM (DDR4/DDR5, channels, XMP/EXPO heuristic), board/BIOS and Modern
// Standby. Everything is read-only and comes from one CIM PowerShell call
// plus documented Win32 APIs (no kernel driver, no localized text parsing).
package hw

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

//go:embed detect.ps1
var detectScript string

// Vendor IDs (PCI).
const (
	VendorNVIDIA = "NVIDIA"
	VendorAMD    = "AMD"
	VendorIntel  = "Intel"
	VendorOther  = "Other"
)

// OSInfo describes Windows.
type OSInfo struct {
	Caption        string `json:"caption"`
	Version        string `json:"version"`
	Build          int    `json:"build"`
	UBR            int    `json:"ubr"`
	DisplayVersion string `json:"displayVersion,omitempty"`
	Edition        string `json:"edition,omitempty"`
	Arch           string `json:"arch,omitempty"`
	Locale         string `json:"locale,omitempty"`
	Windows11      bool   `json:"windows11"`
}

// CPU describes the processor.
type CPU struct {
	Name    string `json:"name"`
	Vendor  string `json:"vendor"` // AMD / Intel / Other
	Cores   int    `json:"cores"`
	Threads int    `json:"threads"`
	MaxMHz  int    `json:"maxMhz"`
	L3MB    int    `json:"l3Mb"`
	X3D     bool   `json:"x3d"`
	// DualCCDX3D is true for 7900X3D/7950X3D/9900X3D/9950X3D, where only one
	// CCD carries the V-Cache and AMD's driver parks the other during games.
	DualCCDX3D bool   `json:"dualCcdX3d"`
	Note       string `json:"note,omitempty"`
	// MaxMemMTs is the CPU's official maximum memory speed (from a built-in
	// family table; 0 = unknown).
	MaxMemMTs  int    `json:"maxMemMts,omitempty"`
	MaxMemType string `json:"maxMemType,omitempty"`
	// MaxMemDDR4 is set for platforms that officially support both DDR5 and
	// DDR4 (Intel 12th-14th gen desktop: DDR4-3200).
	MaxMemDDR4 int `json:"maxMemDdr4Mts,omitempty"`
}

// GPU describes one display adapter.
type GPU struct {
	Name          string `json:"name"`
	Vendor        string `json:"vendor"`
	VendorID      string `json:"vendorId,omitempty"`
	DeviceID      string `json:"deviceId,omitempty"`
	Integrated    bool   `json:"integrated"`
	Virtual       bool   `json:"virtual,omitempty"`
	DriverVersion string `json:"driverVersion"` // Windows (WDDM) version string
	// VendorVersion is the marketing version where it can be derived
	// (NVIDIA: 32.0.16.2147 -> 621.47). Empty when unknown.
	VendorVersion string `json:"vendorVersion,omitempty"`
	DriverDate    string `json:"driverDate,omitempty"`
	VRAMBytes     uint64 `json:"vramBytes,omitempty"`
	Resolution    string `json:"resolution,omitempty"`
	RefreshHz     int    `json:"refreshHz,omitempty"`
	PNP           string `json:"pnp,omitempty"`
}

// DIMM is one memory module.
type DIMM struct {
	Bank       string `json:"bank"`
	Locator    string `json:"locator"`
	Capacity   uint64 `json:"capacity"`
	SpeedMTs   int    `json:"speedMts"`      // SMBIOS max capable speed (MT/s)
	ConfigMTs  int    `json:"configuredMts"` // SMBIOS configured speed (MT/s)
	SMBIOSType int    `json:"smbiosType"`
	FormFactor int    `json:"formFactor"`
	Part       string `json:"part,omitempty"`
	Maker      string `json:"manufacturer,omitempty"`
	Channel    string `json:"channel,omitempty"` // parsed channel letter, "" = unknown
}

// MemInfo summarises RAM.
type MemInfo struct {
	TotalBytes uint64 `json:"totalBytes"`
	Type       string `json:"type"` // DDR4 / DDR5 / LPDDR5 / ...
	DIMMs      []DIMM `json:"dimms"`
	Count      int    `json:"count"`
	// Channels: 1 / 2 / 0 (unknown). ChannelNote explains how it was derived.
	Channels    int    `json:"channels"`
	ChannelNote string `json:"channelNote"`
	SpeedMTs    int    `json:"speedMts"`
	ConfigMTs   int    `json:"configuredMts"`
	// XMP is a heuristic verdict: likely-on, likely-off, possibly-off,
	// platform-limit, not-applicable, unknown.
	XMP     string `json:"xmp"`
	XMPNote string `json:"xmpNote"`
	SODIMM  bool   `json:"sodimm"`
}

// Info is the full hardware picture.
type Info struct {
	Time          time.Time `json:"time"`
	OS            OSInfo    `json:"os"`
	Manufacturer  string    `json:"manufacturer,omitempty"`
	Model         string    `json:"model,omitempty"`
	Laptop        bool      `json:"laptop"`
	CPU           CPU       `json:"cpu"`
	CPUCount      int       `json:"cpuCount"`
	GPUs          []GPU     `json:"gpus"`
	Hybrid        bool      `json:"hybridGraphics"`
	Memory        MemInfo   `json:"memory"`
	Board         string    `json:"board,omitempty"`
	BIOS          string    `json:"bios,omitempty"`
	BIOSDate      string    `json:"biosDate,omitempty"`
	ModernStandby *bool     `json:"modernStandby,omitempty"`
	Notes         []string  `json:"notes,omitempty"`
}

// PrimaryGPU returns the discrete (or first non-virtual) GPU.
func (in *Info) PrimaryGPU() *GPU {
	var first *GPU
	for i := range in.GPUs {
		g := &in.GPUs[i]
		if g.Virtual {
			continue
		}
		if !g.Integrated {
			return g
		}
		if first == nil {
			first = g
		}
	}
	return first
}

// GPUsByVendor returns all adapters of a vendor.
func (in *Info) GPUsByVendor(v string) []GPU {
	var out []GPU
	for _, g := range in.GPUs {
		if g.Vendor == v && !g.Virtual {
			out = append(out, g)
		}
	}
	return out
}

// ---------------------------------------------------------------- raw JSON

type rawInfo struct {
	OS struct {
		Caption, Version, Build string
		UBR                     int
		DisplayVersion          string
		EditionID               string
		Arch                    string
		Locale                  string
		TotalVisibleKB          uint64
	}
	System struct {
		Manufacturer, Model string
		PCSystemType        int
		Chassis             []int
		Batteries           int
	}
	CPUs []struct {
		Name, Manufacturer string
		Cores, Threads     int
		MaxMHz, L2KB, L3KB int
	}
	GPUs   []rawGPU
	Memory []struct {
		Bank, Locator                 string
		Capacity                      uint64
		Speed, Configured, SMBIOSType int
		FormFactor                    int
		Manufacturer, Part            string
	}
	Board struct{ Manufacturer, Product string }
	BIOS  struct{ Vendor, Version, Date string }
}

// Parse converts the detection script's JSON into Info (pure, testable).
func Parse(b []byte) (*Info, error) {
	var raws []rawInfo
	if err := core.DecodeJSONList(b, &raws); err != nil {
		return nil, err
	}
	if len(raws) == 0 {
		return nil, fmt.Errorf("hardware detection returned no data")
	}
	r := raws[0]
	in := &Info{Time: time.Now()}
	build, _ := strconv.Atoi(r.OS.Build)
	in.OS = OSInfo{Caption: r.OS.Caption, Version: r.OS.Version, Build: build, UBR: r.OS.UBR,
		DisplayVersion: r.OS.DisplayVersion, Edition: r.OS.EditionID, Arch: r.OS.Arch, Locale: r.OS.Locale,
		Windows11: build >= 22000}
	in.Manufacturer, in.Model = strings.TrimSpace(r.System.Manufacturer), strings.TrimSpace(r.System.Model)
	in.Laptop = isLaptop(r.System.PCSystemType, r.System.Chassis, r.System.Batteries)
	in.CPUCount = len(r.CPUs)
	if len(r.CPUs) > 0 {
		c := r.CPUs[0]
		in.CPU = AnalyzeCPU(c.Name, c.Manufacturer, c.Cores, c.Threads, c.MaxMHz, c.L3KB)
	}
	for _, g := range r.GPUs {
		in.GPUs = append(in.GPUs, buildGPU(g))
	}
	in.Hybrid = isHybrid(in.GPUs)
	var dimms []DIMM
	for _, m := range r.Memory {
		d := DIMM{Bank: strings.TrimSpace(m.Bank), Locator: strings.TrimSpace(m.Locator), Capacity: m.Capacity,
			SpeedMTs: m.Speed, ConfigMTs: m.Configured, SMBIOSType: m.SMBIOSType, FormFactor: m.FormFactor,
			Part: strings.TrimSpace(m.Part), Maker: strings.TrimSpace(m.Manufacturer)}
		d.Channel = channelOf(d.Locator, d.Bank)
		dimms = append(dimms, d)
	}
	in.Memory = AnalyzeMemory(dimms, in.CPU, in.Laptop)
	if in.Memory.TotalBytes == 0 {
		in.Memory.TotalBytes = r.OS.TotalVisibleKB * 1024
	}
	in.Board = strings.TrimSpace(r.Board.Manufacturer + " " + r.Board.Product)
	in.BIOS = strings.TrimSpace(r.BIOS.Vendor + " " + r.BIOS.Version)
	in.BIOSDate = r.BIOS.Date
	return in, nil
}

func isLaptop(pcType int, chassis []int, batteries int) bool {
	// PCSystemType 2 = Mobile. SMBIOS chassis 8,9,10,14,30,31,32 = portable/laptop/notebook/sub-notebook/tablet/convertible/detachable.
	if pcType == 2 {
		return true
	}
	for _, c := range chassis {
		switch c {
		case 8, 9, 10, 14, 30, 31, 32:
			return true
		}
	}
	return false
}

var pciRe = regexp.MustCompile(`(?i)VEN_([0-9A-F]{4})&DEV_([0-9A-F]{4})`)

func pciIDs(pnp string) (string, string) {
	m := pciRe.FindStringSubmatch(pnp)
	if m == nil {
		return "", ""
	}
	return strings.ToUpper(m[1]), strings.ToUpper(m[2])
}

func vendorFromID(id, text string) string {
	switch strings.ToUpper(id) {
	case "10DE":
		return VendorNVIDIA
	case "1002", "1022":
		return VendorAMD
	case "8086":
		return VendorIntel
	}
	t := strings.ToUpper(text)
	switch {
	case strings.Contains(t, "NVIDIA"):
		return VendorNVIDIA
	case strings.Contains(t, "AMD") || strings.Contains(t, "RADEON") || strings.Contains(t, "ADVANCED MICRO"):
		return VendorAMD
	case strings.Contains(t, "INTEL"):
		return VendorIntel
	}
	return VendorOther
}

func isVirtualGPU(name, ven string) bool {
	if ven == "" {
		return true // ROOT\ / SWD\ devices: Basic Display, Parsec, Hyper-V, IDD
	}
	n := strings.ToUpper(name)
	for _, k := range []string{"BASIC DISPLAY", "BASIC RENDER", "PARSEC", "VIRTUAL", "HYPER-V", "MIRAGE", "IDDCX", "SPACEDESK"} {
		if strings.Contains(n, k) {
			return true
		}
	}
	return false
}

// isIntegrated is a name heuristic: Intel UHD/Iris/Arc iGPU and AMD
// "Radeon(TM) Graphics"/"Radeon Vega" APUs are integrated.
func isIntegrated(vendor, name string) bool {
	n := strings.ToUpper(name)
	switch vendor {
	case VendorIntel:
		// Discrete Arc cards carry a model number (A750, B580, ...).
		if regexp.MustCompile(`ARC\(TM\)\s+[AB]\d{3}|ARC\s+[AB]\d{3}`).MatchString(n) {
			return false
		}
		return true
	case VendorAMD:
		if strings.Contains(n, "RX ") || strings.Contains(n, "RADEON PRO") || strings.Contains(n, "VII") {
			return false
		}
		return strings.Contains(n, "RADEON(TM) GRAPHICS") || strings.Contains(n, "RADEON GRAPHICS") ||
			strings.Contains(n, "VEGA") || strings.Contains(n, "RADEON(TM) 7") || strings.Contains(n, "RADEON(TM) 8") ||
			strings.Contains(n, "RADEON 7") || strings.Contains(n, "RADEON 8")
	}
	return false
}

func isHybrid(gs []GPU) bool {
	var integ, discrete bool
	for _, g := range gs {
		if g.Virtual {
			continue
		}
		if g.Integrated {
			integ = true
		} else {
			discrete = true
		}
	}
	return integ && discrete
}

// NVIDIAVersion converts the Windows driver version (32.0.16.2147) to the
// NVIDIA release number (621.47): last digit of the 3rd field + the 4th
// field zero-padded to 4 digits.
func NVIDIAVersion(win string) string {
	p := strings.Split(strings.TrimSpace(win), ".")
	if len(p) != 4 || len(p[2]) == 0 {
		return ""
	}
	f4, err := strconv.Atoi(p[3])
	if err != nil {
		return ""
	}
	s := p[2][len(p[2])-1:] + fmt.Sprintf("%04d", f4)
	if len(s) != 5 {
		return ""
	}
	return s[:3] + "." + s[3:]
}

// ---------------------------------------------------------------- CPU

var dualCCDX3D = []string{"7900X3D", "7950X3D", "9900X3D", "9950X3D"}

// AnalyzeCPU fills derived CPU facts.
func AnalyzeCPU(name, maker string, cores, threads, maxMHz, l3KB int) CPU {
	c := CPU{Name: strings.Join(strings.Fields(name), " "), Cores: cores, Threads: threads, MaxMHz: maxMHz, L3MB: l3KB / 1024}
	up := strings.ToUpper(c.Name + " " + maker)
	switch {
	case strings.Contains(up, "AMD") || strings.Contains(up, "AUTHENTICAMD"):
		c.Vendor = "AMD"
	case strings.Contains(up, "INTEL"):
		c.Vendor = "Intel"
	default:
		c.Vendor = "Other"
	}
	if strings.Contains(strings.ToUpper(c.Name), "X3D") {
		c.X3D = true
		for _, m := range dualCCDX3D {
			if strings.Contains(strings.ToUpper(c.Name), m) {
				c.DualCCDX3D = true
			}
		}
		if c.DualCCDX3D {
			c.Note = "dual-CCD X3D: only one CCD has 3D V-Cache. Keep the AMD chipset driver (3D V-Cache Performance Optimizer), Windows Game Mode ON and the Balanced power plan so CS2 is scheduled on the V-Cache CCD. Do not force-unpark cores."
		} else {
			c.Note = "single-CCD X3D: all cores share the V-Cache, no CCD parking or special scheduling is needed."
		}
	}
	c.MaxMemMTs, c.MaxMemType = OfficialMaxMemory(c.Name)
	if c.Vendor == "Intel" && c.MaxMemType == "DDR5" && !ultra2xRe.MatchString(c.Name) {
		c.MaxMemDDR4 = 3200
	}
	return c
}

var (
	ryzenRe   = regexp.MustCompile(`(?i)Ryzen\s+(?:Threadripper\s+)?\d\s+(?:PRO\s+)?(\d)(\d)\d{2}([A-Z0-9]*)`)
	intelRe   = regexp.MustCompile(`(?i)i[3579]-(\d{4,5})([A-Z]*)`)
	ultra2xRe = regexp.MustCompile(`(?i)Core\(TM\)\s+Ultra\s+\d\s+2\d{2}([A-Z]*)`)
)

// OfficialMaxMemory returns the CPU family's official max memory speed
// (MT/s) and type from a small built-in table. The table follows AMD/Intel
// spec pages as recalled during research and is UNVERIFIED per SKU;
// mobile parts return 0 (unknown) because they vary by OEM design.
func OfficialMaxMemory(name string) (int, string) {
	if m := ryzenRe.FindStringSubmatch(name); m != nil {
		suffix := strings.ToUpper(m[3])
		if strings.ContainsAny(suffix, "HU") && !strings.Contains(suffix, "X3D") {
			return 0, "" // mobile
		}
		switch m[1] {
		case "1":
			return 2666, "DDR4"
		case "2":
			return 2933, "DDR4"
		case "3", "4", "5":
			return 3200, "DDR4"
		case "7", "8":
			return 5200, "DDR5"
		case "9":
			return 5600, "DDR5"
		}
		return 0, ""
	}
	if m := ultra2xRe.FindStringSubmatch(name); m != nil {
		if strings.ContainsAny(strings.ToUpper(m[1]), "HUV") {
			return 0, ""
		}
		return 6400, "DDR5"
	}
	if m := intelRe.FindStringSubmatch(name); m != nil {
		num, suffix := m[1], strings.ToUpper(m[2])
		gen := 0
		if len(num) == 5 {
			gen, _ = strconv.Atoi(num[:2])
		} else {
			gen, _ = strconv.Atoi(num[:1])
		}
		mobile := strings.ContainsAny(suffix, "HUPY") && !strings.Contains(suffix, "K")
		i79 := strings.Contains(strings.ToLower(name), "i7-") || strings.Contains(strings.ToLower(name), "i9-")
		switch {
		case gen == 8 || gen == 9:
			if mobile {
				return 2666, "DDR4"
			}
			return 2666, "DDR4"
		case gen == 10:
			if mobile || i79 {
				return 2933, "DDR4"
			}
			return 2666, "DDR4"
		case gen == 11:
			if mobile {
				return 0, ""
			}
			return 3200, "DDR4"
		case gen == 12:
			if mobile {
				return 0, ""
			}
			return 4800, "DDR5"
		case gen == 13 || gen == 14:
			if mobile {
				return 0, ""
			}
			return 5600, "DDR5"
		}
	}
	return 0, ""
}

// ---------------------------------------------------------------- memory

// MemTypeName maps SMBIOS Type 17 Memory Type (DMTF DSP0134).
func MemTypeName(t int) string {
	switch t {
	case 24:
		return "DDR3"
	case 26:
		return "DDR4"
	case 27:
		return "LPDDR"
	case 28:
		return "LPDDR2"
	case 29:
		return "LPDDR3"
	case 30:
		return "LPDDR4"
	case 34:
		return "DDR5"
	case 35:
		return "LPDDR5"
	case 0, 2:
		return "Unknown"
	}
	return fmt.Sprintf("SMBIOS type %d", t)
}

var chanRes = []*regexp.Regexp{
	regexp.MustCompile(`(?i)CHANNEL\s*([A-H])\b`),
	regexp.MustCompile(`(?i)CHANNEL([A-H])`),
	regexp.MustCompile(`(?i)DIMM[_\s-]?([A-H])\d`),
	regexp.MustCompile(`(?i)^([A-H])\d$`),
	regexp.MustCompile(`(?i)CH\s*([A-H])\b`),
}

func channelOf(locator, bank string) string {
	for _, s := range []string{locator, bank} {
		for _, re := range chanRes {
			if m := re.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
				return strings.ToUpper(m[1])
			}
		}
	}
	return ""
}

// JEDEC low defaults that indicate XMP/EXPO was never enabled on a desktop.
func lowJEDEC(typ string, mts int) bool {
	switch typ {
	case "DDR4":
		return mts > 0 && mts <= 2666
	case "DDR5":
		return mts > 0 && mts <= 4800
	}
	return false
}

// AnalyzeMemory derives type, channels and the XMP/EXPO heuristic.
func AnalyzeMemory(dimms []DIMM, cpu CPU, laptop bool) MemInfo {
	m := MemInfo{DIMMs: dimms, XMP: "unknown"}
	var populated []DIMM
	for _, d := range dimms {
		if d.Capacity > 0 {
			populated = append(populated, d)
			m.TotalBytes += d.Capacity
		}
	}
	m.Count = len(populated)
	if m.Count == 0 {
		m.ChannelNote = "no DIMMs reported by SMBIOS"
		m.XMPNote = "no SMBIOS memory data"
		return m
	}
	m.Type = MemTypeName(populated[0].SMBIOSType)
	m.SpeedMTs, m.ConfigMTs = populated[0].SpeedMTs, populated[0].ConfigMTs
	for _, d := range populated {
		if d.FormFactor == 12 {
			m.SODIMM = true
		}
		if d.ConfigMTs > 0 && (m.ConfigMTs == 0 || d.ConfigMTs < m.ConfigMTs) {
			m.ConfigMTs = d.ConfigMTs
		}
	}
	// Channels.
	letters := map[string]bool{}
	unknown := 0
	for _, d := range populated {
		if d.Channel == "" {
			unknown++
		} else {
			letters[d.Channel] = true
		}
	}
	switch {
	case m.Count == 1:
		m.Channels = 1
		m.ChannelNote = "one module = single channel (half the memory bandwidth)"
		if strings.HasPrefix(m.Type, "LPDDR") {
			m.Channels = 0
			m.ChannelNote = "soldered LPDDR reports as one device; channel count cannot be derived"
		}
	case unknown == 0 && len(letters) >= 2:
		m.Channels = 2
		m.ChannelNote = fmt.Sprintf("modules on channels %s (from SMBIOS locator strings)", strings.Join(sortedKeys(letters), "+"))
	case unknown == 0 && len(letters) == 1:
		m.Channels = 1
		m.ChannelNote = "all modules report the same channel letter — likely installed in the wrong slots (single channel); check the motherboard manual (usually A2+B2)"
	default:
		if m.Count%2 == 0 {
			m.Channels = 2
			m.ChannelNote = fmt.Sprintf("%d modules; slot labels are not parseable, dual channel assumed (unverified)", m.Count)
		} else {
			m.ChannelNote = fmt.Sprintf("%d modules with unparseable slot labels — channel layout unknown", m.Count)
		}
	}
	m.XMP, m.XMPNote = xmpVerdict(m, cpu, laptop)
	return m
}

func xmpVerdict(m MemInfo, cpu CPU, laptop bool) (string, string) {
	const label = "heuristic from SMBIOS speeds (not a BIOS readout): "
	if m.ConfigMTs == 0 {
		return "unknown", label + "configured speed not reported"
	}
	if laptop || m.SODIMM || strings.HasPrefix(m.Type, "LPDDR") {
		return "not-applicable", label + "laptop/SODIMM/LPDDR memory — XMP/EXPO is usually not offered; running at " + strconv.Itoa(m.ConfigMTs) + " MT/s"
	}
	max := 0
	if cpu.MaxMemType == m.Type {
		max = cpu.MaxMemMTs
	} else if m.Type == "DDR4" && cpu.MaxMemDDR4 > 0 {
		max = cpu.MaxMemDDR4
	}
	switch {
	case max > 0 && m.ConfigMTs > max:
		return "likely-on", fmt.Sprintf("%sconfigured %d MT/s is above the CPU's official max %d MT/s, so an XMP/EXPO (or manual) profile is active", label, m.ConfigMTs, max)
	case max > 0 && m.ConfigMTs == max && m.SpeedMTs > m.ConfigMTs:
		return "platform-limit", fmt.Sprintf("%smodules are rated %d MT/s but run at the CPU's official max %d MT/s; enabling XMP/EXPO may allow more (stability not guaranteed)", label, m.SpeedMTs, max)
	case lowJEDEC(m.Type, m.ConfigMTs) && (max == 0 || max > m.ConfigMTs):
		return "likely-off", fmt.Sprintf("%s%d MT/s is a low JEDEC default for %s — XMP/EXPO is probably not enabled; check the BIOS", label, m.ConfigMTs, m.Type)
	case m.ConfigMTs < m.SpeedMTs && (max == 0 || m.ConfigMTs < max):
		return "possibly-off", fmt.Sprintf("%smodules report %d MT/s capability but run at %d MT/s; check XMP/EXPO in the BIOS", label, m.SpeedMTs, m.ConfigMTs)
	case max == 0:
		return "unknown", fmt.Sprintf("%sCPU memory spec unknown; running at %d MT/s", label, m.ConfigMTs)
	}
	return "unknown", fmt.Sprintf("%srunning at %d MT/s (≤ CPU official max %d); cannot tell whether a profile is enabled", label, m.ConfigMTs, max)
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---------------------------------------------------------------- detection + cache

var (
	cacheMu sync.Mutex
	cached  *Info
	// modernStandby is swapped in tests.
	modernStandby = ModernStandby
)

// Detect runs (once per process) the hardware detection.
func Detect(c *cli.Ctx) (*Info, error) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if cached != nil {
		return cached, nil
	}
	out, err := core.PowerShell(c, c.Run, "@("+detectScript+") | ConvertTo-Json -Depth 6 -Compress")
	if err != nil {
		return nil, fmt.Errorf("hardware detection (CIM) failed: %w", err)
	}
	in, err := Parse(out)
	if err != nil {
		return nil, err
	}
	if len(in.GPUs) == 0 {
		devs, err := EnumDisplayAdapters()
		if err != nil {
			in.Notes = append(in.Notes, "display adapter enumeration failed: "+err.Error())
		}
		in.GPUs = gpusFromDevices(c.Reg, devs)
		in.Hybrid = isHybrid(in.GPUs)
	}
	if ms, err := modernStandby(); err == nil {
		in.ModernStandby = &ms
	}
	cached = in
	writeDiskCache(c, in)
	return in, nil
}

// ResetCache drops the in-process cache (tests, or after hardware changes).
func ResetCache() {
	cacheMu.Lock()
	cached = nil
	cacheMu.Unlock()
}

func cachePath(c *cli.Ctx) string { return filepath.Join(c.Paths.Data, "cache", "hardware.json") }

func writeDiskCache(c *cli.Ctx, in *Info) {
	if c.Paths.Data == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(cachePath(c)), 0o755)
	_ = core.WriteJSONFile(cachePath(c), in)
}

func readDiskCache(c *cli.Ctx, maxAge time.Duration) *Info {
	b, err := os.ReadFile(cachePath(c))
	if err != nil {
		return nil
	}
	var in Info
	if json.Unmarshal(b, &in) != nil || time.Since(in.Time) > maxAge {
		return nil
	}
	return &in
}

// Banner returns a short System/CPU/GPU/RAM header for the menu. It uses
// the in-process cache, then a disk cache (<24h), and only then detects.
func Banner(c *cli.Ctx) [][2]string {
	cacheMu.Lock()
	in := cached
	cacheMu.Unlock()
	if in == nil {
		in = readDiskCache(c, 24*time.Hour)
	}
	if in == nil {
		var err error
		if in, err = Detect(c); err != nil {
			return [][2]string{{"System", "hardware detection unavailable"}}
		}
	}
	gpu := "n/a"
	if g := in.PrimaryGPU(); g != nil {
		gpu = g.Name
		if g.VendorVersion != "" {
			gpu += " (driver " + g.VendorVersion + ")"
		}
	}
	osName := strings.TrimPrefix(in.OS.Caption, "Microsoft ")
	if in.OS.DisplayVersion != "" {
		osName += " " + in.OS.DisplayVersion
	}
	return [][2]string{
		{"System", fmt.Sprintf("%s (build %d.%d)", osName, in.OS.Build, in.OS.UBR)},
		{"CPU", fmt.Sprintf("%s (%dC/%dT)", in.CPU.Name, in.CPU.Cores, in.CPU.Threads)},
		{"GPU", gpu},
		{"RAM", MemorySummary(in.Memory)},
	}
}

// MemorySummary renders e.g. "32 GB DDR4-3600, 2 DIMMs, dual channel".
func MemorySummary(m MemInfo) string {
	if m.TotalBytes == 0 {
		return "n/a"
	}
	s := fmt.Sprintf("%s %s", gib(m.TotalBytes), m.Type)
	if m.ConfigMTs > 0 {
		s += fmt.Sprintf("-%d", m.ConfigMTs)
	}
	if m.Count > 0 {
		s += fmt.Sprintf(", %d module(s)", m.Count)
	}
	switch m.Channels {
	case 1:
		s += ", single channel"
	case 2:
		s += ", dual channel"
	}
	return s
}

func gib(b uint64) string {
	g := float64(b) / (1 << 30)
	if g >= 10 {
		return fmt.Sprintf("%.0f GB", g)
	}
	return fmt.Sprintf("%.1f GB", g)
}

// ---------------------------------------------------------------- GPUs

type rawGPU struct {
	Name, Compat, DriverVersion, DriverDate, PNP string
	AdapterRAM, QwMemorySize                     uint64
	HRes, VRes, Refresh                          int
	Error                                        int
}

func buildGPU(g rawGPU) GPU {
	gpu := GPU{Name: strings.TrimSpace(g.Name), DriverVersion: g.DriverVersion, DriverDate: normDate(g.DriverDate), PNP: g.PNP, RefreshHz: g.Refresh}
	gpu.VendorID, gpu.DeviceID = pciIDs(g.PNP)
	gpu.Vendor = vendorFromID(gpu.VendorID, g.Compat+" "+g.Name)
	gpu.Virtual = isVirtualGPU(gpu.Name, gpu.VendorID)
	gpu.Integrated = isIntegrated(gpu.Vendor, gpu.Name)
	gpu.VRAMBytes = g.QwMemorySize
	if gpu.VRAMBytes == 0 {
		gpu.VRAMBytes = g.AdapterRAM // uint32-capped (max 4 GB) — only a fallback
	}
	if g.HRes > 0 {
		gpu.Resolution = fmt.Sprintf("%dx%d", g.HRes, g.VRes)
	}
	switch gpu.Vendor {
	case VendorNVIDIA:
		gpu.VendorVersion = NVIDIAVersion(g.DriverVersion)
	case VendorIntel:
		gpu.VendorVersion = g.DriverVersion
	}
	return gpu
}

// normDate converts the driver class key's "M-D-YYYY" to "YYYY-MM-DD".
func normDate(s string) string {
	p := strings.Split(strings.TrimSpace(s), "-")
	if len(p) == 3 && len(p[2]) == 4 {
		m, e1 := strconv.Atoi(p[0])
		d, e2 := strconv.Atoi(p[1])
		if e1 == nil && e2 == nil {
			return fmt.Sprintf("%s-%02d-%02d", p[2], m, d)
		}
	}
	return s
}

const classRoot = `SYSTEM\CurrentControlSet\Control\Class\`

// classDisplay is the display adapter class key (driver facts per adapter).
const classDisplay = classRoot + `{4d36e968-e325-11ce-bfc1-08002be10318}`

type classEntry struct {
	key, matching, version, date string
	vram                         uint64
}

func readDisplayClass(reg core.Registry) []classEntry {
	subs, _ := reg.Subkeys("HKLM", classDisplay)
	var out []classEntry
	for _, s := range subs {
		if len(s) != 4 { // 0000, 0001, ... (skip "Properties", "Configuration")
			continue
		}
		key := classDisplay + `\` + s
		e := classEntry{key: key}
		if v, err := reg.Get("HKLM", key, "MatchingDeviceId"); err == nil && v.Exists {
			e.matching = strings.ToUpper(v.Str)
		}
		if v, err := reg.Get("HKLM", key, "DriverVersion"); err == nil && v.Exists {
			e.version = v.Str
		}
		if v, err := reg.Get("HKLM", key, "DriverDate"); err == nil && v.Exists {
			e.date = v.Str
		}
		e.vram = regBytes(reg, key, "HardwareInformation.qwMemorySize")
		if e.vram == 0 {
			e.vram = regBytes(reg, key, "HardwareInformation.MemorySize")
		}
		out = append(out, e)
	}
	return out
}

// QuickGPUs lists the adapters from DXGI and the registry only: no WMI and no
// PowerShell, so it is cheap enough to run before every benchmark capture.
func QuickGPUs(reg core.Registry) []GPU {
	devs, _ := EnumDisplayAdapters()
	return gpusFromDevices(reg, devs)
}

// gpusFromDevices combines DXGI adapters with driver facts from the class
// key, matched by PCI vendor/device (and subsystem when present).
func gpusFromDevices(reg core.Registry, devs []DisplayDevice) []GPU {
	class := readDisplayClass(reg)
	var out []GPU
	for _, d := range devs {
		if d.Software {
			continue // Microsoft Basic Render Driver
		}
		vd := fmt.Sprintf("VEN_%04X&DEV_%04X", d.VendorID, d.DeviceID)
		ss := fmt.Sprintf("SUBSYS_%08X", d.SubSysID)
		g := rawGPU{Name: d.Name, PNP: `PCI\` + vd + "&" + ss, QwMemorySize: d.VRAM}
		best := -1
		for i, e := range class {
			if !strings.Contains(e.matching, vd) {
				continue
			}
			if best < 0 || strings.Contains(e.matching, ss) {
				best = i
			}
		}
		if best >= 0 {
			g.DriverVersion, g.DriverDate = class[best].version, class[best].date
			if class[best].vram > g.QwMemorySize {
				g.QwMemorySize = class[best].vram
			}
		}
		out = append(out, buildGPU(g))
	}
	return out
}

// regBytes reads a size stored as QWORD/DWORD or as little-endian BINARY.
func regBytes(reg core.Registry, key, name string) uint64 {
	v, err := reg.Get("HKLM", key, name)
	if err != nil || !v.Exists {
		return 0
	}
	switch v.Type {
	case "QWORD", "DWORD":
		return v.Num
	case "BINARY":
		var n uint64
		for i := len(v.Bin) - 1; i >= 0 && i < 8; i-- {
			n = n<<8 | uint64(v.Bin[i])
		}
		if len(v.Bin) > 8 {
			return 0
		}
		return n
	}
	return 0
}

// SetModernStandbyProbe replaces the Modern Standby probe (tests in other
// packages) and returns a restore function.
func SetModernStandbyProbe(f func() (bool, error)) (restore func()) {
	old := modernStandby
	modernStandby = f
	return func() { modernStandby = old }
}
