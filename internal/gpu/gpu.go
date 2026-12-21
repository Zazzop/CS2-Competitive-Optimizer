// Package gpu covers GPU analysis and the few documented, reversible GPU
// controls: nvidia-smi telemetry, driver version check, shader caches,
// clock-cap/power-limit efficiency profiles, HAGS, Game Mode and Windows
// graphics preferences. It never uses undocumented NVAPI, never writes GPU
// registers and never touches the game.
package gpu

import (
	"fmt"
	"math"
	"strings"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/hw"
)

const module = "gpu"

func init() {
	advice.Register(advice.Check{Name: "gpu: windows graphics settings and live GPU state", Module: module, Run: Findings})
	advice.Register(advice.Check{Name: "gpu: driver version (online)", Module: module, Slow: true, Run: DriverFindings})
}

// Commands returns the gpu command group.
func Commands() []*cli.Command {
	cmds := []*cli.Command{
		{Path: "gpu analyze", Summary: "GPU summary: adapters, driver, live nvidia-smi state, Windows graphics settings, findings", Run: runAnalyze},
		{Path: "gpu driver", Summary: "Installed vs latest driver (NVIDIA lookup; AMD/Intel: official page). Never installs", Run: runDriver},
		{Path: "gpu shadercache", Summary: "Shader cache sizes; --clear (troubleshooting, not a tweak)", Mutates: true, Run: runShaderCache},
		{Path: "gpu hags", Summary: "Hardware-accelerated GPU scheduling state; --enable/--disable (reboot)", Mutates: true, Run: runHAGS},
		{Path: "gpu gamemode", Summary: "Windows Game Mode state; --enable/--disable", Mutates: true, Run: runGameMode},
		{Path: "gpu hwaccel", Summary: "HAGS, Game Mode, windowed-games optimization, cs2.exe GPU preference, per-process GPU use", Mutates: true, Run: runHWAccel},
		{Path: "gpu nvidia-profile", Summary: "Evidence-ranked NVIDIA App (or Control Panel) settings for CS2 (read-only guidance)", Run: runNVProfile},
		undervoltCommand(),
	}
	return append(cmds, telemetryCommands()...)
}

// AnalyzeResult is the result of gpu analyze.
type AnalyzeResult struct {
	GPUs     []hw.GPU         `json:"gpus"`
	Live     []Sample         `json:"live,omitempty"`
	Windows  WinGPUState      `json:"windows"`
	Findings []advice.Finding `json:"findings"`
	Notes    []string         `json:"notes,omitempty"`
}

func collect(c *cli.Ctx) (AnalyzeResult, *hw.Info, error) {
	in, err := hw.Detect(c)
	if err != nil {
		return AnalyzeResult{}, nil, err
	}
	res := AnalyzeResult{GPUs: in.GPUs}
	if len(in.GPUsByVendor(hw.VendorNVIDIA)) > 0 {
		if smi, err := NewSMI(c); err == nil {
			if ss, err := smi.Samples(); err == nil {
				res.Live = ss
			} else {
				res.Notes = append(res.Notes, err.Error())
			}
		} else {
			res.Notes = append(res.Notes, err.Error())
		}
	}
	res.Windows = ReadWinGPUState(c.Reg, cs2ExeFunc(c), in.Hybrid)
	res.Findings = Analyze(in, res.Live, res.Windows)
	return res, in, nil
}

