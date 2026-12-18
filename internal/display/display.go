// Package display analyses monitors ("ZOWIE Monitor"): active displays,
// current mode, supported refresh rates, DPI scaling and the monitor model.
// It is read-only: GPU scaling mode (NVIDIA Control Panel) and monitor OSD
// features (DyAc, Black eQualizer, picture modes) have no documented API.
package display

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

const module = "display"

func init() {
	advice.Register(advice.Check{Name: "display: refresh rate and monitor", Module: module, Run: Findings})
}

// Mode is one display mode.
type Mode struct {
	Width        int `json:"width"`
	Height       int `json:"height"`
	RefreshHz    int `json:"refreshHz"`
	BitsPerPixel int `json:"bpp"`
	Orientation  int `json:"orientation,omitempty"`
	FixedOutput  int `json:"fixedOutput,omitempty"` // DMDFO_*: 0 default, 1 stretch, 2 center
}

func (m Mode) String() string { return fmt.Sprintf("%dx%d @ %d Hz", m.Width, m.Height, m.RefreshHz) }

// Display is one attached display output.
type Display struct {
	Device      string `json:"device"` // \\.\DISPLAY1
	Adapter     string `json:"adapter"`
	MonitorName string `json:"monitorName"`
	MonitorID   string `json:"monitorId"`
	Primary     bool   `json:"primary"`
	Current     Mode   `json:"current"`
	Modes       []Mode `json:"-"`
	DPI         int    `json:"dpi,omitempty"`
	ScalePct    int    `json:"scalePct,omitempty"`
	Model       string `json:"model,omitempty"` // from EDID (WmiMonitorID)
	Maker       string `json:"maker,omitempty"` // PnP manufacturer id (e.g. BNQ)
	Year        int    `json:"year,omitempty"`
	hmon        uintptr
}

// API abstracts the Win32 display calls (faked in tests).
type API interface {
	Displays() ([]Display, error)
	DDCProbe(d Display) (string, error)
}

// api is swapped in tests.
var api API = winAPI{}

// MonitorID is one WmiMonitorID entry (EDID strings as UTF-16 code arrays).
type MonitorID struct {
	Instance     string `json:"Instance"`
	Active       bool   `json:"Active"`
	Manufacturer []int  `json:"Manufacturer"`
	Product      []int  `json:"Product"`
	Name         []*int `json:"Name"`
	Year         int    `json:"Year"`
}

const wmiScript = `Get-CimInstance -Namespace root\wmi -ClassName WmiMonitorID -ErrorAction SilentlyContinue | ForEach-Object { ` +
	`[pscustomobject]@{Instance=$_.InstanceName; Active=$_.Active; Manufacturer=@($_.ManufacturerName); Product=@($_.ProductCodeID); ` +
	`Name=@($_.UserFriendlyName); Year=[int]$_.YearOfManufacture} }`

func codes(a []int) string {
	var b strings.Builder
	for _, c := range a {
		if c == 0 {
			break
		}
		b.WriteRune(rune(c))
	}
	return strings.TrimSpace(b.String())
}

func codesPtr(a []*int) string {
	var v []int
	for _, p := range a {
		if p == nil {
			break
		}
		v = append(v, *p)
	}
	return codes(v)
}

var pnpRe = regexp.MustCompile(`(?i)(?:DISPLAY|MONITOR)\\([A-Z]{3}[0-9A-F]{4})\\`)

// PnPCode extracts e.g. "DELD0D9" from DISPLAY\DELD0D9\... or MONITOR\DELD0D9\...
func PnPCode(id string) string {
	m := pnpRe.FindStringSubmatch(id)
	if m == nil {
		return ""
	}
	return strings.ToUpper(m[1])
}

// Attach fills Model/Maker/Year from WmiMonitorID entries (matched by PnP code).
func Attach(ds []Display, ids []MonitorID) {
	for i := range ds {
		code := PnPCode(ds[i].MonitorID)
		for _, m := range ids {
			if code != "" && PnPCode(m.Instance) == code {
				ds[i].Model = codesPtr(m.Name)
				ds[i].Maker = codes(m.Manufacturer)
				ds[i].Year = m.Year
				if ds[i].Model == "" {
					ds[i].Model = ds[i].Maker + " " + codes(m.Product) + " (no EDID name)"
				}
			}
		}
		if ds[i].DPI > 0 {
			ds[i].ScalePct = int(math.Round(float64(ds[i].DPI) * 100 / 96))
		}
	}
}

// RefreshRates returns the distinct refresh rates available at w×h.
func RefreshRates(modes []Mode, w, h int) []int {
	seen := map[int]bool{}
	var out []int
	for _, m := range modes {
		if m.Width == w && m.Height == h && m.RefreshHz > 1 && !seen[m.RefreshHz] {
			seen[m.RefreshHz] = true
			out = append(out, m.RefreshHz)
		}
	}
	sort.Ints(out)
	return out
}

