// Package win is the `windows` command group: registry tweak catalog,
// read-only security/FACEIT prerequisite analysis, debloat, cleanup,
// restore points, SFC/DISM, ghost devices, chipset detection and Windows
// Update policies. Every change goes through cli.Ctx.Gate and the journal;
// TPM, Secure Boot, VBS/HVCI, Defender, bcdedit and Windows Update itself
// are never modified.
package win

import (
	"fmt"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/win/pnp"
)

func init() {
	// Retired tweaks stay on the allowlist, so that changes made by an older
	// version can still be rolled back.
	for _, t := range append(append([]Tweak{}, catalog...), retiredTweaks...) {
		for _, r := range t.Registry {
			journal.AllowRegistry(r.Hive, r.Path)
		}
	}
	for _, p := range placeboDefaults {
		journal.AllowRegistry(p.Hive, p.Path)
	}
	journal.AllowRegistry("HKLM", srKey)
	journal.AllowRegistry("HKLM", wuPolicy)
	journal.AllowRegistry("HKLM", doPolicy)
	journal.Register(kindRP, rpHandler{})
	journal.Register(kindRepair, repairHandler{})
	journal.Register(kindCleanup, cleanupHandler{})
	journal.Register(kindDevice, deviceHandler{})
	journal.Register(kindAppx, appxHandler{})
	registerChecks()
}

// Commands returns the `windows` command group.
func Commands() []*cli.Command {
	cmds := []*cli.Command{
		{Path: "windows analyze", Summary: "Windows version, pending reboot, disk, System Protection, FACEIT prerequisites (read-only), tweak status", Run: runAnalyze},
		{Path: "windows debloat", Summary: "Remove optional Store apps for the current user (protected list enforced)", Mutates: true, Run: runDebloat},
		{Path: "windows cleanup", Summary: "Temp/cache size report; deletes with --apply (never follows links)", Mutates: true, Run: runCleanup},
		{Path: "windows repair", Summary: "SFC / DISM checks and repairs with CBS.log summary (admin)", Mutates: true, Run: runRepair},
		{Path: "windows devices", Summary: "Ghost (non-present) devices; safe removal with pnputil", Mutates: true, Run: runDevices},
		{Path: "windows chipset", Summary: "Board, CPU and chipset driver detection with official download links", Run: runChipset},
		{Path: "windows update", Summary: "Windows Update status; driver-exclusion and Delivery Optimization policies", Mutates: true, Run: runUpdate},
	}
	cmds = append(cmds, tweakCommands()...)
	cmds = append(cmds, restoreCommands()...)
	return cmds
}

func registerChecks() {
	advice.Register(advice.Check{Name: "windows-security", Module: "windows", Run: checkSecurity})
	advice.Register(advice.Check{Name: "windows-state", Module: "windows", Run: checkState})
	advice.Register(advice.Check{Name: "windows-tweaks", Module: "windows", Run: checkTweaks})
	advice.Register(advice.Check{Name: "windows-ghost-devices", Module: "windows", Run: checkGhosts})
	advice.Register(advice.Check{Name: "windows-boot-clock", Module: "windows", Run: checkBootClock})
}

func checkSecurity(c *cli.Ctx) ([]advice.Finding, error) {
	s := ReadSecurity(c)
	var fs []advice.Finding
	add := func(id, title, cur, exp string, sev advice.Severity, detail string) {
		fs = append(fs, advice.Finding{ID: id, Title: title, Current: cur, Expected: exp, Severity: sev, Class: advice.ClassProven, Detail: detail,
			Sources: []string{"https://support.faceit.com/hc/en-us/articles/23117181142556"}})
	}
	if s.SecureBoot != "on" {
		add("faceit-secure-boot", "Secure Boot off — FACEIT AC will not run", s.SecureBoot, "on", advice.Critical, "Enable in UEFI firmware (cs2opt never changes it).")
	}
	if s.TPM20 == "absent" {
		add("faceit-tpm", "TPM 2.0 not detected — FACEIT AC requires it", s.TPM20, "present", advice.Critical, "Enable fTPM (AMD) / PTT (Intel) in firmware.")
	}
	if s.VBS == "off" || s.VBS == "enabled-not-running" {
		add("faceit-vbs", "VBS not running — required by FACEIT for some accounts (rolling out)", s.VBS, "running", advice.Warning,
			"Do not disable VBS/Memory integrity for FPS; FACEIT is making it mandatory.")
	}
	if len(fs) == 0 {
		fs = append(fs, advice.Finding{ID: "faceit-prereqs", Title: "FACEIT prerequisites (TPM 2.0, Secure Boot) present", Severity: advice.OK, Class: advice.ClassProven,
			Current: fmt.Sprintf("SecureBoot %s, TPM %s, VBS %s", s.SecureBoot, s.TPM20, s.VBS)})
	}
	if s.Cert != nil {
		if f := s.Cert.finding(); f != nil {
			fs = append(fs, *f)
		}
	}
	return fs, nil
}

