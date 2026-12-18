package gpu

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/hw"
)

// Sampler collects samples at an interval for a duration (0 = until Ctrl+C).
func Sampler(c *cli.Ctx, smi *SMI, interval, duration time.Duration, onTick func([]Sample)) ([]Sample, error) {
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	var all []Sample
	deadline := time.Time{}
	if duration > 0 {
		deadline = time.Now().Add(duration)
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		ss, err := smi.Samples()
		if err != nil {
			if len(all) == 0 {
				return nil, err
			}
			c.UI.Warn("sample failed: %v", err)
		} else {
			all = append(all, ss...)
			if onTick != nil {
				onTick(ss)
			}
		}
		if !deadline.IsZero() && !time.Now().Add(interval/2).Before(deadline) {
			return all, nil
		}
		select {
		case <-c.Done():
			return all, nil
		case <-t.C:
		}
	}
}

// TelemetryResult is the output of gpu telemetry / gpu vf.
type TelemetryResult struct {
	Source  string    `json:"source"`
	Samples []Sample  `json:"samples"`
	Summary []Stat    `json:"summary,omitempty"`
	PStates []Share   `json:"pstates,omitempty"`
	Reasons []Share   `json:"reasons,omitempty"`
	Notes   []string  `json:"notes,omitempty"`
	Util3D  []float64 `json:"util3dPct,omitempty"` // non-NVIDIA: PDH 3D engine utilisation
}

// CSV exports one row per sample.
func (r TelemetryResult) CSV() ([]string, [][]string) {
	h := []string{"time", "index", "name", "pstate", "util_pct", "temp_c", "clock_mhz", "mem_clock_mhz", "power_w", "limit_w", "mem_used_mib", "fan_pct", "active_reasons"}
	var rows [][]string
	for _, s := range r.Samples {
		rows = append(rows, []string{s.Time.Format(time.RFC3339Nano), strconv.Itoa(s.Index), s.Name, s.PState,
			csvF(s.Util), csvF(s.TempC), csvF(s.ClockMHz), csvF(s.MemClockMHz), csvF(s.PowerW), csvF(s.LimitW),
			csvF(s.MemUsedMiB), csvF(s.FanPct), strings.Join(s.ActiveReasons(), "|")})
	}
	if len(r.Samples) == 0 {
		for i, u := range r.Util3D {
			rows = append(rows, []string{strconv.Itoa(i), "", "", "", csvF(u), "", "", "", "", "", "", "", ""})
		}
	}
	return h, rows
}

func csvF(f float64) string {
	if math.IsNaN(f) {
		return ""
	}
	return strconv.FormatFloat(f, 'f', 2, 64)
}

// Stat summarises one metric.
type Stat struct {
	Metric string  `json:"metric"`
	N      int     `json:"n"`
	Min    float64 `json:"min"`
	Median float64 `json:"median"`
	P95    float64 `json:"p95"`
	Max    float64 `json:"max"`
	Mean   float64 `json:"mean"`
}

// Share is the fraction of samples in a state.
type Share struct {
	Name string  `json:"name"`
	Pct  float64 `json:"pct"`
}

// Summarize computes stats per metric (NaN samples skipped).
func Summarize(ss []Sample) ([]Stat, []Share, []Share) {
	metrics := []struct {
		name string
		get  func(Sample) float64
	}{
		{"clock_mhz", func(s Sample) float64 { return s.ClockMHz }},
		{"mem_clock_mhz", func(s Sample) float64 { return s.MemClockMHz }},
		{"power_w", func(s Sample) float64 { return s.PowerW }},
		{"temp_c", func(s Sample) float64 { return s.TempC }},
		{"util_pct", func(s Sample) float64 { return s.Util }},
		{"fan_pct", func(s Sample) float64 { return s.FanPct }},
	}
	var stats []Stat
	for _, m := range metrics {
		var v []float64
		for _, s := range ss {
			if f := m.get(s); !math.IsNaN(f) {
				v = append(v, f)
			}
		}
		if st, ok := statOf(m.name, v); ok {
			stats = append(stats, st)
		}
	}
	ps, rs := map[string]int{}, map[string]int{}
	for _, s := range ss {
		if s.PState != "" {
			ps[s.PState]++
		}
		for _, r := range s.ActiveReasons() {
			rs[r]++
		}
	}
	return stats, shares(ps, len(ss)), shares(rs, len(ss))
}