// MaxMode returns the highest refresh rate over all modes and the largest
// resolution (native panel resolution heuristic).
func MaxMode(modes []Mode) (maxHz int, native Mode) {
	for _, m := range modes {
		if m.RefreshHz > maxHz {
			maxHz = m.RefreshHz
		}
		if m.Width*m.Height > native.Width*native.Height || (m.Width*m.Height == native.Width*native.Height && m.RefreshHz > native.RefreshHz) {
			native = m
		}
	}
	return
}

// Analysis is the evaluated state of one display.
type Analysis struct {
	Display
	RatesAtCurrent []int    `json:"ratesAtCurrent"`
	MaxAtCurrent   int      `json:"maxAtCurrentHz"`
	MaxAnyHz       int      `json:"maxAnyHz"`
	Native         Mode     `json:"native"`
	BelowMax       bool     `json:"belowMax"`
	Zowie          bool     `json:"zowieOrBenq"`
	DDC            string   `json:"ddc,omitempty"`
	Notes          []string `json:"notes,omitempty"`
}

// Analyze evaluates one display (pure).
func Analyze(d Display) Analysis {
	a := Analysis{Display: d, RatesAtCurrent: RefreshRates(d.Modes, d.Current.Width, d.Current.Height)}
	a.MaxAnyHz, a.Native = MaxMode(d.Modes)
	if n := len(a.RatesAtCurrent); n > 0 {
		a.MaxAtCurrent = a.RatesAtCurrent[n-1]
	}
	a.BelowMax = a.MaxAtCurrent > 0 && d.Current.RefreshHz > 0 && d.Current.RefreshHz < a.MaxAtCurrent-1
	up := strings.ToUpper(d.Model + " " + d.Maker + " " + d.MonitorName)
	a.Zowie = strings.Contains(up, "ZOWIE") || strings.Contains(up, "BNQ") || strings.Contains(up, "BENQ")
	if a.Zowie {
		a.Notes = append(a.Notes, "BenQ ZOWIE: DyAc/DyAc+/DyAc 2, Black eQualizer, Color Vibrance, AMA and picture modes are OSD (or S.Switch) settings — no documented Windows API can read or set them. Set them on the monitor; DyAc needs the monitor's max refresh (e.g. XL2546K: 240 Hz) and is incompatible with VRR.")
	}
	if a.Native.Width > 0 && d.Current.Width > 0 && d.Current.Width*a.Native.Height != a.Native.Width*d.Current.Height {
		a.Notes = append(a.Notes, fmt.Sprintf("desktop runs %dx%d on a %dx%d panel (different aspect). In-game 4:3 stretch vs black bars depends on the GPU scaling mode (NVIDIA Control Panel › Adjust desktop size and position) or the monitor's OSD scaling — neither is controllable through a documented API.", d.Current.Width, d.Current.Height, a.Native.Width, a.Native.Height))
	}
	if a.MaxAnyHz > a.MaxAtCurrent && a.MaxAtCurrent > 0 {
		a.Notes = append(a.Notes, fmt.Sprintf("%d Hz is available, but only at other resolutions", a.MaxAnyHz))
	}
	return a
}

// Report is the result of display analyze.
type Report struct {
	Displays []Analysis `json:"displays"`
	Notes    []string   `json:"notes"`
}

func (r Report) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, a := range r.Displays {
		rows = append(rows, []string{a.Device, a.Model, a.Current.String(), strconv.Itoa(a.MaxAtCurrent), strconv.Itoa(a.MaxAnyHz), strconv.FormatBool(a.BelowMax), strconv.Itoa(a.ScalePct)})
	}
	return []string{"device", "model", "current", "max_hz_at_current", "max_hz_any", "below_max", "scale_pct"}, rows
}

// Collect enumerates and analyses all displays.
func Collect(c *cli.Ctx, ddc bool) (Report, error) {
	ds, err := api.Displays()
	if err != nil {
		return Report{}, err
	}
	var ids []MonitorID
	if err := core.PowerShellJSON(c, c.Run, wmiScript, &ids); err != nil {
		c.Log.Debug("WmiMonitorID failed", "err", err.Error())
	}
	Attach(ds, ids)
	rep := Report{Notes: []string{
		"GPU scaling mode (NVCP 'Perform scaling on: GPU/Display', aspect/full-screen) has no documented API — set it in the NVIDIA/AMD control panel.",
		"Monitor OSD features (overdrive, DyAc, picture mode) are only reachable via the OSD; DDC/CI is probed read-only (--ddc) and never written.",
	}}
	for _, d := range ds {
		a := Analyze(d)
		if ddc {
			if s, err := api.DDCProbe(d); err == nil {
				a.DDC = s
			} else {
				a.DDC = "probe failed: " + err.Error()
			}
		}
		rep.Displays = append(rep.Displays, a)
	}
	return rep, nil
}

// Commands returns the display command group.
func Commands() []*cli.Command {
	return []*cli.Command{
		{Path: "display analyze", Summary: "Monitors, current mode vs max refresh, supported rates, DPI scaling, ZOWIE/BenQ detection, DDC/CI probe", Run: runAnalyze},
	}
}

