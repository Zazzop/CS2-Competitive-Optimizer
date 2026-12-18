package gpu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/hw"
	"github.com/Zazzop/cs2opt/internal/journal"
)

// KindNVClocks is the journal kind for nvidia-smi clock lock + power limit.
const KindNVClocks = "nvidia-clocks"

func init() {
	journal.Register(KindNVClocks, nvClocksHandler{})
}

// ClockState is the before-state of an efficiency profile.
type ClockState struct {
	Bus           string  `json:"bus"`
	PrevLimitW    float64 `json:"prevLimitW"`
	DefaultLimitW float64 `json:"defaultLimitW"`
}

var busRe = regexp.MustCompile(`^[0-9A-Fa-f]{4,8}:[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}\.[0-9A-Fa-f]$`)

type nvClocksHandler struct{}

func (nvClocksHandler) Validate(e *journal.Entry) error {
	var b ClockState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if !busRe.MatchString(b.Bus) {
		return fmt.Errorf("invalid GPU bus id %q", b.Bus)
	}
	if !(b.PrevLimitW > 0 && b.PrevLimitW <= 2000) {
		return fmt.Errorf("implausible power limit %.1f W", b.PrevLimitW)
	}
	return nil
}

// Revert resets locked clocks and restores the previous power limit. Both
// commands are idempotent.
func (nvClocksHandler) Revert(ctx context.Context, env journal.Env, e *journal.Entry) error {
	var b ClockState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	var errs []error
	if out, err := env.Run.Run(ctx, SMIExe, "-i", b.Bus, "-rgc"); err != nil {
		errs = append(errs, fmt.Errorf("reset clocks: %w (%s)", err, strings.TrimSpace(string(out))))
	}
	if out, err := env.Run.Run(ctx, SMIExe, "-i", b.Bus, "-pl", strconv.FormatFloat(b.PrevLimitW, 'f', 2, 64)); err != nil {
		errs = append(errs, fmt.Errorf("restore power limit: %w (%s)", err, strings.TrimSpace(string(out))))
	}
	return errors.Join(errs...)
}

// Profile is a clock-cap + power-limit efficiency profile.
type Profile struct {
	Name       string   `json:"name"`
	Reset      bool     `json:"reset"` // stock behaviour
	LockMinMHz int      `json:"lockMinMhz,omitempty"`
	LockMaxMHz int      `json:"lockMaxMhz,omitempty"`
	PowerW     float64  `json:"powerW"`
	ClockPct   float64  `json:"clockPctOfSustained,omitempty"`
	PowerPct   float64  `json:"powerPctOfDefault"`
	Expect     string   `json:"expect"`
	Commands   []string `json:"commands"`
}

// ProfileNames lists valid --profile values.
var ProfileNames = []string{"conservative", "balanced", "performance"}

// BuildProfiles derives the profiles from measured values. sustained is the
// median loaded clock, cmin the lowest supported clock, supported the
// supported graphics clocks (may be nil).
func BuildProfiles(bus string, sustained float64, supported []int, def, minL, maxL float64) []Profile {
	cmin := 210
	if len(supported) > 0 {
		cmin = supported[0]
	}
	clampP := func(w float64) float64 {
		if !math.IsNaN(minL) && w < minL {
			w = minL
		}
		if !math.IsNaN(maxL) && w > maxL {
			w = maxL
		}
		return math.Round(w)
	}
	snap := func(mhz float64) int {
		v := int(math.Round(mhz))
		best := 0
		for _, s := range supported {
			if s <= v && s > best {
				best = s
			}
		}
		if best > 0 {
			return best
		}
		return v
	}
	mk := func(name string, cpct, ppct float64, expect string) Profile {
		p := Profile{Name: name, ClockPct: cpct * 100, PowerPct: ppct * 100, Expect: expect,
			LockMinMHz: cmin, LockMaxMHz: snap(sustained * cpct), PowerW: clampP(def * ppct)}
		p.Commands = []string{
			fmt.Sprintf("nvidia-smi -i %s -lgc %d,%d", bus, p.LockMinMHz, p.LockMaxMHz),
			fmt.Sprintf("nvidia-smi -i %s -pl %.0f", bus, p.PowerW),
		}
		return p
	}
	perf := Profile{Name: "performance", Reset: true, PowerW: clampP(def), PowerPct: 100,
		Expect:   "factory behaviour (stock boost, default power limit)",
		Commands: []string{fmt.Sprintf("nvidia-smi -i %s -rgc", bus), fmt.Sprintf("nvidia-smi -i %s -pl %.0f", bus, clampP(def))}}
	return []Profile{
		mk("conservative", 0.90, 0.80, "estimate (UNVERIFIED, measure it): ~3-6% lower FPS when GPU-bound, ~0 when CPU-bound; power -20-30%"),
		mk("balanced", 0.97, 0.90, "estimate (UNVERIFIED, measure it): <1-2% lower FPS when GPU-bound, ~0 when CPU-bound; power ~-10%"),
		perf,
	}
}

