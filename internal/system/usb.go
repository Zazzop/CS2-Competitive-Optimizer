package system

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/win/pnp"
)

const kindUSBPower = "usb-power"

// InputDevice is a USB mouse/keyboard and its path to the host controller.
type InputDevice struct {
	Kind             string   `json:"kind"` // mouse, keyboard
	Name             string   `json:"name"`
	HIDInstance      string   `json:"hidInstance"`
	USBDevice        string   `json:"usbDevice"`
	USBInterface     string   `json:"usbInterface,omitempty"` // MI_xx node of composite devices
	VID              string   `json:"vid"`
	PID              string   `json:"pid"`
	Hubs             []string `json:"hubs"` // external/internal hub instance IDs between device and root hub
	Controller       string   `json:"controller"`
	ControllerName   string   `json:"controllerName"`
	ControllerVendor string   `json:"controllerVendor"`
	PowerSave        string   `json:"allowTurnOff"` // on/off/unknown (MSPower_DeviceEnable of the USB device)
}

// USBController is a host controller with its devices.
type USBController struct {
	InstanceID string   `json:"instanceId"`
	Name       string   `json:"name"`
	Vendor     string   `json:"vendor"`
	Devices    []string `json:"devices"`
}

// USBReport is the `system usb` result.
type USBReport struct {
	Controllers      []USBController `json:"controllers"`
	Inputs           []InputDevice   `json:"inputDevices"`
	NonUSBInputs     []string        `json:"nonUsbInputs"`
	SelectiveSuspend string          `json:"selectiveSuspendAC"`
	SelectiveDC      string          `json:"selectiveSuspendDC"`
	Notes            []string        `json:"notes"`
}

func (r USBReport) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, d := range r.Inputs {
		rows = append(rows, []string{d.Kind, d.Name, d.VID + ":" + d.PID, d.ControllerVendor, d.ControllerName, fmt.Sprint(len(d.Hubs)), d.PowerSave, d.USBDevice})
	}
	return []string{"kind", "name", "vid:pid", "controllerVendor", "controller", "hubs", "allowTurnOff", "usbDevice"}, rows
}

func isRootHub(id string) bool { return pnp.HasPrefixFold(id, `USB\ROOT_HUB`) }

// BuildUSB derives the USB topology from present devices (pure).
func BuildUSB(devs []pnp.Device) USBReport {
	ix := pnp.NewIndex(devs)
	rep := USBReport{}
	ctrls := map[string]*USBController{}
	ctrlOf := func(id string) (pnp.Device, []pnp.Device, bool) {
		var hubs []pnp.Device
		for _, a := range ix.Ancestors(id) {
			if isRootHub(a.InstanceID) {
				p, ok := ix.Get(a.Parent)
				return p, hubs, ok
			}
			if pnp.HasPrefixFold(a.InstanceID, `USB\VID_`) && !strings.Contains(strings.ToUpper(a.InstanceID), "&MI_") {
				hubs = append(hubs, a)
			}
		}
		return pnp.Device{}, nil, false
	}
	seen := map[string]bool{}
	for _, d := range devs {
		if !d.Present {
			continue
		}
		if isRootHub(d.InstanceID) {
			if p, ok := ix.Get(d.Parent); ok && ctrls[strings.ToUpper(p.InstanceID)] == nil {
				ctrls[strings.ToUpper(p.InstanceID)] = &USBController{InstanceID: p.InstanceID, Name: p.Name, Vendor: pnp.VendorName(pnp.PCIVendor(p.InstanceID))}
			}
		}
		kind := ""
		switch {
		case strings.EqualFold(d.Class, "Mouse"):
			kind = "mouse"
		case strings.EqualFold(d.Class, "Keyboard"):
			kind = "keyboard"
		default:
			continue
		}
		ctrl, chain, ok := ctrlOf(d.InstanceID)
		if !ok || len(chain) == 0 {
			rep.NonUSBInputs = append(rep.NonUSBInputs, fmt.Sprintf("%s: %s (%s)", kind, d.Name, d.InstanceID))
			continue
		}
		usbDev := chain[0]
		key := kind + "|" + strings.ToUpper(usbDev.InstanceID)
		if seen[key] {
			continue
		}
		seen[key] = true
		vid, pid := pnp.VIDPID(usbDev.InstanceID)
		iface := ""
		for _, a := range ix.Ancestors(d.InstanceID) {
			if pnp.HasPrefixFold(a.InstanceID, `USB\VID_`) && strings.Contains(strings.ToUpper(a.InstanceID), "&MI_") {
				iface = a.InstanceID
				break
			}
		}
		in := InputDevice{Kind: kind, Name: d.Name, HIDInstance: d.InstanceID, USBDevice: usbDev.InstanceID, USBInterface: iface, VID: vid, PID: pid,
			Controller: ctrl.InstanceID, ControllerName: ctrl.Name, ControllerVendor: pnp.VendorName(pnp.PCIVendor(ctrl.InstanceID)), PowerSave: "unknown"}
		for _, h := range chain[1:] {
			in.Hubs = append(in.Hubs, h.InstanceID)
		}
		rep.Inputs = append(rep.Inputs, in)
	}
	for _, d := range devs {
		if !d.Present || !pnp.HasPrefixFold(d.InstanceID, `USB\VID_`) || strings.Contains(strings.ToUpper(d.InstanceID), "&MI_") {
			continue
		}
		if ctrl, _, ok := ctrlOf(d.InstanceID); ok {
			if c := ctrls[strings.ToUpper(ctrl.InstanceID)]; c != nil {
				c.Devices = append(c.Devices, d.Name+" ["+d.InstanceID+"]")
			}
		}
	}
	for _, c := range ctrls {
		sort.Strings(c.Devices)
		rep.Controllers = append(rep.Controllers, *c)
	}
	sort.Slice(rep.Controllers, func(i, j int) bool { return rep.Controllers[i].InstanceID < rep.Controllers[j].InstanceID })
	for _, in := range rep.Inputs {
		if len(in.Hubs) > 0 {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%s %s is behind %d hub(s) — plug it directly into a motherboard/laptop port (hubs, docks and monitor hubs add a hop and their own power management)", in.Kind, in.Name, len(in.Hubs)))
		}
	}
	rep.Notes = append(rep.Notes, "Polling (report) rate is set by the mouse firmware/vendor software — Windows cannot change it. Measure it with: cs2opt system mousetest")
	return rep
}

