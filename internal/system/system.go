// Package system is the `system` command group: startup apps, scheduled
// tasks, services, processes, USB topology and a Raw Input mouse report-rate
// test. All changes are curated, journaled and reversible (live process
// priority/affinity end with the process). Nothing here touches the game
// process beyond PROCESS_QUERY_LIMITED_INFORMATION / PROCESS_SET_INFORMATION.
package system

import (
	"fmt"
	"strings"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/win/pnp"
	"github.com/Zazzop/cs2opt/internal/win/winsvc"
)

func init() {
	journal.AllowRegistry("HKCU", approvedBase)
	journal.AllowRegistry("HKLM", approvedBase)
	journal.AllowRegistry("HKLM", ifeoCS2)
	journal.Register(kindTask, taskHandler{})
	journal.Register(kindService, svcHandler{})
	journal.Register(kindPriority, procHandler{})
	journal.Register(kindAffinity, procHandler{affinity: true})
	journal.Register(kindUSBPower, usbPowerHandler{})
	advice.Register(advice.Check{Name: "system-startup", Module: "system", Run: checkStartup})
	advice.Register(advice.Check{Name: "system-usb", Module: "system", Run: checkUSB})
	advice.Register(advice.Check{Name: "system-services", Module: "system", Run: checkServices})
}

// Commands returns the `system` command group.
func Commands() []*cli.Command {
	return []*cli.Command{
		{Path: "system startup", Summary: "Startup apps (Run keys, folders) with Task Manager state and publisher; reversible disable", Mutates: true, Run: runStartup},
		{Path: "system tasks", Summary: "Scheduled tasks (COM API) with curated safe-to-disable / never-touch lists", Mutates: true, Run: runTasks},
		{Path: "system services", Summary: "Services: start type (delayed/trigger), dependents, curated changes, protected list", Mutates: true, Run: runServices},
		{Path: "system processes", Summary: "CPU/GPU/RAM/I-O per process; cs2.exe priority (live or experimental persist)", Mutates: true, Run: runProcesses},
		{Path: "system usb", Summary: "USB controllers, hubs and input devices; per-device power saving", Mutates: true, Run: runUSB},
		{Path: "system mousetest", Summary: "Measure mouse report rate via Raw Input in a foreground test window", Run: runMouseTest},
	}
}

func checkStartup(c *cli.Ctx) ([]advice.Finding, error) {
	n := 0
	var names []string
	for _, e := range ReadStartup(c.Reg) {
		if e.Enabled && !e.ReadOnly {
			n++
			names = append(names, e.Name)
		}
	}
	if n < 8 {
		return []advice.Finding{{ID: "startup-count", Title: "Startup apps", Current: fmt.Sprint(n), Severity: advice.OK, Class: advice.ClassNeutral}}, nil
	}
	return []advice.Finding{{ID: "startup-count", Title: "Many apps start with Windows", Current: fmt.Sprint(n), Expected: "only what you need",
		Severity: advice.Suggest, Class: advice.ClassHardware, Detail: "Background apps cost RAM/CPU wakeups (mostly on low-end PCs): " + strings.Join(names, ", "),
		Fix: "cs2opt system startup"}}, nil
}

func checkUSB(c *cli.Ctx) ([]advice.Finding, error) {
	devs, err := pnp.Enumerate(false)
	if err != nil {
		return nil, err
	}
	rep := BuildUSB(devs)
	var fs []advice.Finding
	for _, in := range rep.Inputs {
		if in.Kind == "mouse" && len(in.Hubs) > 0 {
			fs = append(fs, advice.Finding{ID: "mouse-on-hub", Title: "Mouse is connected through a USB hub", Current: fmt.Sprintf("%d hub(s): %s", len(in.Hubs), in.Name),
				Expected: "direct motherboard/laptop port", Severity: advice.Suggest, Class: advice.ClassHardware,
				Detail: "Hubs/docks/monitor hubs add a hop and their own power management; evidence for latency impact is weak but the fix is free.", Fix: "cs2opt system usb"})
		}
	}
	if ac, _, err := SelectiveSuspend(); err == nil && ac != 0 && len(rep.Inputs) > 0 {
		fs = append(fs, advice.Finding{ID: "usb-selective-suspend", Title: "USB selective suspend is enabled (AC)", Current: "enabled", Severity: advice.Info,
			Class: advice.ClassHardware, Detail: "Usually no effect on wired gaming mice (HID suspend is opt-in per device); can affect some wireless receivers. Power-plan changes are opt-in (power module).",
			Fix: "cs2opt system usb --power-save off --input-devices"})
	}
	return fs, nil
}

func checkServices(c *cli.Ctx) ([]advice.Finding, error) {
	ss, err := winsvc.Default.List()
	if err != nil {
		return nil, err
	}
	var fs []advice.Finding
	for _, n := range []string{"wuauserv", "BITS", "Audiosrv"} {
		if s, ok := winsvc.Find(ss, n); ok && s.Start == winsvc.StartDisabled {
			fs = append(fs, advice.Finding{ID: "service-disabled-" + strings.ToLower(n), Title: n + " is disabled (likely by a 'debloat' tool)", Current: "disabled",
				Expected: "default", Severity: advice.Warning, Class: advice.ClassRegression,
				Detail: "Breaks Windows Update/audio; FACEIT requires a current Windows. Restore it in services.msc."})
		}
	}
	if s, ok := winsvc.Find(ss, "DiagTrack"); ok && s.State == "running" {
		fs = append(fs, advice.Finding{ID: "diagtrack-running", Title: "Telemetry service running (privacy only — no FPS effect)", Current: s.Start,
			Severity: advice.Info, Class: advice.ClassNeutral, Fix: "cs2opt system services --set DiagTrack --start disabled"})
	}
	return fs, nil
}
