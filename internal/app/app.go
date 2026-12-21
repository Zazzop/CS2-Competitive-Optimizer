// Package app wires every module's commands into one CLI application.
package app

import (
	"github.com/Zazzop/cs2opt/internal/bench"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/cs2"
	"github.com/Zazzop/cs2opt/internal/display"
	"github.com/Zazzop/cs2opt/internal/gpu"
	"github.com/Zazzop/cs2opt/internal/hw"
	"github.com/Zazzop/cs2opt/internal/netx"
	"github.com/Zazzop/cs2opt/internal/power"
	"github.com/Zazzop/cs2opt/internal/system"
	"github.com/Zazzop/cs2opt/internal/win"
)

// modules lists every feature package's command set.
var modules = []func() []*cli.Command{
	cs2.Commands, netx.Commands, hw.Commands, gpu.Commands, power.Commands,
	bench.Commands, display.Commands, win.Commands, system.Commands,
}

func init() {
	// Cross-module hooks (kept as function values to avoid import cycles).
	cs2.MaxRefreshAtFunc = display.MaxRefreshAt
	cs2.GPUVendorFunc = func(c *cli.Ctx) (string, error) {
		in, err := hw.Detect(c)
		if err != nil {
			return "", err
		}
		if g := in.PrimaryGPU(); g != nil {
			return g.Vendor, nil
		}
		return "", nil
	}
	HardwareSummary = func(c *cli.Ctx) (any, error) { return hw.Detect(c) }
}

// Build assembles the application.
func Build() *cli.App {
	a := cli.NewApp()
	a.Group("scan", "One-shot system + CS2 scan with prioritised recommendations")
	a.Group("cs2", "CS2 install, config, launch options, video settings, GSI, autoexec")
	a.Group("benchmark", "PresentMon frame capture: run, start/stop, compare, export")
	a.Group("pro", "Competitive profiles (low latency, max FPS, stable frametime, balanced)")
	a.Group("display", "Monitor / refresh rate / scaling analysis (ZOWIE Monitor)")
	a.Group("gpu", "GPU telemetry, driver, shader cache, undervolt assistant, V/F, HAGS")
	a.Group("power", "Power plan analysis and opt-in switching")
	a.Group("network", "Ping, SDR server plotter, bufferbloat, DNS, WARP, blocker, NIC, reset")
	a.Group("windows", "Tweaks, debloat, cleanup, restore point, SFC/DISM, devices, updates")
	a.Group("system", "Startup, scheduled tasks, services, processes, USB")
	a.Group("hardware", "CPU / GPU / RAM / board / chipset detection")
	a.Group("health", "System health check")
	a.Group("recommend", "Evidence-ranked optimisation recommendations")
	a.Group("report", "Export a full report (JSON) of the current system state")
	a.Group("rollback", "Undo any change this tool made")
	a.Group("tools", "Helper tools (PresentMon) status and download")
	a.Group("optimize", "Apply a whole competitive profile in one step (preview first)")
	a.Group("version", "Show version")

	a.Add(&cli.Command{Path: "version", Summary: "Show version", Run: func(c *cli.Ctx, _ []string) error {
		return c.Emit(map[string]string{"version": core.Version}, func() { c.UI.Println("cs2opt " + core.Version) })
	}})
	a.Add(rollbackCommands()...)
	a.Add(analysisCommands()...)
	a.Add(optimizeCommand(a))
	for _, m := range modules {
		a.Add(m()...)
	}

	a.Banner = hw.Banner
	a.Menu = []cli.MenuItem{
		{Title: "CS2 Optimization", Prefixes: []string{"cs2", "display"}},
		{Title: "FPS Benchmark", Prefixes: []string{"benchmark", "tools"}},
		{Title: "GPU & Performance", Prefixes: []string{"gpu", "power"}},
		{Title: "Network Optimization", Prefixes: []string{"network"}},
		{Title: "Windows Optimization", Prefixes: []string{"windows"}},
		{Title: "System Control", Prefixes: []string{"system"}},
		{Title: "Driver & Hardware Analysis", Prefixes: []string{"hardware", "gpu driver", "windows chipset"}},
		{Title: "Pro Configurations", Prefixes: []string{"pro", "optimize"}},
		{Title: "System Health Check", Prefixes: []string{"health", "scan"}},
		{Title: "Optimization Recommendations", Prefixes: []string{"recommend"}},
		{Title: "Before/After Comparison", Prefixes: []string{"benchmark compare", "benchmark list", "benchmark show"}},
		{Title: "Restore & Rollback", Prefixes: []string{"rollback", "windows restorepoint"}},
		{Title: "Export Reports", Prefixes: []string{"report"}},
	}
	return a
}
