package win

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

const (
	amdChipsetURL   = "https://www.amd.com/en/support/download/drivers.html"
	intelDSAURL     = "https://www.intel.com/content/www/us/en/support/intel-driver-support-assistant.html"
	amdX3DGameBarKB = "https://www.pcworld.com/article/1524857/how-to-use-amds-ryzen-7000-v-cache-on-windows.html"
)

// Driver is one signed driver row (Win32_PnPSignedDriver).
type Driver struct {
	DeviceName    string `json:"DeviceName"`
	DriverVersion string `json:"DriverVersion"`
	DriverDate    string `json:"DriverDate"`
	Manufacturer  string `json:"Manufacturer"`
	InfName       string `json:"InfName"`
}

// HWInfo is the raw hardware query result.
type HWInfo struct {
	BoardMfg     string   `json:"BoardMfg"`
	BoardProduct string   `json:"BoardProduct"`
	BIOS         string   `json:"BIOS"`
	BIOSDate     string   `json:"BIOSDate"`
	CPU          string   `json:"CPU"`
	CPUVendor    string   `json:"CPUVendor"`
	Chassis      []int    `json:"Chassis"`
	Drivers      []Driver `json:"Drivers"`
	Missing      []string `json:"Missing"`
}

const chipsetScript = `$b=Get-CimInstance Win32_BaseBoard|Select-Object -First 1;$bi=Get-CimInstance Win32_BIOS|Select-Object -First 1;` +
	`$p=Get-CimInstance Win32_Processor|Select-Object -First 1;$e=Get-CimInstance Win32_SystemEnclosure|Select-Object -First 1;` +
	`$d=Get-CimInstance Win32_PnPSignedDriver -Filter "Manufacturer LIKE '%AMD%' OR Manufacturer LIKE '%Advanced Micro%' OR Manufacturer LIKE '%Intel%'"|` +
	`Select-Object DeviceName,DriverVersion,@{n='DriverDate';e={if($_.DriverDate){$_.DriverDate.ToString('yyyy-MM-dd')}}},Manufacturer,InfName;` +
	`$m=Get-CimInstance Win32_PnPEntity -Filter "ConfigManagerErrorCode=28"|ForEach-Object{$_.Name+' ['+$_.PNPDeviceID+']'};` +
	`[pscustomobject]@{BoardMfg=$b.Manufacturer;BoardProduct=$b.Product;BIOS=$bi.SMBIOSBIOSVersion;` +
	`BIOSDate=$(if($bi.ReleaseDate){$bi.ReleaseDate.ToString('yyyy-MM-dd')});CPU=$p.Name;CPUVendor=$p.Manufacturer;` +
	`Chassis=@($e.ChassisTypes);Drivers=@($d);Missing=@($m)}`

// ChipsetReport is the `windows chipset` result.
type ChipsetReport struct {
	HWInfo
	Platform        string   `json:"platform"` // AMD, Intel, unknown
	Laptop          bool     `json:"laptop"`
	ChipsetPackage  string   `json:"chipsetPackage"` // uninstall entry DisplayName + version
	KeyDrivers      []Driver `json:"keyDrivers"`
	DualCCDX3D      bool     `json:"dualCcdX3D"`
	X3DOptimizer    bool     `json:"x3dOptimizerDriver"`
	Recommendations []string `json:"recommendations"`
	Downloads       []string `json:"downloads"`
}

var (
	amdKey   = regexp.MustCompile(`(?i)AMD (PSP|GPIO|SMBus|I2C|PCI|PPM Provisioning|3D V-Cache|Special Tools|Ryzen Power|Chipset)`)
	intelKey = regexp.MustCompile(`(?i)Intel\(R\) .*(SMBus|LPC|eSPI|Management Engine|Serial IO|Chipset|PCI Express Root Port|Dynamic Tuning|GNA|Thermal)`)
	dualX3D  = regexp.MustCompile(`(?i)Ryzen 9 (7900X3D|7950X3D|9900X3D|9950X3D)`)
)