func runAnalyze(c *cli.Ctx, args []string) error {
	fs := c.Flags("display analyze", "Read-only. Uses EnumDisplaySettings, GetDpiForMonitor and WmiMonitorID (EDID).")
	ddc := fs.Bool("ddc", false, "also probe DDC/CI (read-only luminance query)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	rep, err := Collect(c, *ddc)
	if err != nil {
		return err
	}
	return c.Emit(rep, func() {
		u := c.UI
		for _, a := range rep.Displays {
			title := a.Device
			if a.Primary {
				title += " (primary)"
			}
			u.Header("Display " + title)
			cur := a.Current.String()
			if a.BelowMax {
				cur = u.Yellow(cur + fmt.Sprintf("  ← %d Hz available at this resolution", a.MaxAtCurrent))
			}
			scale := "n/a"
			if a.ScalePct > 0 {
				scale = fmt.Sprintf("%d%% (%d DPI)", a.ScalePct, a.DPI)
			}
			var rates []string
			for _, r := range a.RatesAtCurrent {
				rates = append(rates, strconv.Itoa(r))
			}
			kv := [][2]string{
				{"Monitor", orNA(a.Model)},
				{"Connected to", a.Adapter},
				{"Current mode", cur},
				{"Refresh rates here", strings.Join(rates, ", ") + " Hz"},
				{"Max refresh (any mode)", fmt.Sprintf("%d Hz", a.MaxAnyHz)},
				{"Native (largest) mode", a.Native.String()},
				{"Scaling", scale},
			}
			if a.DDC != "" {
				kv = append(kv, [2]string{"DDC/CI", a.DDC})
			}
			u.KV(kv)
			for _, n := range a.Notes {
				u.Info("%s", n)
			}
		}
		for _, n := range rep.Notes {
			u.Info("%s", n)
		}
	})
}

func orNA(s string) string {
	if s == "" {
		return "n/a"
	}
	return s
}

func primary(rep Report) (Analysis, error) {
	for _, a := range rep.Displays {
		if a.Primary {
			return a, nil
		}
	}
	if len(rep.Displays) > 0 {
		return rep.Displays[0], nil
	}
	return Analysis{}, errNoDisplays
}

// MaxRefresh returns the primary display's highest refresh rate over all
// modes (used by the cs2 module to check the in-game refresh setting).
func MaxRefresh(c *cli.Ctx) (int, error) {
	ds, err := api.Displays()
	if err != nil {
		return 0, err
	}
	a, err := primary(Report{Displays: func() []Analysis {
		var as []Analysis
		for _, d := range ds {
			as = append(as, Analyze(d))
		}
		return as
	}()})
	if err != nil {
		return 0, err
	}
	if a.MaxAnyHz <= 1 {
		return 0, errors.New("display reports no refresh rates")
	}
	return a.MaxAnyHz, nil
}

// MaxRefreshAt returns the primary display's highest refresh rate at w×h
// (0 if that resolution is not offered).
func MaxRefreshAt(c *cli.Ctx, w, h int) (int, error) {
	ds, err := api.Displays()
	if err != nil {
		return 0, err
	}
	for _, d := range ds {
		if d.Primary || len(ds) == 1 {
			r := RefreshRates(d.Modes, w, h)
			if len(r) == 0 {
				return 0, nil
			}
			return r[len(r)-1], nil
		}
	}
	return 0, errNoDisplays
}

// Findings is the registered check.
func Findings(c *cli.Ctx) ([]advice.Finding, error) {
	rep, err := Collect(c, false)
	if err != nil {
		return nil, err
	}
	return Evaluate(rep), nil
}

// Evaluate turns the report into findings (pure).
func Evaluate(rep Report) []advice.Finding {
	var fs []advice.Finding
	for _, a := range rep.Displays {
		name := a.Device + " " + a.Model
		if a.BelowMax {
			fs = append(fs, advice.Finding{ID: "display.refresh", Module: module, Title: "Monitor runs below its maximum refresh rate: " + name,
				Severity: advice.Warning, Class: advice.ClassProven, Current: fmt.Sprintf("%d Hz", a.Current.RefreshHz), Expected: fmt.Sprintf("%d Hz", a.MaxAtCurrent),
				Detail: "Settings › System › Display › Advanced display › Choose a refresh rate (and set the same rate in CS2's video settings)."})
		} else if a.Current.RefreshHz > 0 {
			fs = append(fs, advice.Finding{ID: "display.refresh", Module: module, Title: "Desktop refresh rate: " + name, Severity: advice.OK, Class: advice.ClassProven,
				Current: fmt.Sprintf("%d Hz", a.Current.RefreshHz)})
		}
		if a.Zowie {
			fs = append(fs, advice.Finding{ID: "display.zowie", Module: module, Title: "BenQ ZOWIE monitor detected: " + a.Model, Severity: advice.Info, Class: advice.ClassHardware,
				Detail: "DyAc / Black eQualizer / AMA are OSD-only (no documented API)."})
		}
	}
	return fs
}