func checkState(c *cli.Ctx) ([]advice.Finding, error) {
	var fs []advice.Finding
	var strong []string
	for _, x := range PendingReboot(c.Reg) {
		if !strings.Contains(x, "weak signal") {
			strong = append(strong, x)
		}
	}
	if r := strong; len(r) > 0 {
		fs = append(fs, advice.Finding{ID: "pending-reboot", Title: "Reboot pending — Windows may install updates or restart during play",
			Current: strings.Join(r, "; "), Severity: advice.Suggest, Class: advice.ClassProven, Detail: "Reboot before a match."})
	}
	free, total, err := DiskFree(systemDrive() + `\`)
	if err == nil && total > 0 && freeLow(free, total) {
		fs = append(fs, advice.Finding{ID: "low-disk", Title: "Low free space on the system drive", Current: human(free) + " free",
			Expected: ">= 20 GiB", Severity: advice.Warning, Class: advice.ClassHardware, Fix: "cs2opt windows cleanup"})
	}
	if st, note := SystemProtection(c.Reg, systemDrive()); st == "off" {
		fs = append(fs, advice.Finding{ID: "system-protection-off", Title: "System Protection off — no restore points possible",
			Current: note, Severity: advice.Suggest, Class: advice.ClassNeutral,
			Detail: "Enable it in System Properties > System Protection before system changes (cs2opt does not enable it silently)."})
	}
	return fs, nil
}

func checkTweaks(c *cli.Ctx) ([]advice.Finding, error) {
	var fs []advice.Finding
	for _, t := range catalog {
		if t.Class != "A" {
			continue
		}
		st := Evaluate(c.Reg, t)
		if st.State == "not-applied" || st.State == "partial" {
			fs = append(fs, advice.Finding{ID: "tweak-" + t.ID, Title: t.Title, Current: st.State, Expected: "applied",
				Severity: advice.Suggest, Class: advice.ClassProven, Detail: t.Impact, Fix: "cs2opt windows tweaks apply --id " + t.ID, Sources: t.Sources})
		}
	}
	for _, p := range FindPlacebo(c.Reg) {
		fs = append(fs, advice.Finding{ID: "placebo-" + strings.ToLower(strings.ReplaceAll(p.Target[strings.LastIndex(p.Target, `\`)+1:], " ", "-")),
			Title: "Placebo tweak present: " + p.Target, Current: p.Current.String(), Expected: p.Default.String(),
			Severity: advice.Info, Class: advice.ClassNeutral, Detail: p.Why, Fix: "cs2opt windows tweaks defaults --placebo"})
	}
	return fs, nil
}

func checkGhosts(c *cli.Ctx) ([]advice.Finding, error) {
	devs, err := pnp.Enumerate(true)
	if err != nil {
		return nil, err
	}
	n, nics := 0, 0
	for _, g := range Ghosts(devs, time.Now()) {
		if g.Removable {
			n++
			if strings.EqualFold(g.Class, "Net") {
				nics++
			}
		}
	}
	var fs []advice.Finding
	if nics > 0 {
		fs = append(fs, advice.Finding{ID: "ghost-nics", Title: "Ghost network adapters present", Current: fmt.Sprint(nics),
			Severity: advice.Info, Class: advice.ClassNeutral, Detail: "Harmless for FPS; can confuse VPN/adapter ordering. Removal loses their IP settings.",
			Fix: "cs2opt windows devices --remove --class Net"})
	}
	if n > 20 {
		fs = append(fs, advice.Finding{ID: "ghost-devices", Title: "Many ghost devices", Current: fmt.Sprint(n), Severity: advice.Info,
			Class: advice.ClassNeutral, Detail: "Housekeeping only; no measurable performance effect.", Fix: "cs2opt windows devices"})
	}
	return fs, nil
}