// PowerEntry is one MSPower_DeviceEnable instance.
type PowerEntry struct {
	InstanceName string `json:"InstanceName"`
	Enable       bool   `json:"Enable"`
}

const powerListScript = `Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable | Select-Object InstanceName,Enable`

// MatchPower finds the MSPower entry for a device instance ID ("<id>_0").
func MatchPower(ps []PowerEntry, id string) (PowerEntry, bool) {
	for _, p := range ps {
		n := p.InstanceName
		if i := strings.LastIndex(n, "_"); i > 0 && strings.EqualFold(n[:i], id) {
			return p, true
		}
	}
	return PowerEntry{}, false
}

var powerNameRe = regexp.MustCompile(`(?i)^USB\\[A-Z0-9&_.#{}\\-]+_\d+$`)

type usbPowerState struct {
	Instance string `json:"instance"`
	Enable   bool   `json:"enable"`
}

type usbPowerHandler struct{}

func (usbPowerHandler) Validate(e *journal.Entry) error {
	var s usbPowerState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	if !powerNameRe.MatchString(s.Instance) {
		return fmt.Errorf("instance %q is not a USB device power entry", s.Instance)
	}
	return nil
}

func (usbPowerHandler) Revert(ctx context.Context, env journal.Env, e *journal.Entry) error {
	var s usbPowerState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	return setPower(ctx, env.Run, s.Instance, s.Enable)
}

func setPower(ctx context.Context, r core.Runner, instance string, enable bool) error {
	if !powerNameRe.MatchString(instance) {
		return errors.New("refusing: not a USB device power entry")
	}
	val := "$false"
	if enable {
		val = "$true"
	}
	script := `$i=Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable | Where-Object { $_.InstanceName -eq ` + psQuote(instance) + ` };` +
		`if(-not $i){throw 'power entry not found'};Set-CimInstance -InputObject $i -Property @{Enable=` + val + `}`
	_, err := ps(ctx, r, script)
	return err
}

// SelectiveSuspend reads the active power scheme's USB selective suspend
// setting (AC, DC) through powrprof (GUIDs, no localized powercfg text).
var SelectiveSuspend = readSelectiveSuspend

func ssName(v uint32, err error) string {
	if err != nil {
		return "unknown"
	}
	if v == 0 {
		return "disabled"
	}
	return "enabled"
}

