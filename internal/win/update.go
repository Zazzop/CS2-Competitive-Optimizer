package win

import (
	"fmt"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/win/winsvc"
)

const (
	wuPolicy = `SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate`
	doPolicy = `SOFTWARE\Policies\Microsoft\Windows\DeliveryOptimization`
)

// PendingUpdate is one update found by the WUA COM search.
type PendingUpdate struct {
	Title          string `json:"Title"`
	KB             string `json:"KB"`
	Type           int    `json:"Type"` // 1 software, 2 driver
	RebootRequired bool   `json:"RebootRequired"`
	IsDownloaded   bool   `json:"IsDownloaded"`
	Severity       string `json:"Severity"`
}

// UpdateStatus is the `windows update` result.
type UpdateStatus struct {
	Services       []winsvc.Service `json:"services"`
	PendingReboot  []string         `json:"pendingReboot"`
	ExcludeDrivers string           `json:"excludeDriversPolicy"` // on/off
	DOMode         string           `json:"deliveryOptimization"`
	Pending        []PendingUpdate  `json:"pendingUpdates,omitempty"`
	PendingChecked bool             `json:"pendingChecked"`
	Notes          []string         `json:"notes"`
}

// DOModeName explains a DODownloadMode policy value.
func DOModeName(v core.RegValue) string {
	if !v.Exists {
		return "default (not managed: LAN peering, user can change in Settings)"
	}
	switch v.Num {
	case 0:
		return "0 — HTTP only, no peering"
	case 1:
		return "1 — LAN peering (same NAT)"
	case 2:
		return "2 — group peering"
	case 3:
		return "3 — Internet peering"
	case 99:
		return "99 — simple (no peering, no DO cloud)"
	case 100:
		return "100 — bypass (deprecated on Windows 11)"
	}
	return fmt.Sprintf("%d — unknown", v.Num)
}

const pendingScript = `$s=New-Object -ComObject Microsoft.Update.Session;$q=$s.CreateUpdateSearcher();$r=$q.Search("IsInstalled=0 and IsHidden=0");` +
	`$r.Updates|ForEach-Object{[pscustomobject]@{Title=$_.Title;KB=($_.KBArticleIDs -join ',');Type=[int]$_.Type;RebootRequired=[bool]$_.RebootRequired;IsDownloaded=[bool]$_.IsDownloaded;Severity=[string]$_.MsrcSeverity}}`

// ReadUpdateStatus collects the update state (pending=true runs the slow COM search).
func ReadUpdateStatus(c *cli.Ctx, pending bool) (UpdateStatus, error) {
	st := UpdateStatus{PendingReboot: PendingReboot(c.Reg)}
	if ss, err := winsvc.Default.List(); err == nil {
		for _, n := range []string{"wuauserv", "UsoSvc", "BITS", "DoSvc", "WaaSMedicSvc"} {
			if s, ok := winsvc.Find(ss, n); ok {
				st.Services = append(st.Services, s)
				if s.Start == winsvc.StartDisabled {
					st.Notes = append(st.Notes, n+" is DISABLED — Windows Update is broken; FACEIT needs a current Windows. Re-enable it (cs2opt never disables it).")
				}
			}
		}
	} else {
		st.Notes = append(st.Notes, "service query failed: "+err.Error())
	}
	ex, _ := c.Reg.Get("HKLM", wuPolicy, "ExcludeWUDriversInQualityUpdate")
	st.ExcludeDrivers = "off"
	if ex.Exists && ex.Num == 1 {
		st.ExcludeDrivers = "on"
		st.Notes = append(st.Notes, "drivers are excluded from Windows Update: you must update GPU/chipset/Wi-Fi drivers yourself")
	}
	do, _ := c.Reg.Get("HKLM", doPolicy, "DODownloadMode")
	st.DOMode = DOModeName(do)
	if pending {
		st.PendingChecked = true
		if err := psJSON(core.WithTimeout(c, core.TimeoutSearch), c.Run, pendingScript, &st.Pending); err != nil {
			return st, fmt.Errorf("Windows Update search failed: %w", err)
		}
	}
	return st, nil
}

