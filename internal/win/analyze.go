package win

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/hw"
	"github.com/Zazzop/cs2opt/internal/win/pnp"
)

const ntCurrentVersion = `SOFTWARE\Microsoft\Windows NT\CurrentVersion`

// OSInfo describes the Windows installation.
type OSInfo struct {
	Product string `json:"product"`
	Edition string `json:"edition"`
	Version string `json:"displayVersion"`
	Build   int    `json:"build"`
	UBR     int    `json:"ubr"`
}

// ReadOS reads version info from the registry (locale independent).
func ReadOS(reg core.Registry) OSInfo {
	get := func(n string) core.RegValue { v, _ := reg.Get("HKLM", ntCurrentVersion, n); return v }
	o := OSInfo{Product: get("ProductName").Str, Edition: get("EditionID").Str, Version: get("DisplayVersion").Str}
	if o.Version == "" {
		o.Version = get("ReleaseId").Str
	}
	o.Build, _ = strconv.Atoi(get("CurrentBuildNumber").Str)
	if o.Build == 0 {
		o.Build, _ = strconv.Atoi(get("CurrentBuild").Str)
	}
	o.UBR = int(get("UBR").Num)
	// ProductName still says "Windows 10" on Windows 11 (documented quirk).
	if o.Build >= 22000 && strings.Contains(o.Product, "Windows 10") {
		o.Product = strings.Replace(o.Product, "Windows 10", "Windows 11", 1)
	}
	return o
}

func keyExists(reg core.Registry, hive, parent, child string) bool {
	subs, _ := reg.Subkeys(hive, parent)
	for _, s := range subs {
		if strings.EqualFold(s, child) {
			return true
		}
	}
	return false
}

// PendingReboot lists reboot-pending indicators.
func PendingReboot(reg core.Registry) []string {
	var r []string
	if keyExists(reg, "HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update`, "RebootRequired") {
		r = append(r, "Windows Update requires a reboot")
	}
	if keyExists(reg, "HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing`, "RebootPending") {
		r = append(r, "component servicing (CBS) reboot pending")
	}
	if v, _ := reg.Get("HKLM", `SYSTEM\CurrentControlSet\Control\Session Manager`, "PendingFileRenameOperations"); v.Exists && len(v.Strs) > 0 {
		r = append(r, "file rename operations pending (weak signal: often from installers)")
	}
	return r
}

