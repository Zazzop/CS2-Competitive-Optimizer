package win

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/win/pnp"
)

const kindDevice = "device-remove"

// Classes whose ghost entries may be removed.
var removableClasses = map[string]string{
	"net":       "old network adapter — removing it loses its IP/DNS/VPN settings if the adapter returns",
	"usb":       "old USB device/hub",
	"hidclass":  "old HID device",
	"mouse":     "old mouse",
	"keyboard":  "old keyboard",
	"diskdrive": "old USB drive",
	"volume":    "volume of removed media",
	"monitor":   "old monitor",
	"wpd":       "old phone/portable device",
	"media":     "old USB audio/video device",
	"image":     "old USB camera/scanner",
}

// Instance-ID prefixes that are never removed.
var protectedPrefixes = []string{`ROOT\`, `SWD\`, `BTH`, `ACPI\`, `ACPI_HAL\`, `PCI\`, `HTREE\`, `STORAGE\VOLUMESNAPSHOT`, `{`, `SW\`, `DISPLAY\NVD0000`}

// GhostDevice is a non-present device.
type GhostDevice struct {
	InstanceID  string    `json:"instanceId"`
	Class       string    `json:"class"`
	Name        string    `json:"name"`
	LastRemoval time.Time `json:"lastRemoval,omitempty"`
	AgeDays     int       `json:"ageDays"` // -1 = unknown
	Removable   bool      `json:"removable"`
	Reason      string    `json:"reason"`
}

// Classify decides whether a ghost device may be removed.
func Classify(d pnp.Device) (bool, string) {
	id := strings.ToUpper(d.InstanceID)
	for _, p := range protectedPrefixes {
		if strings.HasPrefix(id, p) {
			return false, "protected (" + strings.TrimSuffix(p, `\`) + " devices: system/software/Bluetooth/PCI)"
		}
	}
	if strings.Contains(id, "00001124-0000-1000-8000-00805F9B34FB") || pnp.HasPrefixFold(d.Parent, "BTH") {
		return false, "protected (Bluetooth: removing would unpair the device)"
	}
	why, ok := removableClasses[strings.ToLower(d.Class)]
	if !ok {
		return false, "class " + d.Class + " is not on the removable list"
	}
	if (strings.EqualFold(d.Class, "MEDIA") || strings.EqualFold(d.Class, "Image")) && !strings.HasPrefix(id, `USB\`) {
		return false, "only USB media devices are removable"
	}
	return true, why
}

// Ghosts lists non-present devices with their classification.
func Ghosts(devs []pnp.Device, now time.Time) []GhostDevice {
	var out []GhostDevice
	for _, d := range devs {
		if d.Present {
			continue
		}
		g := GhostDevice{InstanceID: d.InstanceID, Class: d.Class, Name: d.Name, LastRemoval: d.LastRemoval, AgeDays: -1}
		if !d.LastRemoval.IsZero() && d.LastRemoval.Year() > 1601 {
			g.AgeDays = int(now.Sub(d.LastRemoval).Hours() / 24)
		}
		g.Removable, g.Reason = Classify(d)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Class != out[j].Class {
			return out[i].Class < out[j].Class
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// GhostReport is the `windows devices` result.
type GhostReport struct {
	Ghosts    []GhostDevice `json:"ghosts"`
	Removable int           `json:"removable"`
	Note      string        `json:"note"`
}

func (r GhostReport) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, g := range r.Ghosts {
		rows = append(rows, []string{g.Class, g.Name, g.InstanceID, fmt.Sprint(g.AgeDays), fmt.Sprint(g.Removable), g.Reason})
	}
	return []string{"class", "name", "instanceId", "ageDays", "removable", "reason"}, rows
}

type deviceHandler struct{}

func (deviceHandler) Validate(e *journal.Entry) error {
	var d pnp.Device
	if err := json.Unmarshal(e.Before, &d); err != nil {
		return err
	}
	if ok, why := Classify(d); !ok {
		return errors.New(why)
	}
	return nil
}

func (deviceHandler) Revert(_ context.Context, _ journal.Env, e *journal.Entry) error {
	if failedApply(e) {
		return nil
	}
	return journal.CannotUndo("a removed ghost device cannot be restored by rollback; it re-appears (and its driver reinstalls from the DriverStore) when the hardware is reconnected — per-device settings are lost")
}

func runDevices(c *cli.Ctx, args []string) error {
	fs := c.Flags("windows devices", "Lists ghost (non-present) devices via SetupAPI. Removal (pnputil /remove-device) only for safe classes and devices not seen for --min-days.")
	remove := fs.Bool("remove", false, "remove ghost devices of the selected --class (preview unless --apply)")
	class := fs.String("class", "", "classes to remove, e.g. USB,HIDClass,Monitor,Net,DiskDrive,Volume")
	id := fs.String("id", "", "remove only this instance ID")
	minDays := fs.Int("min-days", 30, "only remove devices absent for at least this many days (unknown age is skipped unless 0)")
	all := fs.Bool("all", false, "also list protected ghost devices")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	devs, err := pnp.Enumerate(true)
	if err != nil {
		return fmt.Errorf("device enumeration (SetupAPI): %w", err)
	}
	gs := Ghosts(devs, time.Now())
	rep := GhostReport{Note: "Removed ghost devices re-appear when the hardware is reconnected; drivers stay in the DriverStore."}
	for _, g := range gs {
		if g.Removable {
			rep.Removable++
		}
		if g.Removable || *all {
			rep.Ghosts = append(rep.Ghosts, g)
		}
	}
	if !*remove {
		return c.Emit(rep, func() {
			c.UI.Header(fmt.Sprintf("Ghost devices — %d removable of %d non-present", rep.Removable, len(gs)))
			var rows [][]string
			for _, g := range rep.Ghosts {
				age := "?"
				if g.AgeDays >= 0 {
					age = fmt.Sprint(g.AgeDays)
				}
				rows = append(rows, []string{g.Class, g.Name, age, fmt.Sprint(g.Removable), g.InstanceID})
			}
			c.UI.Table([]string{"CLASS", "NAME", "DAYS", "REMOVABLE", "INSTANCE ID"}, rows)
			if !*all && len(gs) > rep.Removable {
				c.UI.Info("%d protected ghost devices hidden (Bluetooth, software, system) — add --all to list them", len(gs)-rep.Removable)
			}
			c.UI.Info("%s Remove: cs2opt windows devices --remove --class USB,HIDClass --apply", rep.Note)
		})
	}
	classes := splitList(*class)
	if len(classes) == 0 && *id == "" {
		return fmt.Errorf("%w: --remove needs --class (e.g. USB,HIDClass,Monitor) or --id", cli.ErrUsage)
	}
	plan := cli.Plan{Title: "Remove ghost devices", Warning: rep.Note}
	var targets []pnp.Device
	byID := pnp.NewIndex(devs)
	for _, g := range gs {
		if !g.Removable {
			if *id != "" && strings.EqualFold(g.InstanceID, *id) {
				return fmt.Errorf("refusing to remove %s: %s", g.InstanceID, g.Reason)
			}
			continue
		}
		if *id != "" && !strings.EqualFold(g.InstanceID, *id) {
			continue
		}
		if *id == "" && !containsFold(classes, g.Class) {
			continue
		}
		if *minDays > 0 && (g.AgeDays < 0 || g.AgeDays < *minDays) {
			continue
		}
		d, _ := byID.Get(g.InstanceID)
		targets = append(targets, d)
		note := removableClasses[strings.ToLower(g.Class)]
		plan.Changes = append(plan.Changes, cli.Change{Target: g.Name + " [" + g.Class + "]", From: g.InstanceID, To: "removed", Note: note})
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	removed := 0
	for _, d := range targets {
		d := d
		err := ss.Do(c, kindDevice, "device "+d.InstanceID, d, map[string]string{"state": "removed"}, func() error {
			_, err := c.Run.Run(core.WithTimeout(c, core.TimeoutChange), "pnputil.exe", "/remove-device", d.InstanceID)
			return err
		})
		if err != nil {
			c.UI.Warn("%s: %v", d.InstanceID, err)
			continue
		}
		removed++
	}
	c.UI.OK("%d ghost device(s) removed", removed)
	return nil
}

// failedApply reports an entry whose apply step failed (nothing to undo).
func failedApply(e *journal.Entry) bool {
	return e.State == journal.Pending && e.Error != ""
}
