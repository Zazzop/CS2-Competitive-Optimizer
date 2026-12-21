package hw

import (
	"fmt"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
)

const module = "hardware"

func init() {
	advice.Register(advice.Check{Name: "hardware: memory, CPU topology, GPU layout", Module: module, Run: Findings})
}

// Commands returns the hardware command group.
func Commands() []*cli.Command {
	return []*cli.Command{
		{Path: "hardware analyze", Summary: "Detect OS, CPU (X3D), GPUs (hybrid), RAM (DDR4/5, channels, XMP heuristic), board, Modern Standby", Run: runAnalyze},
	}
}

type analyzeResult struct {
	*Info
	Findings []advice.Finding `json:"findings"`
}

func runAnalyze(c *cli.Ctx, args []string) error {
	fs := c.Flags("hardware analyze", "Read-only. Uses CIM (WMI) and documented Win32 APIs; no kernel driver is loaded.")
	refresh := fs.Bool("refresh", false, "ignore the in-process cache and detect again")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if *refresh {
		ResetCache()
	}
	sp := c.UI.Spin("detecting hardware")
	in, err := Detect(c)
	sp.Stop()
	if err != nil {
		return err
	}
	res := analyzeResult{Info: in, Findings: Analyze(in)}
	return c.Emit(res, func() { render(c, res) })
}

func render(c *cli.Ctx, r analyzeResult) {
	u := c.UI
	in := r.Info
	u.Header("System")
	ms := "unknown"
	if in.ModernStandby != nil {
		ms = yesNo(*in.ModernStandby)
		if *in.ModernStandby {
			ms += " (S0 Low Power Idle — only Balanced-derived power plans are allowed)"
		}
	}
	u.KV([][2]string{
		{"Windows", fmt.Sprintf("%s %s (build %d.%d, %s)", in.OS.Caption, in.OS.DisplayVersion, in.OS.Build, in.OS.UBR, in.OS.Arch)},
		{"Edition", in.OS.Edition},
		{"Machine", strings.TrimSpace(in.Manufacturer + " " + in.Model)},
		{"Form factor", map[bool]string{true: "laptop / portable", false: "desktop"}[in.Laptop]},
		{"Board", orNA(in.Board)},
		{"BIOS", orNA(strings.TrimSpace(in.BIOS + " " + in.BIOSDate))},
		{"Modern Standby", ms},
	})
	u.Header("CPU")
	kv := [][2]string{
		{"Model", in.CPU.Name},
		{"Vendor", in.CPU.Vendor},
		{"Cores / threads", fmt.Sprintf("%d / %d", in.CPU.Cores, in.CPU.Threads)},
		{"Base clock (WMI)", fmt.Sprintf("%d MHz", in.CPU.MaxMHz)},
		{"L3 cache", fmt.Sprintf("%d MB", in.CPU.L3MB)},
		{"AMD 3D V-Cache", yesNo(in.CPU.X3D)},
	}
	if in.CPU.MaxMemMTs > 0 {
		kv = append(kv, [2]string{"Official max memory", fmt.Sprintf("%s-%d (built-in table, unverified per SKU)", in.CPU.MaxMemType, in.CPU.MaxMemMTs)})
	}
	u.KV(kv)
	if in.CPU.Note != "" {
		u.Info("%s", in.CPU.Note)
	}
	u.Header("GPUs")
	var rows [][]string
	for _, g := range in.GPUs {
		kind := "discrete"
		if g.Integrated {
			kind = "integrated"
		}
		if g.Virtual {
			kind = "virtual"
		}
		ver := g.DriverVersion
		if g.VendorVersion != "" && g.VendorVersion != g.DriverVersion {
			ver = g.VendorVersion + " (" + g.DriverVersion + ")"
		}
		vram := "n/a"
		if g.VRAMBytes > 0 {
			vram = gib(g.VRAMBytes)
		}
		rows = append(rows, []string{g.Name, g.Vendor, kind, ver, g.DriverDate, vram})
	}
	u.Table([]string{"NAME", "VENDOR", "TYPE", "DRIVER", "DATE", "VRAM"}, rows)
	if in.Hybrid {
		u.Info("hybrid graphics (iGPU + dGPU): make sure cs2.exe runs on the discrete GPU — cs2opt gpu hwaccel")
	}
	u.Header("Memory")
	u.KV([][2]string{
		{"Total", MemorySummary(in.Memory)},
		{"Type", in.Memory.Type},
		{"Rated / configured", fmt.Sprintf("%d / %d MT/s", in.Memory.SpeedMTs, in.Memory.ConfigMTs)},
		{"Channels", fmt.Sprintf("%s — %s", chanText(in.Memory.Channels), in.Memory.ChannelNote)},
		{"XMP / EXPO", in.Memory.XMP + " — " + in.Memory.XMPNote},
	})
	var dr [][]string
	for _, d := range in.Memory.DIMMs {
		dr = append(dr, []string{d.Locator, d.Bank, gib(d.Capacity), fmt.Sprint(d.SpeedMTs), fmt.Sprint(d.ConfigMTs), MemTypeName(d.SMBIOSType), orNA(d.Channel), d.Part})
	}
	u.Table([]string{"SLOT", "BANK", "SIZE", "RATED", "CONFIGURED", "TYPE", "CH", "PART"}, dr)
	u.Header("Findings")
	advice.Render(c, r.Findings, true)
}