// UndervoltPlan is the --recommend result.
type UndervoltPlan struct {
	GPU          string    `json:"gpu"`
	Bus          string    `json:"bus"`
	SustainedMHz float64   `json:"sustainedMhz"`
	Source       string    `json:"sustainedSource"`
	MaxClockMHz  float64   `json:"maxClockMhz"`
	DefaultW     float64   `json:"defaultLimitW"`
	CurrentW     float64   `json:"currentLimitW"`
	MinW         float64   `json:"minLimitW"`
	MaxW         float64   `json:"maxLimitW"`
	Profiles     []Profile `json:"profiles"`
	Notes        []string  `json:"notes"`
}

func undervoltCommand() *cli.Command {
	return &cli.Command{Path: "gpu undervolt", Mutates: true,
		Summary: "Efficiency profiles (clock cap + power limit via nvidia-smi), stability monitor, Afterburner guide",
		Usage: "Modes: --recommend | --apply --profile conservative|balanced|performance | --test --duration 30m | --guide\n" +
			"A real V/F-curve undervolt needs undocumented NVAPI (MSI Afterburner); this tool only uses documented nvidia-smi\n" +
			"clock locks and power limits, which approximate it. Changes reset on reboot/driver reload.",
		Run: runUndervolt}
}

func runUndervolt(c *cli.Ctx, args []string) error {
	fs := c.Flags("gpu undervolt", "")
	recommend := fs.Bool("recommend", false, "measure and show the profiles")
	profile := fs.String("profile", "", "profile to apply: conservative, balanced, performance (needs global --apply)")
	test := fs.Bool("test", false, "monitor temperatures, limiters, clock drops and driver errors")
	guide := fs.Bool("guide", false, "print the MSI Afterburner Ctrl+F curve workflow")
	sample := fs.Duration("sample", 20*time.Second, "how long to measure the sustained clock (GPU must be under load)")
	sustained := fs.Int("sustained", 0, "override the measured sustained clock (MHz)")
	dur := fs.Duration("duration", 30*time.Minute, "--test duration")
	iv := fs.Duration("interval", time.Second, "--test sampling interval")
	gpuIdx := fs.Int("gpu", 0, "nvidia-smi GPU index")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	switch {
	case *guide:
		return c.Emit(map[string]any{"guide": AfterburnerGuide}, func() { c.UI.Println(AfterburnerGuide) })
	case *test:
		return runStabilityTest(c, *gpuIdx, *dur, *iv)
	case *profile != "":
		return applyProfile(c, *gpuIdx, *profile, *sample, *sustained)
	case *recommend:
		plan, err := recommendProfiles(c, *gpuIdx, *sample, *sustained)
		if err != nil {
			return err
		}
		return c.Emit(plan, func() { renderPlan(c, plan) })
	}
	return fmt.Errorf("%w: choose --recommend, --profile NAME, --test or --guide", cli.ErrUsage)
}

func pickGPU(ss []Sample, idx int) (Sample, error) {
	for _, s := range ss {
		if s.Index == idx {
			return s, nil
		}
	}
	return Sample{}, fmt.Errorf("%w: no NVIDIA GPU with index %d", cli.ErrUsage, idx)
}