func uninstallEntry(reg core.Registry, pattern *regexp.Regexp) string {
	for _, base := range []string{`SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`} {
		subs, _ := reg.Subkeys("HKLM", base)
		for _, s := range subs {
			n, _ := reg.Get("HKLM", base+`\`+s, "DisplayName")
			if n.Exists && pattern.MatchString(n.Str) {
				v, _ := reg.Get("HKLM", base+`\`+s, "DisplayVersion")
				return strings.TrimSpace(n.Str + " " + v.Str)
			}
		}
	}
	return ""
}

// BuildChipsetReport interprets the hardware info (pure, testable).
func BuildChipsetReport(h HWInfo, reg core.Registry) ChipsetReport {
	r := ChipsetReport{HWInfo: h, Platform: "unknown"}
	switch {
	case strings.Contains(strings.ToLower(h.CPUVendor), "amd") || strings.Contains(h.CPU, "AMD"):
		r.Platform = "AMD"
		r.ChipsetPackage = uninstallEntry(reg, regexp.MustCompile(`(?i)^AMD Chipset Software`))
		r.Downloads = append(r.Downloads, amdChipsetURL+" (Chipsets → your socket/chipset)")
		for _, d := range h.Drivers {
			if amdKey.MatchString(d.DeviceName) {
				r.KeyDrivers = append(r.KeyDrivers, d)
				if strings.Contains(strings.ToLower(d.DeviceName), "3d v-cache") {
					r.X3DOptimizer = true
				}
			}
		}
	case strings.Contains(strings.ToLower(h.CPUVendor), "intel") || strings.Contains(h.CPU, "Intel"):
		r.Platform = "Intel"
		r.ChipsetPackage = uninstallEntry(reg, regexp.MustCompile(`(?i)Intel.*Chipset Device Software`))
		r.Downloads = append(r.Downloads, intelDSAURL+" (Intel Driver & Support Assistant)")
		for _, d := range h.Drivers {
			if intelKey.MatchString(d.DeviceName) {
				r.KeyDrivers = append(r.KeyDrivers, d)
			}
		}
	}
	for _, t := range h.Chassis {
		switch t {
		case 8, 9, 10, 11, 12, 14, 18, 21, 30, 31, 32:
			r.Laptop = true
		}
	}
	r.DualCCDX3D = dualX3D.MatchString(h.CPU)
	if r.Laptop {
		r.Recommendations = append(r.Recommendations, "Laptop: prefer the OEM's support page for chipset/power drivers (OEM-customised); "+
			fmt.Sprintf("board %s %s", h.BoardMfg, h.BoardProduct))
	}
	if r.Platform == "AMD" && r.ChipsetPackage == "" {
		r.Recommendations = append(r.Recommendations, "AMD Chipset Software not found in installed programs — install the current package from AMD")
	}
	if r.Platform == "Intel" && len(r.KeyDrivers) == 0 {
		r.Recommendations = append(r.Recommendations, "no Intel chipset/ME drivers detected — Windows may be using generic drivers; check Intel DSA or the board vendor")
	}
	if r.DualCCDX3D {
		r.Recommendations = append(r.Recommendations, "Dual-CCD X3D CPU: core parking needs the AMD chipset driver (3D V-Cache Performance Optimizer), Game Mode ON and Xbox Game Bar installed — never remove Game Bar ("+amdX3DGameBarKB+")")
		if !r.X3DOptimizer {
			r.Recommendations = append(r.Recommendations, "AMD 3D V-Cache Performance Optimizer driver not detected — reinstall the AMD chipset package")
		}
	}
	if len(h.Missing) > 0 {
		r.Recommendations = append(r.Recommendations, fmt.Sprintf("%d device(s) have no driver (error 28) — see 'missing' list", len(h.Missing)))
	}
	if h.BIOSDate != "" {
		r.Recommendations = append(r.Recommendations, "BIOS "+h.BIOS+" dated "+h.BIOSDate+": check the board vendor's support page for updates (cs2opt never flashes firmware)")
	}
	return r
}

func runChipset(c *cli.Ctx, args []string) error {
	fs := c.Flags("windows chipset", "Detects board, CPU and chipset drivers and links official downloads. Never downloads or installs drivers.")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	sp := c.UI.Spin("querying board, CPU and drivers (WMI)")
	var hs []HWInfo
	err := psJSON(core.WithTimeout(c, core.TimeoutSlow), c.Run, chipsetScript, &hs)
	sp.Stop()
	if err != nil {
		return fmt.Errorf("hardware query failed: %w", err)
	}
	if len(hs) == 0 {
		return fmt.Errorf("hardware query returned nothing")
	}
	r := BuildChipsetReport(hs[0], c.Reg)
	return c.Emit(r, func() {
		u := c.UI
		u.Header("Board, CPU and chipset")
		pkg := r.ChipsetPackage
		if pkg == "" {
			pkg = "(not found in installed programs)"
		}
		u.KV([][2]string{{"Board", r.BoardMfg + " " + r.BoardProduct}, {"BIOS", r.BIOS + " " + r.BIOSDate}, {"CPU", r.CPU},
			{"Platform", r.Platform}, {"Laptop", fmt.Sprint(r.Laptop)}, {"Chipset package", pkg}})
		var rows [][]string
		for _, d := range r.KeyDrivers {
			rows = append(rows, []string{d.DeviceName, d.DriverVersion, d.DriverDate, d.InfName})
		}
		if len(rows) > 0 {
			u.Table([]string{"DEVICE", "VERSION", "DATE", "INF"}, rows)
		}
		for _, m := range r.Missing {
			u.Warn("no driver: %s", m)
		}
		for _, rec := range r.Recommendations {
			u.Info("%s", rec)
		}
		for _, d := range r.Downloads {
			u.Println("  download: " + d)
		}
	})
}