// SystemProtection reports System Restore state for the system drive.
func SystemProtection(reg core.Registry, drive string) (string, string) {
	if v, _ := reg.Get("HKLM", `SOFTWARE\Policies\Microsoft\Windows NT\SystemRestore`, "DisableSR"); v.Exists && v.Num == 1 {
		return "off", "disabled by policy (DisableSR=1)"
	}
	v, err := reg.Get("HKLM", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\SPP\Clients`, "{09F7EDC5-294E-4180-AF6A-FB0E6A0E9513}")
	if err != nil {
		return "unknown", "needs administrator rights to read (" + err.Error() + ")"
	}
	if !v.Exists {
		return "off", "no volume is protected (SPP client list empty)"
	}
	letter := strings.TrimSuffix(strings.ToUpper(drive), `\`)
	marker := "(" + strings.TrimSuffix(letter, ":") + "%3A)"
	all := strings.ToUpper(strings.Join(append(v.Strs, v.Str), "|"))
	if strings.Contains(all, strings.ToUpper(marker)) {
		return "on", "System Protection is enabled for " + letter
	}
	return "off", "System Protection is not enabled for " + letter + " (best-effort check)"
}

// Security is the read-only anti-cheat prerequisite state.
type Security struct {
	SecureBoot string `json:"secureBoot"` // on/off/unknown (legacy BIOS = off)
	TPM20      string `json:"tpm20"`      // present/absent/unknown
	VBS        string `json:"vbs"`        // running/enabled-not-running/off/unknown
	HVCI       string `json:"hvci"`       // running/off/unknown
	DMAProtect string `json:"iommuDma"`   // available/not-available/unknown
	Note       string `json:"note"`
	// Cert is only read when Secure Boot is on.
	Cert        *SecureBootCert `json:"secureBootCertificates,omitempty"`
	FaceitReady bool            `json:"faceitBaseline"` // TPM 2.0 + Secure Boot
}

type deviceGuard struct {
	VirtualizationBasedSecurityStatus int   `json:"VirtualizationBasedSecurityStatus"`
	SecurityServicesRunning           []int `json:"SecurityServicesRunning"`
	AvailableSecurityProperties       []int `json:"AvailableSecurityProperties"`
}

// ReadSecurity checks FACEIT prerequisites without changing anything.
func ReadSecurity(c *cli.Ctx) Security {
	s := Security{SecureBoot: "unknown", TPM20: "unknown", VBS: "unknown", HVCI: "unknown", DMAProtect: "unknown",
		Note: "read-only: cs2opt never changes TPM, Secure Boot, VBS/HVCI or BIOS settings"}
	if v, err := c.Reg.Get("HKLM", `SYSTEM\CurrentControlSet\Control\SecureBoot\State`, "UEFISecureBootEnabled"); err == nil {
		switch {
		case v.Exists && v.Num == 1:
			s.SecureBoot = "on"
		case v.Exists:
			s.SecureBoot = "off"
		default:
			s.SecureBoot = "off (legacy BIOS/CSM or not reported)"
		}
	}
	if s.SecureBoot == "on" {
		cert := readSecureBootCert(c.Reg)
		s.Cert = &cert
	}
	if devs, err := pnp.Enumerate(false); err == nil {
		s.TPM20 = TPMState(devs)
	}
	var dg []deviceGuard
	if err := psJSON(c, c.Run, `Get-CimInstance -Namespace root\Microsoft\Windows\DeviceGuard -ClassName Win32_DeviceGuard | Select-Object VirtualizationBasedSecurityStatus,SecurityServicesRunning,AvailableSecurityProperties`, &dg); err == nil && len(dg) > 0 {
		switch dg[0].VirtualizationBasedSecurityStatus {
		case 2:
			s.VBS = "running"
		case 1:
			s.VBS = "enabled-not-running"
		default:
			s.VBS = "off"
		}
		s.HVCI = "off"
		for _, x := range dg[0].SecurityServicesRunning {
			if x == 2 {
				s.HVCI = "running"
			}
		}
		s.DMAProtect = "not-available"
		for _, x := range dg[0].AvailableSecurityProperties {
			if x == 3 {
				s.DMAProtect = "available"
			}
		}
	}
	s.FaceitReady = s.SecureBoot == "on" && s.TPM20 == "present"
	return s
}

// TPMState detects TPM 2.0 from present devices: the TPM driver service is
// "TPM" and TPM 2.0 chips expose the compatible ID ACPI\MSFT0101 (discrete
// chips have vendor hardware IDs such as ACPI\STM0125). Locale independent.
func TPMState(devs []pnp.Device) string {
	state := "absent"
	for _, d := range devs {
		if !d.Present || !strings.EqualFold(d.Service, "TPM") {
			continue
		}
		state = "present (version unknown)"
		for _, h := range append(append([]string{}, d.HardwareIDs...), d.CompatibleIDs...) {
			if strings.EqualFold(h, `ACPI\MSFT0101`) || strings.EqualFold(h, "*MSFT0101") {
				return "present"
			}
		}
	}
	return state
}

// Analysis is the result of `windows analyze`.
type Analysis struct {
	OS               OSInfo             `json:"os"`
	Support          *hw.WindowsSupport `json:"support,omitempty"`
	PendingReboot    []string           `json:"pendingReboot"`
	SystemDrive      string             `json:"systemDrive"`
	FreeBytes        uint64             `json:"freeBytes"`
	TotalBytes       uint64             `json:"totalBytes"`
	SystemProtection string             `json:"systemProtection"`
	ProtectionNote   string             `json:"systemProtectionNote"`
	Security         Security           `json:"security"`
	TweaksApplied    int                `json:"tweaksApplied"`
	TweaksTotal      int                `json:"tweaksTotal"`
	Placebo          []PlaceboFinding   `json:"placeboTweaks"`
	Warnings         []string           `json:"warnings"`
}

// DiskFree is swapped in tests.
var DiskFree = diskFree

func systemDrive() string {
	d := os.Getenv("SystemDrive")
	if d == "" {
		d = "C:"
	}
	return d
}

// Analyze collects the read-only Windows state.
func Analyze(c *cli.Ctx) Analysis {
	a := Analysis{OS: ReadOS(c.Reg), PendingReboot: PendingReboot(c.Reg), SystemDrive: systemDrive()}
	a.FreeBytes, a.TotalBytes, _ = DiskFree(a.SystemDrive + `\`)
	a.SystemProtection, a.ProtectionNote = SystemProtection(c.Reg, a.SystemDrive)
	a.Security = ReadSecurity(c)
	for _, t := range catalog {
		if Evaluate(c.Reg, t).State == "applied" {
			a.TweaksApplied++
		}
	}
	a.TweaksTotal = len(catalog)
	a.Placebo = FindPlacebo(c.Reg)
	if s, ok := hw.SupportOf(a.OS.Build, a.OS.Edition, time.Now()); ok {
		a.Support = &s
		if s.State == hw.SupportEnded || s.State == hw.SupportEnding || s.State == hw.SupportESU {
			a.Warnings = append(a.Warnings, s.Text)
		}
	}
	if a.Security.SecureBoot != "on" {
		a.Warnings = append(a.Warnings, "Secure Boot is not on — FACEIT AC requires it (enable in UEFI firmware setup; cs2opt does not change it)")
	}
	if a.Security.TPM20 != "present" {
		a.Warnings = append(a.Warnings, "TPM 2.0 not detected — FACEIT AC requires it (enable fTPM/PTT in firmware)")
	}
	if a.Security.VBS != "running" && a.Security.VBS != "unknown" {
		a.Warnings = append(a.Warnings, "VBS is not running — FACEIT requires VBS/IOMMU for some accounts (rolling out); do not disable it")
	}
	if a.TotalBytes > 0 && freeLow(a.FreeBytes, a.TotalBytes) {
		a.Warnings = append(a.Warnings, fmt.Sprintf("low free space on %s: %s free", a.SystemDrive, human(a.FreeBytes)))
	}
	if a.SystemProtection == "off" {
		a.Warnings = append(a.Warnings, "System Protection is off — no restore points can be created (enable it in System Properties > System Protection)")
	}
	return a
}

func freeLow(free, total uint64) bool {
	return free < 20<<30 || free*100/total < 10
}

func human(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

func supportText(s *hw.WindowsSupport) string {
	if s == nil {
		return "not checked (Windows Server)"
	}
	return s.State + ": " + s.Text
}

func runAnalyze(c *cli.Ctx, args []string) error {
	fs := c.Flags("windows analyze", "")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	sp := c.UI.Spin("reading Windows state")
	a := Analyze(c)
	sp.Stop()
	return c.Emit(a, func() {
		u := c.UI
		u.Header("Windows")
		reboot := "no"
		if len(a.PendingReboot) > 0 {
			reboot = strings.Join(a.PendingReboot, "; ")
		}
		u.KV([][2]string{
			{"Product", fmt.Sprintf("%s (%s)", a.OS.Product, a.OS.Edition)},
			{"Version", fmt.Sprintf("%s build %d.%d", a.OS.Version, a.OS.Build, a.OS.UBR)},
			{"Security updates", supportText(a.Support)},
			{"Pending reboot", reboot},
			{"Free space " + a.SystemDrive, fmt.Sprintf("%s of %s", human(a.FreeBytes), human(a.TotalBytes))},
			{"System Protection", a.SystemProtection + " — " + a.ProtectionNote},
			{"Tweak catalog", fmt.Sprintf("%d/%d applied (cs2opt windows tweaks list)", a.TweaksApplied, a.TweaksTotal)},
		})
		u.Header("Anti-cheat prerequisites (FACEIT) — read-only")
		cert := "n/a"
		if a.Security.Cert != nil {
			cert = a.Security.Cert.label()
		}
		u.KV([][2]string{
			{"Secure Boot", a.Security.SecureBoot},
			{"Secure Boot certificates (2023)", cert},
			{"TPM 2.0", a.Security.TPM20},
			{"VBS", a.Security.VBS},
			{"HVCI (Memory integrity)", a.Security.HVCI},
			{"IOMMU / DMA protection", a.Security.DMAProtect},
		})
		u.Println("  " + a.Security.Note)
		if len(a.Placebo) > 0 {
			u.Header("Placebo tweaks found (reset: cs2opt windows tweaks defaults --placebo)")
			for _, p := range a.Placebo {
				u.Println(fmt.Sprintf("  %s = %s (default %s): %s", p.Target, p.Current, p.Default, p.Why))
			}
		}
		for _, w := range a.Warnings {
			u.Warn("%s", w)
		}
	})
}