func runUpdate(c *cli.Ctx, args []string) error {
	fs := c.Flags("windows update", "Windows Update status. Changes are reversible policies; Windows Update itself is never disabled.")
	pending := fs.Bool("pending", false, "search for pending updates (slow: 10 s to minutes, uses the network)")
	exclude := fs.String("exclude-drivers", "", "on|off: exclude drivers from quality updates (policy)")
	do := fs.String("delivery-optimization", "", "lan|off|default: P2P sharing of update content (off = HTTP only, WU still works)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if *exclude != "" || *do != "" {
		return updatePolicies(c, strings.ToLower(*exclude), strings.ToLower(*do))
	}
	var sp interface{ Stop() }
	if *pending {
		sp = c.UI.Spin("searching Windows Update (this is slow)")
	}
	st, err := ReadUpdateStatus(c, *pending)
	if sp != nil {
		sp.Stop()
	}
	if err != nil {
		return err
	}
	return c.Emit(st, func() {
		u := c.UI
		u.Header("Windows Update")
		var rows [][]string
		for _, s := range st.Services {
			rows = append(rows, []string{s.Name, s.Start, s.State})
		}
		u.Table([]string{"SERVICE", "START", "STATE"}, rows)
		reboot := "no"
		if len(st.PendingReboot) > 0 {
			reboot = strings.Join(st.PendingReboot, "; ")
		}
		u.KV([][2]string{{"Pending reboot", reboot}, {"Exclude drivers policy", st.ExcludeDrivers}, {"Delivery Optimization", st.DOMode}})
		if st.PendingChecked {
			if len(st.Pending) == 0 {
				u.OK("no pending updates")
			}
			for _, p := range st.Pending {
				kind := "update"
				if p.Type == 2 {
					kind = "driver"
				}
				u.Println(fmt.Sprintf("  [%s] %s (KB%s)", kind, p.Title, p.KB))
			}
		} else {
			u.Info("pending updates not searched — add --pending (slow)")
		}
		for _, n := range st.Notes {
			u.Warn("%s", n)
		}
	})
}

func updatePolicies(c *cli.Ctx, exclude, do string) error {
	plan := cli.Plan{Title: "Windows Update policies (reversible; Windows Update stays enabled)"}
	type w struct {
		path, name string
		v          core.RegValue
	}
	var writes []w
	add := func(path, name string, v core.RegValue, note string) error {
		cur, err := c.Reg.Get("HKLM", path, name)
		if err != nil {
			return err
		}
		if cur.Equal(v) {
			return nil
		}
		plan.Changes = append(plan.Changes, cli.Change{Target: `HKLM\` + path + `\` + name, From: cur.String(), To: v.String(), Note: note})
		writes = append(writes, w{path, name, v})
		return nil
	}
	switch exclude {
	case "":
	case "on":
		if err := add(wuPolicy, "ExcludeWUDriversInQualityUpdate", core.Dword(1), "WU no longer replaces your GPU/chipset drivers; you update drivers yourself"); err != nil {
			return err
		}
	case "off":
		if err := add(wuPolicy, "ExcludeWUDriversInQualityUpdate", core.Absent(), "policy removed: Windows default"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: --exclude-drivers on|off", cli.ErrUsage)
	}
	switch do {
	case "":
	case "off":
		if err := add(doPolicy, "DODownloadMode", core.Dword(0), "HTTP only, no peering (updates still download)"); err != nil {
			return err
		}
	case "lan":
		if err := add(doPolicy, "DODownloadMode", core.Dword(1), "peering only with PCs behind the same NAT"); err != nil {
			return err
		}
	case "default":
		if err := add(doPolicy, "DODownloadMode", core.Absent(), "policy removed: Windows default"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: --delivery-optimization lan|off|default", cli.ErrUsage)
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for _, x := range writes {
		if _, err := journal.SetRegistry(c, ss, c.Reg, "HKLM", x.path, x.name, x.v); err != nil {
			return err
		}
	}
	c.UI.OK("policies updated (Settings may show 'managed by your organization')")
	return nil
}