func runUSB(c *cli.Ctx, args []string) error {
	fs := c.Flags("system usb", "USB topology: host controllers (Intel/AMD/ASMedia...), hubs and where your mouse/keyboard are connected.\n"+
		"Optional: turn off 'Allow the computer to turn off this device to save power' (MSPower_DeviceEnable) for input devices.")
	powerSave := fs.String("power-save", "", "off|on: per-device power saving (needs --device or --input-devices)")
	device := fs.String("device", "", "USB device instance ID")
	inputs := fs.Bool("input-devices", false, "target the USB nodes (and hubs) of all mice/keyboards")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	devs, err := pnp.Enumerate(false)
	if err != nil {
		return fmt.Errorf("device enumeration: %w", err)
	}
	rep := BuildUSB(devs)
	var power []PowerEntry
	perr := psJSON(c, c.Run, powerListScript, &power)
	for i := range rep.Inputs {
		for _, id := range []string{rep.Inputs[i].USBDevice, rep.Inputs[i].USBInterface} {
			if p, ok := MatchPower(power, id); ok && id != "" {
				rep.Inputs[i].PowerSave = map[bool]string{true: "on", false: "off"}[p.Enable]
				break
			}
		}
	}
	if perr != nil {
		rep.Notes = append(rep.Notes, "per-device power state unavailable (root\\wmi may need administrator rights): "+perr.Error())
	}
	ac, dc, sserr := SelectiveSuspend()
	rep.SelectiveSuspend, rep.SelectiveDC = ssName(ac, sserr), ssName(dc, sserr)
	if *powerSave != "" {
		return usbPowerChange(c, rep, power, strings.ToLower(*powerSave), *device, *inputs)
	}
	return c.Emit(rep, func() {
		u := c.UI
		u.Header("USB host controllers")
		for _, ct := range rep.Controllers {
			u.Println(fmt.Sprintf("  %s — %s [%s]", ct.Vendor, ct.Name, ct.InstanceID))
			for _, d := range ct.Devices {
				u.Println("      " + d)
			}
		}
		u.Header("Input devices")
		var rows [][]string
		for _, d := range rep.Inputs {
			rows = append(rows, []string{d.Kind, d.Name, d.VID + ":" + d.PID, d.ControllerVendor, fmt.Sprint(len(d.Hubs)), d.PowerSave})
		}
		u.Table([]string{"KIND", "NAME", "VID:PID", "CONTROLLER", "HUBS", "ALLOW TURN-OFF"}, rows)
		for _, n := range rep.NonUSBInputs {
			u.Println("  non-USB: " + n)
		}
		u.KV([][2]string{{"USB selective suspend (AC/DC, active plan, read-only)", rep.SelectiveSuspend + " / " + rep.SelectiveDC}})
		for _, n := range rep.Notes {
			u.Info("%s", n)
		}
	})
}

func usbPowerChange(c *cli.Ctx, rep USBReport, power []PowerEntry, mode, device string, inputs bool) error {
	if mode != "off" && mode != "on" {
		return fmt.Errorf("%w: --power-save off|on", cli.ErrUsage)
	}
	want := mode == "on"
	var targets []string
	switch {
	case device != "":
		if !pnp.HasPrefixFold(device, `USB\`) {
			return fmt.Errorf("%w: --device must be a USB instance ID (USB\\VID_...)", cli.ErrUsage)
		}
		targets = []string{device}
	case inputs:
		for _, in := range rep.Inputs {
			targets = append(targets, in.USBDevice)
			if in.USBInterface != "" {
				targets = append(targets, in.USBInterface)
			}
			targets = append(targets, in.Hubs...)
		}
	default:
		return fmt.Errorf("%w: --power-save needs --device ID or --input-devices", cli.ErrUsage)
	}
	if len(power) == 0 {
		return errors.New("MSPower_DeviceEnable is not readable — run from an administrator terminal")
	}
	plan := cli.Plan{Title: "USB device power saving ('Allow the computer to turn off this device')",
		Warning: "Effect is usually small for wired gaming mice (HID selective suspend is opt-in per device); it can help wireless receivers that drop the first input after idle. Takes effect after replug/reboot on some drivers."}
	var entries []PowerEntry
	seen := map[string]bool{}
	for _, t := range targets {
		p, ok := MatchPower(power, t)
		if !ok || seen[strings.ToUpper(p.InstanceName)] || !powerNameRe.MatchString(p.InstanceName) {
			continue
		}
		seen[strings.ToUpper(p.InstanceName)] = true
		if p.Enable == want {
			continue
		}
		entries = append(entries, p)
		plan.Changes = append(plan.Changes, cli.Change{Target: p.InstanceName, From: onOff(p.Enable), To: onOff(want)})
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for _, p := range entries {
		p := p
		if err := ss.Do(c, kindUSBPower, "usb power "+p.InstanceName, usbPowerState{p.InstanceName, p.Enable}, usbPowerState{p.InstanceName, want},
			func() error { return setPower(c, c.Run, p.InstanceName, want) }); err != nil {
			return err
		}
	}
	return nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