func runAnalyze(c *cli.Ctx, args []string) error {
	if err := cli.Parse(c.Flags("gpu analyze", "Read-only."), args, false); err != nil {
		return err
	}
	res, _, err := collect(c)
	if err != nil {
		return err
	}
	return c.Emit(res, func() {
		u := c.UI
		u.Header("GPUs")
		var rows [][]string
		for _, g := range res.GPUs {
			if g.Virtual {
				continue
			}
			kind := map[bool]string{true: "integrated", false: "discrete"}[g.Integrated]
			ver := g.VendorVersion
			if ver == "" {
				ver = g.DriverVersion
			}
			rows = append(rows, []string{g.Name, g.Vendor, kind, ver, g.DriverDate})
		}
		u.Table([]string{"NAME", "VENDOR", "TYPE", "DRIVER", "DATE"}, rows)
		for _, s := range res.Live {
			u.Header(fmt.Sprintf("Live state — GPU %d %s", s.Index, s.Name))
			u.KV([][2]string{
				{"P-state / util", fmt.Sprintf("%s / %s", s.PState, fmtF(s.Util, 0, "%"))},
				{"Temperature", fmtF(s.TempC, 0, " °C")},
				{"Clock (now / V/F max)", fmtF(s.ClockMHz, 0, "") + " / " + fmtF(s.MaxClockMHz, 0, " MHz")},
				{"Power (draw / limit / default)", fmtF(s.PowerW, 1, " W") + " / " + fmtF(s.LimitW, 0, " W") + " / " + fmtF(s.DefLimitW, 0, " W")},
				{"VRAM", fmtF(s.MemUsedMiB, 0, "") + " / " + fmtF(s.MemTotalMiB, 0, " MiB")},
				{"Clock limiters", orNone(strings.Join(s.ActiveReasons(), ", "))},
				{"Voltage", "not readable via documented interfaces"},
			})
		}
		for _, n := range res.Notes {
			u.Warn("%s", n)
		}
		u.Header("Findings")
		advice.Render(c, res.Findings, true)
	})
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// Findings is the registered quick check.
func Findings(c *cli.Ctx) ([]advice.Finding, error) {
	res, _, err := collect(c)
	return res.Findings, err
}

// DriverFindings is the registered (slow, online) driver check.
func DriverFindings(c *cli.Ctx) ([]advice.Finding, error) {
	in, err := hw.Detect(c)
	if err != nil {
		return nil, err
	}
	var fs []advice.Finding
	for _, g := range CheckDrivers(c, in, true).GPUs {
		f := advice.Finding{ID: "gpu.driver", Module: module, Title: "GPU driver: " + g.GPU, Current: g.Installed, Class: advice.ClassHardware, Fix: "cs2opt gpu driver"}
		switch g.Status {
		case "outdated":
			// A newer driver is no CS2 gain by itself, and players go back to an
			// older one for good reasons. Only missing security fixes are advice.
			f.Severity, f.Expected, f.Detail = advice.Info, g.Latest.Version+" is available", g.Advice+" Official page: "+g.Page
			if !NVIDIAPatched(g.Installed) {
				f.Severity = advice.Suggest
			}
		case "current", "newer":
			f.Severity = advice.OK
		default:
			f.Severity, f.Detail = advice.Info, g.Error+" — "+g.Page
		}
		fs = append(fs, f)
	}
	return fs, nil
}

// Analyze turns GPU facts into findings (pure, testable).
func Analyze(in *hw.Info, live []Sample, st WinGPUState) []advice.Finding {
	var fs []advice.Finding
	add := func(f advice.Finding) { f.Module = module; fs = append(fs, f) }
	add(advice.Finding{ID: "gpu.hags", Title: "Hardware-accelerated GPU scheduling", Severity: advice.Info, Class: advice.ClassNeutral, Current: st.HAGS,
		Detail: "No measured effect: +0.7% average FPS with HAGS on in one CS2 test (RX 9070 XT, April 2026), which is noise. We know of no recent NVIDIA test. Measure before and after if you toggle it.",
		Fix:    "cs2opt gpu hags", Sources: []string{"https://github.com/9Erza/CS2-Optimization-Guide", "https://devblogs.microsoft.com/directx/hardware-accelerated-gpu-scheduling/"}})
	gm := advice.Finding{ID: "gpu.gamemode", Title: "Windows Game Mode", Current: st.GameMode, Class: advice.ClassNeutral, Severity: advice.OK}
	if st.GameMode == "off" {
		gm.Severity, gm.Expected, gm.Fix = advice.Suggest, "on", "cs2opt gpu gamemode --enable"
		if in != nil && in.CPU.DualCCDX3D {
			gm.Severity, gm.Class = advice.Warning, advice.ClassProven
			gm.Detail = "dual-CCD X3D: AMD's V-Cache optimizer relies on Game Mode to park the non-V-Cache CCD for games"
		}
	}
	add(gm)
	if st.Hybrid {
		f := advice.Finding{ID: "gpu.hybrid-pref", Title: "cs2.exe GPU preference on hybrid graphics", Class: advice.ClassHardware, Current: st.CS2GPUPref, Expected: "high"}
		switch {
		case st.CS2Exe == "":
			f.Severity, f.Detail = advice.Info, "CS2 not found; cannot check the per-app preference"
		case st.CS2GPUPref == "high":
			f.Severity = advice.OK
		default:
			f.Severity, f.Fix = advice.Suggest, "cs2opt gpu hwaccel --gpu-pref high"
			f.Detail = "On iGPU+dGPU systems Windows may run the game on the integrated GPU."
		}
		add(f)
	}
	if st.WindowedOpt == "off" {
		add(advice.Finding{ID: "gpu.windowed-opt", Title: "Optimizations for windowed games is off", Severity: advice.Info, Class: advice.ClassNeutral,
			Current: "off", Detail: "It moves old DirectX 10/11 windowed games to the flip model. CS2 already asks for the flip model itself, so no effect is expected there; the PresentMode in 'cs2opt benchmark show' tells.", Fix: "cs2opt gpu hwaccel --windowed-opt on",
			Sources: []string{"https://support.microsoft.com/topic/3f006843-2c7e-4ed0-9a5e-f9389e535952"}})
	}
	for _, s := range live {
		if s.Reasons["hw_slowdown"] || s.Reasons["hw_thermal_slowdown"] || s.Reasons["sw_thermal_slowdown"] {
			add(advice.Finding{ID: "gpu.throttle", Title: "GPU thermal/hardware slowdown active right now", Severity: advice.Warning, Class: advice.ClassProven,
				Current: strings.Join(s.ActiveReasons(), ", "), Detail: "check cooling, dust, fan curve and case airflow", Fix: "cs2opt gpu vf --duration 2m"})
		}
		if !math.IsNaN(s.TempC) && s.TempC >= 87 {
			add(advice.Finding{ID: "gpu.temp", Title: "High GPU temperature", Severity: advice.Warning, Class: advice.ClassHardware,
				Current: fmtF(s.TempC, 0, " °C"), Expected: "< 83 °C under load"})
		}
		if !math.IsNaN(s.LimitW) && !math.IsNaN(s.DefLimitW) && s.LimitW < s.DefLimitW-1 {
			add(advice.Finding{ID: "gpu.power-limit", Title: "GPU power limit below default", Severity: advice.Info, Class: advice.ClassHardware,
				Current: fmtF(s.LimitW, 0, " W"), Expected: fmtF(s.DefLimitW, 0, " W") + " default",
				Detail: "an efficiency profile or another tool lowered it; fine when CS2 is CPU-bound", Fix: "cs2opt gpu undervolt --recommend"})
		}
	}
	return fs
}