func recommendProfiles(c *cli.Ctx, idx int, sample time.Duration, override int) (UndervoltPlan, error) {
	smi, err := NewSMI(c)
	if err != nil {
		return UndervoltPlan{}, err
	}
	var ss []Sample
	if override > 0 {
		ss, err = smi.Samples()
	} else {
		sp := c.UI.Spin(fmt.Sprintf("measuring sustained GPU clock for %s — keep CS2 or a GPU load running", sample))
		ss, err = Sampler(c, smi, 500*time.Millisecond, sample, nil)
		sp.Stop()
	}
	if err != nil {
		return UndervoltPlan{}, err
	}
	var mine []Sample
	for _, s := range ss {
		if s.Index == idx {
			mine = append(mine, s)
		}
	}
	g, err := pickGPU(ss, idx)
	if err != nil {
		return UndervoltPlan{}, err
	}
	p := UndervoltPlan{GPU: g.Name, Bus: g.Bus, MaxClockMHz: g.MaxClockMHz, DefaultW: g.DefLimitW, CurrentW: g.LimitW, MinW: g.MinLimitW, MaxW: g.MaxLimitW}
	switch {
	case override > 0:
		p.SustainedMHz, p.Source = float64(override), "user override (--sustained)"
	default:
		s, ok := loadedClock(mine)
		if !ok {
			return p, errors.New("no GPU load detected (need ≥5 samples in P0 with ≥25% utilisation). Start CS2 or a GPU benchmark, then re-run, or pass --sustained MHZ from 'cs2opt gpu vf'")
		}
		p.SustainedMHz, p.Source = s, fmt.Sprintf("measured: median clock of loaded samples over %s", sample)
	}
	if math.IsNaN(p.DefaultW) {
		return p, errors.New("this GPU does not report a default power limit — power-limit profiles are not supported (typical for laptops)")
	}
	supported, _ := smi.SupportedGraphicsClocks(g.Bus)
	p.Profiles = BuildProfiles(g.Bus, p.SustainedMHz, supported, p.DefaultW, p.MinW, p.MaxW)
	p.Notes = []string{
		"Clock cap + power limit is a *partial* undervolt: capping the clock keeps the GPU off the highest-voltage V/F bins. Savings vs a true curve undervolt are not measured here.",
		"Only worth it when CS2 is CPU-bound (see 'cs2opt benchmark run': GPU busy well below frame time) — then FPS cost is ~0.",
		"Settings reset on reboot, driver update or driver reset (TDR). Revert any time: cs2opt rollback, or --profile performance.",
	}
	if strings.Contains(strings.ToUpper(g.Name), "RTX 3070") {
		p.Notes = append(p.Notes, "RTX 3070 reference (community, anecdotal — verify per card): true curve undervolt starts ~1905 MHz @ 900 mV; one report: 1935 MHz @ 900 mV took power 240→180 W. See --guide.")
	}
	return p, nil
}

func renderPlan(c *cli.Ctx, p UndervoltPlan) {
	u := c.UI
	u.Header("GPU efficiency profiles — " + p.GPU)
	u.KV([][2]string{
		{"Sustained clock", fmt.Sprintf("%.0f MHz (%s)", p.SustainedMHz, p.Source)},
		{"Top of V/F table", fmtF(p.MaxClockMHz, 0, " MHz") + " (clocks.max.gr — not the sustained boost)"},
		{"Power limit", fmt.Sprintf("current %s, default %s, allowed %s–%s", fmtF(p.CurrentW, 0, " W"), fmtF(p.DefaultW, 0, " W"), fmtF(p.MinW, 0, " W"), fmtF(p.MaxW, 0, " W"))},
	})
	var rows [][]string
	for _, pr := range p.Profiles {
		lock := "reset (-rgc)"
		if !pr.Reset {
			lock = fmt.Sprintf("%d–%d MHz (%.0f%% of sustained)", pr.LockMinMHz, pr.LockMaxMHz, pr.ClockPct)
		}
		rows = append(rows, []string{pr.Name, lock, fmt.Sprintf("%.0f W (%.0f%%)", pr.PowerW, pr.PowerPct), pr.Expect})
	}
	u.Table([]string{"PROFILE", "CLOCK LOCK", "POWER LIMIT", "EXPECTED"}, rows)
	for _, n := range p.Notes {
		u.Info("%s", n)
	}
	u.Info("apply: cs2opt gpu undervolt --profile balanced --apply   ·   watch: cs2opt gpu undervolt --test --duration 30m")
}