func statOf(name string, v []float64) (Stat, bool) {
	if len(v) == 0 {
		return Stat{}, false
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	sum := 0.0
	for _, x := range s {
		sum += x
	}
	return Stat{Metric: name, N: len(s), Min: s[0], Median: pctile(s, 0.5), P95: pctile(s, 0.95), Max: s[len(s)-1], Mean: sum / float64(len(s))}, true
}

// pctile is a nearest-rank percentile on sorted data.
func pctile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return math.NaN()
	}
	i := int(math.Ceil(p*float64(len(sorted)))) - 1
	return sorted[max(0, min(i, len(sorted)-1))]
}

func shares(m map[string]int, n int) []Share {
	var out []Share
	for k, v := range m {
		out = append(out, Share{k, 100 * float64(v) / float64(max(n, 1))})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Pct > out[j].Pct || (out[i].Pct == out[j].Pct && out[i].Name < out[j].Name)
	})
	return out
}

func telemetryCommands() []*cli.Command {
	return []*cli.Command{
		{Path: "gpu telemetry", Summary: "Live GPU telemetry (nvidia-smi; PDH 3D utilisation for AMD/Intel)", Run: runTelemetry},
		{Path: "gpu vf", Summary: "Sample clock/power/temp/P-state/throttle reasons and summarise (voltage is not readable)", Run: runVF},
	}
}

func parseSampling(c *cli.Ctx, path, usage string, defDur time.Duration, args []string) (time.Duration, time.Duration, error) {
	fs := c.Flags(path, usage)
	iv := fs.Duration("interval", time.Second, "sampling interval (min 100ms)")
	dur := fs.Duration("duration", defDur, "how long to sample (0 = until Ctrl+C)")
	if err := cli.Parse(fs, args, false); err != nil {
		return 0, 0, err
	}
	if *iv <= 0 || *dur < 0 {
		return 0, 0, fmt.Errorf("%w: --interval must be > 0 and --duration >= 0", cli.ErrUsage)
	}
	return *iv, *dur, nil
}

func runTelemetry(c *cli.Ctx, args []string) error {
	iv, dur, err := parseSampling(c, "gpu telemetry", "Read-only. Export with --out file.csv. Ctrl+C stops.", 30*time.Second, args)
	if err != nil {
		return err
	}
	smi, err := NewSMI(c)
	if err != nil {
		return telemetryNonNVIDIA(c, iv, dur, err)
	}
	if !c.Opts.JSON {
		c.UI.Header("GPU telemetry (nvidia-smi)")
		c.UI.Printf("%-12s %-3s %-4s %6s %6s %8s %8s %8s %9s  %s\n", "TIME", "GPU", "PST", "UTIL%", "TEMP", "CLOCK", "MEMCLK", "POWER", "VRAM MiB", "LIMITERS")
	}
	ss, err := Sampler(c, smi, iv, dur, func(row []Sample) {
		if c.Opts.JSON {
			return
		}
		for _, s := range row {
			c.UI.Printf("%-12s %-3d %-4s %6s %6s %8s %8s %8s %9s  %s\n", s.Time.Format("15:04:05.000"), s.Index, s.PState,
				fmtF(s.Util, 0, ""), fmtF(s.TempC, 0, "°C"), fmtF(s.ClockMHz, 0, ""), fmtF(s.MemClockMHz, 0, ""),
				fmtF(s.PowerW, 1, "W"), fmtF(s.MemUsedMiB, 0, ""), strings.Join(s.ActiveReasons(), ","))
		}
	})
	if err != nil {
		return err
	}
	res := TelemetryResult{Source: "nvidia-smi", Samples: ss}
	res.Summary, res.PStates, res.Reasons = Summarize(ss)
	return c.Emit(res, func() { renderSummary(c, res) })
}

// gpuEngineCounter is the English PDH path for 3D engine utilisation.
const gpuEngineCounter = `\GPU Engine(*engtype_3D)\Utilization Percentage`

// Util3D sums 3D-engine utilisation per adapter (luid) and returns the
// busiest adapter's percentage (what Task Manager shows as "3D").
func Util3D(sample map[string]float64) float64 {
	per := map[string]float64{}
	for k, v := range sample {
		_, inst, ok := strings.Cut(k, "|")
		if !ok {
			continue
		}
		luid := inst
		if i := strings.Index(inst, "luid_"); i >= 0 {
			luid = inst[i:]
			if j := strings.Index(luid, "_phys"); j >= 0 {
				luid = luid[:j]
			}
		}
		per[luid] += v
	}
	best := 0.0
	for _, v := range per {
		best = math.Max(best, v)
	}
	return math.Min(best, 100)
}

