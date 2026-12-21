package system

import (
	"fmt"
	"math"
	"sort"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/win/pnp"
)

// RawCounts holds per-device WM_INPUT movement counts per wall-clock second,
// plus whether the test window was in the foreground for that whole second.
type RawCounts struct {
	Devices    map[string][]int // device path -> counts per second
	Foreground []bool           // per second
}

// MouseRecorder records raw input in a visible, foreground window.
type MouseRecorder func(seconds int, status func(string)) (RawCounts, error)

// Swapped in tests.
var recordMouse MouseRecorder = recordRawInput

// DeviceRate is the measured report rate of one mouse.
type DeviceRate struct {
	Device    string  `json:"device"`
	VID       string  `json:"vid,omitempty"`
	PID       string  `json:"pid,omitempty"`
	Seconds   int     `json:"secondsMeasured"`
	Median    float64 `json:"medianHz"`
	Peak      int     `json:"peakHz"`
	Mean      float64 `json:"meanHz"`
	CV        float64 `json:"variationPercent"`
	Nominal   int     `json:"nominalHz"` // nearest standard rate (125..8000)
	Stability string  `json:"stability"`
}

// MouseTestResult is the `system mousetest` result.
type MouseTestResult struct {
	Devices []DeviceRate `json:"devices"`
	Note    string       `json:"note"`
}

var nominalRates = []int{125, 250, 500, 1000, 2000, 4000, 8000}

func nearestNominal(v float64) int {
	best, bd := 0, math.MaxFloat64
	for _, r := range nominalRates {
		if d := math.Abs(math.Log(v / float64(r))); d < bd {
			best, bd = r, d
		}
	}
	return best
}

// Analyze turns raw per-second counts into rates. Seconds without movement or
// without foreground focus are discarded, as is the first counted second of
// each device (it is usually partial).
func AnalyzeMouse(rc RawCounts) []DeviceRate {
	var out []DeviceRate
	for dev, counts := range rc.Devices {
		var vals []float64
		first := true
		for i, n := range counts {
			if n <= 0 || i >= len(rc.Foreground) || !rc.Foreground[i] {
				continue
			}
			if first {
				first = false
				continue
			}
			vals = append(vals, float64(n))
		}
		if len(vals) == 0 {
			continue
		}
		sort.Float64s(vals)
		r := DeviceRate{Device: dev, Seconds: len(vals), Peak: int(vals[len(vals)-1])}
		r.VID, r.PID = pnp.VIDPID(dev)
		if len(vals)%2 == 1 {
			r.Median = vals[len(vals)/2]
		} else {
			r.Median = (vals[len(vals)/2-1] + vals[len(vals)/2]) / 2
		}
		sum := 0.0
		for _, v := range vals {
			sum += v
		}
		r.Mean = sum / float64(len(vals))
		ss := 0.0
		for _, v := range vals {
			ss += (v - r.Mean) * (v - r.Mean)
		}
		if r.Mean > 0 {
			r.CV = math.Sqrt(ss/float64(len(vals))) / r.Mean * 100
		}
		r.Nominal = nearestNominal(r.Median)
		switch {
		case len(vals) < 3:
			r.Stability = "too few seconds — move the mouse continuously for longer"
		case r.CV < 5:
			r.Stability = "stable"
		case r.CV < 15:
			r.Stability = "slightly variable (normal if movement speed varied)"
		default:
			r.Stability = "unstable — keep moving fast in circles; check cable/receiver distance, hubs, USB port"
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Peak > out[j].Peak })
	return out
}

// pollingHint tells owners of a fast mouse what is known about its price.
func pollingHint(hz int) string {
	if hz < 2000 {
		return ""
	}
	return fmt.Sprintf("%d Hz: every report costs CPU time, and no published measurement shows what this does to CS2. "+
		"To find out on this PC, compare it with 1000 Hz: cs2opt benchmark run --runs 5 --label 1000hz, then the same with --label %dhz, then cs2opt benchmark compare 1000hz %dhz", hz, hz, hz)
}

func runMouseTest(c *cli.Ctx, args []string) error {
	fs := c.Flags("system mousetest", "Measures the report rate Windows delivers from your mouse (WM_INPUT events per second, Raw Input).\n"+
		"A small test window opens: click it, then move the mouse fast in circles. It must stay in the FOREGROUND:\n"+
		"Windows 11 slows raw input for background windows (to about 125 Hz according to user reports), so a hidden or\n"+
		"background listener would under-read. This measures delivery to Windows, not the sensor or the game.")
	seconds := fs.Int("seconds", 10, "measurement length in seconds (3-60)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if *seconds < 3 || *seconds > 60 {
		return fmt.Errorf("%w: --seconds must be 3..60", cli.ErrUsage)
	}
	c.UI.Info("opening the test window — click it, then move your mouse quickly in circles for %d s", *seconds)
	rc, err := recordMouse(*seconds, func(s string) { c.UI.Info("%s", s) })
	if err != nil {
		return err
	}
	res := MouseTestResult{Devices: AnalyzeMouse(rc),
		Note: "Report rate seen by Windows (WM_INPUT per second while moving, foreground window). The polling rate itself is set by the mouse firmware/software."}
	if len(res.Devices) == 0 {
		return c.Emit(res, func() {
			c.UI.Warn("no movement recorded while the test window was in the foreground — click the window and move the mouse, then retry")
		})
	}
	return c.Emit(res, func() {
		u := c.UI
		u.Header("Mouse report rate (measured)")
		var rows [][]string
		for _, d := range res.Devices {
			id := d.Device
			if d.VID != "" {
				id = d.VID + ":" + d.PID
			}
			rows = append(rows, []string{id, fmt.Sprintf("%.0f", d.Median), fmt.Sprint(d.Peak), fmt.Sprintf("≈%d Hz", d.Nominal), fmt.Sprintf("%.1f%%", d.CV), fmt.Sprint(d.Seconds), d.Stability})
		}
		u.Table([]string{"DEVICE", "MEDIAN/s", "PEAK/s", "NOMINAL", "VARIATION", "SECONDS", "STABILITY"}, rows)
		u.Info("%s", res.Note)
		if hint := pollingHint(res.Devices[0].Nominal); hint != "" {
			u.Info("%s", hint)
		}
		if res.Devices[0].Nominal == 125 {
			u.Warn("≈125 Hz: either the mouse is set to 125 Hz or the window lost focus (Windows throttles background raw input)")
		}
	})
}