func chanText(n int) string {
	switch n {
	case 1:
		return "single"
	case 2:
		return "dual"
	}
	return "unknown"
}

// Findings is the registered advice check.
func Findings(c *cli.Ctx) ([]advice.Finding, error) {
	in, err := Detect(c)
	if err != nil {
		return nil, err
	}
	return Analyze(in), nil
}

// Analyze turns hardware facts into findings (pure, testable).
func Analyze(in *Info) []advice.Finding {
	var fs []advice.Finding
	add := func(f advice.Finding) { f.Module = module; fs = append(fs, f) }
	m := in.Memory
	switch {
	case m.Channels == 1 && m.Count == 1:
		add(advice.Finding{ID: "hw.ram.single-channel", Title: "RAM runs in single channel (one module)", Severity: advice.Warning, Class: advice.ClassProven,
			Current: MemorySummary(m), Expected: "2 matched modules (dual channel)",
			Detail: "CS2 at competitive settings is CPU/memory-bound; single channel halves memory bandwidth. Hardware change — no software fix."})
	case m.Channels == 1:
		add(advice.Finding{ID: "hw.ram.same-channel", Title: "Memory modules appear to share one channel", Severity: advice.Warning, Class: advice.ClassHardware,
			Current: m.ChannelNote, Expected: "one module per channel (usually slots A2 + B2)"})
	case m.Channels == 2:
		add(advice.Finding{ID: "hw.ram.dual-channel", Title: "RAM channel layout", Severity: advice.OK, Class: advice.ClassProven, Current: m.ChannelNote})
	}
	switch m.XMP {
	case "likely-off", "possibly-off":
		add(advice.Finding{ID: "hw.ram.xmp", Title: "XMP/EXPO memory profile probably not enabled", Severity: advice.Suggest, Class: advice.ClassHardware,
			Current: fmt.Sprintf("%s-%d (rated %d)", m.Type, m.ConfigMTs, m.SpeedMTs), Expected: "enable XMP/EXPO in BIOS (then stress-test)",
			Detail: m.XMPNote + ". BIOS setting — cs2opt cannot and will not change it."})
	case "likely-on":
		add(advice.Finding{ID: "hw.ram.xmp", Title: "XMP/EXPO memory profile", Severity: advice.OK, Class: advice.ClassHardware, Current: m.XMPNote})
	case "platform-limit":
		add(advice.Finding{ID: "hw.ram.xmp", Title: "Memory runs at the CPU's official max speed", Severity: advice.Info, Class: advice.ClassHardware, Current: m.XMPNote})
	}
	const guide = "https://www.tomshardware.com/news/amd-ryzen-7000x3d-install-guide"
	switch in.CPU.X3DLayout {
	case X3DOneOf2:
		add(advice.Finding{ID: "hw.cpu.dual-ccd-x3d", Title: "Dual-CCD X3D CPU needs AMD's V-Cache scheduling", Severity: advice.Info, Class: advice.ClassProven,
			Current: in.CPU.Name, Expected: "AMD chipset driver, Game Mode on, Xbox Game Bar installed, Balanced plan", Detail: in.CPU.Note,
			Fix: "cs2opt gpu gamemode --enable", Sources: []string{guide}})
	case X3DUnknown:
		add(advice.Finding{ID: "hw.cpu.x3d-unknown", Title: "X3D CPU with an unknown V-Cache layout", Severity: advice.Info, Class: advice.ClassHardware,
			Current: in.CPU.Name, Detail: in.CPU.Note, Sources: []string{guide}})
	case X3DSingle, X3DBoth:
		add(advice.Finding{ID: "hw.cpu.x3d", Title: "X3D CPU: no core parking needed", Severity: advice.OK, Class: advice.ClassProven, Current: in.CPU.Name, Detail: in.CPU.Note})
	}
	if in.Hybrid {
		add(advice.Finding{ID: "hw.gpu.hybrid", Title: "Hybrid graphics (iGPU + dGPU) detected", Severity: advice.Suggest, Class: advice.ClassHardware,
			Current: gpuNames(in), Expected: "cs2.exe on the high-performance GPU", Fix: "cs2opt gpu hwaccel --gpu-pref high"})
	}
	if in.ModernStandby != nil && *in.ModernStandby {
		add(advice.Finding{ID: "hw.power.modern-standby", Title: "Modern Standby (S0) platform", Severity: advice.Info, Class: advice.ClassHardware,
			Current: "S0 Low Power Idle", Detail: "Windows only allows Balanced-derived plans here; use Settings › System › Power › Power mode = Best performance instead of High Performance/Ultimate.",
			Sources: []string{"https://learn.microsoft.com/en-us/windows/win32/Power/power-policy-settings"}})
	}
	if sup, ok := SupportOf(in.OS.Build, in.OS.Edition, time.Now()); ok {
		f := advice.Finding{ID: "hw.os.support", Title: "Windows security updates", Severity: advice.OK, Class: advice.ClassProven,
			Current: strings.TrimSpace(in.OS.DisplayVersion + " build " + fmt.Sprint(in.OS.Build)), Detail: sup.Text,
			Sources: []string{"https://learn.microsoft.com/en-us/windows/release-health/windows11-release-information",
				"https://support.faceit.com/hc/en-us/articles/23117181142556-Windows-Security-Requirements-FAQ"}}
		switch sup.State {
		case SupportEnded:
			f.Severity, f.Title, f.Expected, f.Fix = advice.Warning, "This Windows version gets no more security updates", "Windows 11 25H2 or 26H2", "cs2opt windows update"
		case SupportEnding:
			f.Severity, f.Title, f.Expected, f.Fix = advice.Suggest, "Security updates for this Windows version end soon", "Windows 11 25H2 or 26H2", "cs2opt windows update"
		case SupportESU:
			f.Severity, f.Title, f.Expected = advice.Suggest, "Windows 10 needs Extended Security Updates", "ESU enabled (Settings > Windows Update), or Windows 11"
		case SupportUnknown:
			f.Severity = advice.Info
		}
		add(f)
	}
	return fs
}

func gpuNames(in *Info) string {
	var n []string
	for _, g := range in.GPUs {
		if !g.Virtual {
			n = append(n, g.Name)
		}
	}
	return strings.Join(n, " + ")
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func orNA(s string) string {
	if strings.TrimSpace(s) == "" {
		return "n/a"
	}
	return s
}