// runSMI runs a write command and turns "not supported"/permission
// messages into errors even when the exit code is 0.
func runSMI(c context.Context, r core.Runner, args ...string) error {
	out, err := r.Run(c, SMIExe, args...)
	low := strings.ToLower(string(out))
	if err != nil {
		return fmt.Errorf("nvidia-smi %s: %w", strings.Join(args, " "), err)
	}
	for _, bad := range []string{"not supported", "insufficient permissions", "failed", "invalid"} {
		if strings.Contains(low, bad) {
			return fmt.Errorf("nvidia-smi %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func applyProfile(c *cli.Ctx, idx int, name string, sample time.Duration, override int) error {
	valid := false
	for _, n := range ProfileNames {
		if strings.EqualFold(n, name) {
			valid, name = true, n
		}
	}
	if !valid {
		return fmt.Errorf("%w: --profile must be one of %s", cli.ErrUsage, strings.Join(ProfileNames, ", "))
	}
	in, err := hw.Detect(c)
	if err != nil {
		return err
	}
	if in.Laptop {
		return errors.New("laptop GPU: power limits are managed by the OEM/Dynamic Boost and nvidia-smi writes are usually unsupported — not applying. Use the laptop vendor's performance mode instead")
	}
	plan, err := recommendProfiles(c, idx, sample, override)
	if err != nil {
		return err
	}
	var pr Profile
	for _, p := range plan.Profiles {
		if p.Name == name {
			pr = p
		}
	}
	if math.IsNaN(plan.CurrentW) {
		return errors.New("current power limit is not readable; refusing to change it")
	}
	cp := cli.Plan{Title: "GPU efficiency profile: " + name + " (" + plan.GPU + ")",
		Warning: "Resets on reboot/driver reload. Undo: cs2opt rollback <session> --apply or --profile performance. Watch stability with --test."}
	if pr.Reset {
		cp.Changes = []cli.Change{
			{Target: "GPU clock lock", From: "unknown (not queryable)", To: "reset (-rgc)"},
		}
		if math.Abs(plan.CurrentW-pr.PowerW) >= 1 {
			cp.Changes = append(cp.Changes, cli.Change{Target: "GPU power limit", From: fmtF(plan.CurrentW, 0, " W"), To: fmtF(pr.PowerW, 0, " W"), Note: "default"})
		}
	} else {
		cp.Changes = []cli.Change{
			{Target: "GPU clock lock", From: "stock boost", To: fmt.Sprintf("%d–%d MHz", pr.LockMinMHz, pr.LockMaxMHz), Note: fmt.Sprintf("%.0f%% of sustained %.0f MHz", pr.ClockPct, plan.SustainedMHz)},
			{Target: "GPU power limit", From: fmtF(plan.CurrentW, 0, " W"), To: fmtF(pr.PowerW, 0, " W"), Note: fmt.Sprintf("%.0f%% of default", pr.PowerPct)},
		}
	}
	ss, err := c.Gate(cp)
	if err != nil || ss == nil {
		return err
	}
	before := ClockState{Bus: plan.Bus, PrevLimitW: plan.CurrentW, DefaultLimitW: plan.DefaultW}
	err = ss.Do(c, KindNVClocks, "nvidia-smi "+plan.Bus, before, pr, func() error {
		if pr.Reset {
			if err := runSMI(c, c.Run, "-i", plan.Bus, "-rgc"); err != nil {
				return err
			}
		} else if err := runSMI(c, c.Run, "-i", plan.Bus, "-lgc", fmt.Sprintf("%d,%d", pr.LockMinMHz, pr.LockMaxMHz)); err != nil {
			return err
		}
		if err := runSMI(c, c.Run, "-i", plan.Bus, "-pl", strconv.FormatFloat(pr.PowerW, 'f', 2, 64)); err != nil {
			return err
		}
		return verifyLimit(c, idx, pr.PowerW)
	})
	if err != nil {
		return err
	}
	c.UI.OK("profile %s applied. It resets on reboot. Next: cs2opt benchmark run (compare) and cs2opt gpu undervolt --test", name)
	return nil
}

func verifyLimit(c *cli.Ctx, idx int, want float64) error {
	smi, err := NewSMI(c)
	if err != nil {
		return err
	}
	ss, err := smi.Samples()
	if err != nil {
		return err
	}
	g, err := pickGPU(ss, idx)
	if err != nil {
		return err
	}
	if math.IsNaN(g.LimitW) || math.Abs(g.LimitW-want) > 1.5 {
		return fmt.Errorf("verification failed: enforced power limit is %s, expected %.0f W", fmtF(g.LimitW, 1, " W"), want)
	}
	return nil
}

// StabilityReport is the --test result. It never certifies stability.
type StabilityReport struct {
	GPU          string        `json:"gpu"`
	Duration     string        `json:"duration"`
	Samples      int           `json:"samples"`
	LoadedPct    float64       `json:"loadedSamplesPct"`
	MaxTempC     float64       `json:"maxTempC"`
	MedianClock  float64       `json:"medianLoadedClockMhz"`
	ClockDrops   int           `json:"clockDrops"`
	Limiters     []Share       `json:"limiters"`
	DriverEvents []DriverEvent `json:"driverEvents"`
	Verdict      string        `json:"verdict"`
}

// DriverEvent is a System-log event from the display driver (id + time only;
// messages are localized and not parsed).
type DriverEvent struct {
	Provider string `json:"provider"`
	ID       int    `json:"id"`
	Time     string `json:"time"`
}

// AnalyzeStability is the pure evaluation of a monitoring run.
func AnalyzeStability(ss []Sample, events []DriverEvent) StabilityReport {
	r := StabilityReport{Samples: len(ss), MaxTempC: math.NaN()}
	med, _ := loadedClock(ss)
	r.MedianClock = med
	loaded := 0
	for _, s := range ss {
		if !math.IsNaN(s.TempC) && (math.IsNaN(r.MaxTempC) || s.TempC > r.MaxTempC) {
			r.MaxTempC = s.TempC
		}
		if Loaded(s) {
			loaded++
			if med > 0 && !math.IsNaN(s.ClockMHz) && s.ClockMHz < 0.85*med {
				r.ClockDrops++
			}
		}
	}
	if len(ss) > 0 {
		r.LoadedPct = 100 * float64(loaded) / float64(len(ss))
	}
	_, _, r.Limiters = Summarize(ss)
	r.DriverEvents = events
	var issues []string
	if len(events) > 0 {
		issues = append(issues, fmt.Sprintf("%d display-driver event(s) in the System log (TDR/Xid) — treat the profile as UNSTABLE, revert or relax it", len(events)))
	}
	for _, l := range r.Limiters {
		if (l.Name == "hw_slowdown" || l.Name == "hw_thermal_slowdown" || l.Name == "sw_thermal_slowdown") && l.Pct > 0 {
			issues = append(issues, fmt.Sprintf("thermal/hardware slowdown active in %.0f%% of samples", l.Pct))
		}
	}
	if r.ClockDrops > 0 {
		issues = append(issues, fmt.Sprintf("%d loaded sample(s) more than 15%% below the median clock", r.ClockDrops))
	}
	if r.LoadedPct < 50 {
		issues = append(issues, fmt.Sprintf("GPU was loaded in only %.0f%% of samples — this run says little about stability under load", r.LoadedPct))
	}
	if len(issues) == 0 {
		r.Verdict = "no problems observed during this run. This is NOT proof of stability — keep playing and re-check Event Viewer; revert at the first crash."
	} else {
		r.Verdict = strings.Join(issues, "; ")
	}
	return r
}

// eventScript lists nvlddmkm and Display(4101) System events since a time.
const eventScript = `$s=[datetime]::Parse('%s',[Globalization.CultureInfo]::InvariantCulture);` +
	`@(Get-WinEvent -FilterHashtable @{LogName='System';ProviderName='nvlddmkm';StartTime=$s} -ErrorAction SilentlyContinue) + ` +
	`@(Get-WinEvent -FilterHashtable @{LogName='System';ProviderName='Display';Id=4101;StartTime=$s} -ErrorAction SilentlyContinue) | ` +
	`ForEach-Object { [pscustomobject]@{Provider=$_.ProviderName;ID=$_.Id;Time=$_.TimeCreated.ToString('o')} }`

func driverEvents(c *cli.Ctx, since time.Time) ([]DriverEvent, error) {
	var ev []DriverEvent
	err := core.PowerShellJSON(c, c.Run, fmt.Sprintf(eventScript, since.Format("2006-01-02T15:04:05")), &ev)
	return ev, err
}

func runStabilityTest(c *cli.Ctx, idx int, dur, iv time.Duration) error {
	smi, err := NewSMI(c)
	if err != nil {
		return err
	}
	start := time.Now()
	c.UI.Info("monitoring GPU %d for %s — play CS2 or run a GPU stress test now. Ctrl+C ends early.", idx, dur)
	var mine []Sample
	_, err = Sampler(c, smi, iv, dur, func(row []Sample) {
		for _, s := range row {
			if s.Index != idx {
				continue
			}
			mine = append(mine, s)
			if !c.Opts.JSON && len(mine)%30 == 1 {
				c.UI.Printf("%s  %s  %s  %s  %s\n", s.Time.Format("15:04:05"), fmtF(s.TempC, 0, "°C"), fmtF(s.ClockMHz, 0, " MHz"),
					fmtF(s.PowerW, 0, " W"), strings.Join(s.ActiveReasons(), ","))
			}
		}
	})
	if err != nil {
		return err
	}
	ev, everr := driverEvents(c, start)
	rep := AnalyzeStability(mine, ev)
	rep.Duration = time.Since(start).Round(time.Second).String()
	if len(mine) > 0 {
		rep.GPU = mine[0].Name
	}
	return c.Emit(rep, func() {
		u := c.UI
		u.Header("GPU stability monitor (not a certification)")
		u.KV([][2]string{
			{"GPU", rep.GPU}, {"Duration", rep.Duration}, {"Samples", strconv.Itoa(rep.Samples)},
			{"Loaded samples", fmt.Sprintf("%.0f%%", rep.LoadedPct)}, {"Max temperature", fmtF(rep.MaxTempC, 0, " °C")},
			{"Median loaded clock", fmtF(rep.MedianClock, 0, " MHz")}, {"Clock drops", strconv.Itoa(rep.ClockDrops)},
			{"Driver events", strconv.Itoa(len(rep.DriverEvents))},
		})
		if everr != nil {
			u.Warn("could not read the System event log: %v", everr)
		}
		u.Info("%s", rep.Verdict)
	})
}

// AfterburnerGuide is the manual V/F-curve workflow (documented as user
// instructions; cs2opt never automates Afterburner).
const AfterburnerGuide = `MSI Afterburner curve undervolt — manual, guided workflow
(cs2opt never automates Afterburner or writes its profiles; a true V/F-curve
offset needs undocumented NVAPI calls that this tool deliberately avoids.)

 1. Install MSI Afterburner from msi.com. Reset to defaults.
 2. Measure stock: run 'cs2opt gpu vf --duration 2m' while the GPU is loaded and
    note the sustained clock and power.
 3. Open the curve editor with Ctrl+F.
 4. Lower the whole curve (core clock offset, e.g. -150 to -250 MHz), then drag
    the point at your target voltage up to your target clock.
 5. Shift+drag to select every point to the RIGHT of the target voltage and
    lower them below the target, so the curve is flat from there. Apply (✓).
 6. Starting points (anecdotal, every card differs):
      RTX 3070: 1905 MHz @ 900 mV (safe start), typical 1935 MHz @ 900 mV,
                aggressive 1800–1860 MHz @ 800–850 mV (often unstable at 850 mV).
      Other cards: your stock sustained clock at ~50–75 mV below the stock
                voltage seen at that clock.
 7. Stability test: 30 min of Unigine Superposition / 3DMark stress test
    (≥97% frame stability) / OCCT 3D, then 2 h of real CS2. Monitor with
    'cs2opt gpu undervolt --test --duration 30m'. Check Event Viewer ›
    System for 'nvlddmkm' / Display event 4101 (driver reset).
 8. On any crash, artefact or driver reset: +12–25 mV or −15 MHz and retest.
 9. Only then enable "Apply overclocking at system startup".
10. Revert: Ctrl+F › Reset (or the reset button). Passing a test is never
    proof of stability.`