func telemetryNonNVIDIA(c *cli.Ctx, iv, dur time.Duration, cause error) error {
	c.UI.Warn("%v", cause)
	c.UI.Info("AMD/Intel: clocks, temperature and power are only exposed through vendor SDKs (AMD ADLX, Intel IGCL) that need native libraries — not available here. Showing Windows' own 3D-engine utilisation (PDH) instead.")
	q, err := hw.OpenCounters([]string{gpuEngineCounter})
	if err != nil {
		return fmt.Errorf("GPU engine performance counters unavailable: %w", err)
	}
	defer q.Close()
	res := TelemetryResult{Source: "pdh", Notes: []string{"temperature/clock/power unavailable without vendor SDK"}}
	deadline := time.Now().Add(dur)
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		s, err := q.Sample()
		if err == nil {
			u := Util3D(s)
			res.Util3D = append(res.Util3D, u)
			if !c.Opts.JSON {
				c.UI.Printf("%s  3D engine %5.1f%%\n", time.Now().Format("15:04:05"), u)
			}
		}
		if dur > 0 && time.Now().After(deadline) {
			break
		}
		select {
		case <-c.Done():
			return c.Emit(res, nil)
		case <-t.C:
		}
	}
	return c.Emit(res, nil)
}

func renderSummary(c *cli.Ctx, r TelemetryResult) {
	u := c.UI
	u.Header(fmt.Sprintf("Summary (%d samples)", len(r.Samples)))
	var rows [][]string
	for _, s := range r.Summary {
		rows = append(rows, []string{s.Metric, strconv.Itoa(s.N), f1(s.Min), f1(s.Median), f1(s.P95), f1(s.Max), f1(s.Mean)})
	}
	u.Table([]string{"METRIC", "N", "MIN", "MEDIAN", "P95", "MAX", "MEAN"}, rows)
	if len(r.PStates) > 0 {
		var ps []string
		for _, p := range r.PStates {
			ps = append(ps, fmt.Sprintf("%s %.0f%%", p.Name, p.Pct))
		}
		u.KV([][2]string{{"P-states", strings.Join(ps, ", ")}})
	}
	if len(r.Reasons) > 0 {
		var rs []string
		for _, p := range r.Reasons {
			rs = append(rs, fmt.Sprintf("%s %.0f%%", p.Name, p.Pct))
		}
		u.KV([][2]string{{"Clock limiters", strings.Join(rs, ", ")}})
	}
	for _, n := range r.Notes {
		u.Info("%s", n)
	}
}

func f1(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) }

func runVF(c *cli.Ctx, args []string) error {
	iv, dur, err := parseSampling(c, "gpu vf", "Samples the operating point while you play or run a load. Export with --out file.csv.", 60*time.Second, args)
	if err != nil {
		return err
	}
	smi, err := NewSMI(c)
	if err != nil {
		return err
	}
	sp := c.UI.Spin(fmt.Sprintf("sampling GPU operating point for %s — put the GPU under load (CS2, benchmark)", dur))
	ss, err := Sampler(c, smi, iv, dur, nil)
	sp.Stop()
	if err != nil {
		return err
	}
	res := TelemetryResult{Source: "nvidia-smi", Samples: ss, Notes: []string{
		"Core voltage is NOT readable through any documented NVIDIA interface on GeForce (nvidia-smi/NVML have no voltage query); tools like MSI Afterburner use undocumented NVAPI calls, which this tool does not use.",
		"The V/F curve itself is therefore not shown — only the measured clock/power/temperature operating points.",
	}}
	res.Summary, res.PStates, res.Reasons = Summarize(ss)
	return c.Emit(res, func() {
		renderSummary(c, res)
		if s, ok := loadedClock(ss); ok {
			c.UI.Info("sustained clock under load (median of P0 samples with ≥25%% utilisation): %.0f MHz", s)
		} else {
			c.UI.Warn("no loaded samples (P0 with ≥25%% utilisation) — the summary reflects idle/desktop behaviour")
		}
	})
}

// loadedClock returns the median graphics clock of samples with
// loaded samples (see Loaded; needs at least 5 such samples).
func loadedClock(ss []Sample) (float64, bool) {
	var v []float64
	for _, s := range ss {
		if Loaded(s) && !math.IsNaN(s.ClockMHz) {
			v = append(v, s.ClockMHz)
		}
	}
	if len(v) < 5 {
		return 0, false
	}
	sort.Float64s(v)
	return pctile(v, 0.5), true
}

// Loaded reports whether a sample reflects real rendering work. CS2 at low
// resolution is usually CPU-bound with only ~40-70% GPU utilisation, so a
// sample counts as loaded when the GPU is in P0 with ≥25% utilisation
// (or ≥60% when the P-state is unknown).
func Loaded(s Sample) bool {
	if math.IsNaN(s.Util) {
		return false
	}
	if s.PState == "P0" {
		return s.Util >= 25
	}
	return s.PState == "" && s.Util >= 60
}
