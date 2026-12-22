package bench

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
)

const (
	// minRuns is the smallest number of runs per side that gets a verdict.
	minRuns = 3
	// goodRuns is what the output asks for.
	goodRuns = 5
	// minInputSamples per run before the input latency median is judged.
	minInputSamples = 200
)

// Verdicts of a Delta and of a whole Comparison.
const (
	verdictBetter  = "better"
	verdictWorse   = "worse"
	verdictMixed   = "mixed" // comparison only
	verdictUnclear = "unclear"
	verdictTooFew  = "too-few-runs"
	verdictInfo    = "info" // shown, never judged
)

// Delta is one compared metric. A and B are the typical run of each side
// (geometric mean). The percentages are nil when they cannot be computed.
type Delta struct {
	Metric           string   `json:"metric"`
	A                float64  `json:"a"`
	B                float64  `json:"b"`
	DeltaPct         *float64 `json:"deltaPct"`
	LowPct           *float64 `json:"lowPct"`
	HighPct          *float64 `json:"highPct"`
	MinDetectablePct *float64 `json:"minDetectablePct"`
	Verdict          string   `json:"verdict"`
	HigherWin        bool     `json:"higherIsBetter"`
}

// Comparison is the result of benchmark compare.
type Comparison struct {
	A       string   `json:"a"`
	B       string   `json:"b"`
	RunsA   []string `json:"runsA"`
	RunsB   []string `json:"runsB"`
	Deltas  []Delta  `json:"deltas"`
	Verdict string   `json:"verdict"`
	Summary string   `json:"summary"`
	Notes   []string `json:"notes,omitempty"`
}

func (c Comparison) CSV() ([]string, [][]string) {
	num := func(p *float64) string {
		if p == nil {
			return ""
		}
		return strconvF(*p, 2)
	}
	var rows [][]string
	for _, d := range c.Deltas {
		rows = append(rows, []string{d.Metric, strconvF(d.A, 2), strconvF(d.B, 2), num(d.DeltaPct), num(d.LowPct), num(d.HighPct), num(d.MinDetectablePct),
			fmt.Sprint(len(c.RunsA)), fmt.Sprint(len(c.RunsB)), d.Verdict})
	}
	return []string{"metric", "a", "b", "delta_pct", "low_pct", "high_pct", "min_detectable_pct", "runs_a", "runs_b", "verdict"}, rows
}

// resolveRuns turns what the user typed into runs: one run id, the group id
// that 'benchmark run --runs N' printed, or a label (every run with it).
func resolveRuns(c *cli.Ctx, ref string) ([]*Summary, error) {
	if idRe.MatchString(ref) {
		if s, err := LoadSummary(c, ref); err == nil {
			return []*Summary{s}, nil
		}
	}
	all, err := ListSummaries(c)
	if err != nil {
		return nil, err
	}
	var byGroup, byLabel []*Summary
	labels := map[string]bool{}
	for _, s := range all {
		if s.Group != "" && s.Group == ref {
			byGroup = append(byGroup, s)
		}
		if s.Label != "" {
			labels[s.Label] = true
			if strings.EqualFold(s.Label, ref) {
				byLabel = append(byLabel, s)
			}
		}
	}
	runs := byGroup
	if len(runs) == 0 {
		runs = byLabel
	}
	if len(runs) == 0 {
		msg := fmt.Sprintf("no benchmark run has the id or label %q", ref)
		if len(labels) > 0 {
			l := keys(labels)
			slices.Sort(l)
			msg += "; labels in use: " + strings.Join(l, ", ")
		}
		return nil, errors.New(msg + " (see 'cs2opt benchmark list')")
	}
	slices.Reverse(runs) // oldest first
	return runs, nil
}

type comparedMetric struct {
	name   string
	higher bool
	judged bool
	get    func(Metrics) float64
}

// comparedMetrics: only average FPS, P1 and the input latency are judged. P0.1
// and spikes rest on a handful of frames per run and swing too much.
var comparedMetrics = []comparedMetric{
	{"avg_fps", true, true, func(x Metrics) float64 { return x.AvgFPS }},
	{"p1_fps", true, true, func(x Metrics) float64 { return x.P1FPS }},
	{"input_latency_ms", false, true, func(x Metrics) float64 { return x.InputLatency }},
	{"p0.1_fps", true, false, func(x Metrics) float64 { return x.P01FPS }},
	{"low1_avg_fps", true, false, func(x Metrics) float64 { return x.Low1AvgFPS }},
	{"frametime_std_ms", false, false, func(x Metrics) float64 { return x.FrameTimeStd }},
	{"spikes_per_min", false, false, func(x Metrics) float64 { return x.SpikesPerMin }},
}

func metricValues(ss []*Summary, get func(Metrics) float64) []float64 {
	out := make([]float64, len(ss))
	for i, s := range ss {
		if out[i] = get(s.Metrics); math.IsNaN(out[i]) || math.IsInf(out[i], 0) {
			out[i] = 0 // stored as null: not measured
		}
	}
	return out
}

func inputSamples(ss []*Summary) (fewest, total int) {
	fewest = math.MaxInt
	for _, s := range ss {
		fewest, total = min(fewest, s.Metrics.InputSamples), total+s.Metrics.InputSamples
	}
	return fewest, total
}

// Compare judges B against A. Each run is one sample; see Welch.
func Compare(nameA string, a []*Summary, nameB string, b []*Summary) Comparison {
	cmp := Comparison{A: nameA, B: nameB}
	for _, s := range a {
		cmp.RunsA = append(cmp.RunsA, s.ID)
	}
	for _, s := range b {
		cmp.RunsB = append(cmp.RunsB, s.ID)
	}
	enough := len(a) >= minRuns && len(b) >= minRuns
	for _, x := range comparedMetrics {
		judged := x.judged
		if x.name == "input_latency_ms" {
			fa, ta := inputSamples(a)
			fb, tb := inputSamples(b)
			if ta == 0 || tb == 0 {
				continue
			}
			judged = min(fa, fb) >= minInputSamples
		}
		va, vb := metricValues(a, x.get), metricValues(b, x.get)
		d := Delta{Metric: x.name, A: geoMean(va), B: geoMean(vb), HigherWin: x.higher, Verdict: verdictInfo}
		if d.A > 0 {
			p := 100 * (d.B - d.A) / d.A
			d.DeltaPct = &p
		}
		if judged {
			d.Verdict = verdictTooFew
			if iv, ok := Welch(va, vb); ok && enough {
				d.DeltaPct, d.LowPct, d.HighPct, d.MinDetectablePct = &iv.DeltaPct, &iv.LowPct, &iv.HighPct, &iv.MinDetectablePct
				switch {
				case iv.LowPct > 0 && x.higher, iv.HighPct < 0 && !x.higher:
					d.Verdict = verdictBetter
				case iv.HighPct < 0, iv.LowPct > 0:
					d.Verdict = verdictWorse
				default:
					d.Verdict = verdictUnclear
				}
			}
		}
		cmp.Deltas = append(cmp.Deltas, d)
	}
	cmp.Verdict, cmp.Summary = overall(cmp.Deltas[0], cmp.Deltas[1], len(a), len(b))
	cmp.Notes = comparisonNotes(cmp, a, b)
	return cmp
}

func signed(p *float64) string {
	if math.Abs(*p) < 0.05 {
		return "0.0%"
	}
	return fmt.Sprintf("%+.1f%%", *p)
}

func rangeText(d Delta) string {
	return fmt.Sprintf("%s (95%% range %s to %s)", signed(d.DeltaPct), signed(d.LowPct), signed(d.HighPct))
}

// overall is the plain answer, from average FPS and P1 only.
func overall(avg, p1 Delta, na, nb int) (verdict, text string) {
	if avg.Verdict == verdictTooFew || p1.Verdict == verdictTooFew {
		return verdictTooFew, fmt.Sprintf("Too few runs to judge: %d against %d. Take at least %d per side, better %d: cs2opt benchmark run --runs %d --label NAME", na, nb, minRuns, goodRuns, goodRuns)
	}
	parts := map[string][]string{}
	for _, m := range []struct {
		name string
		d    Delta
	}{{"average FPS", avg}, {"P1 (1% low) FPS", p1}} {
		parts[m.d.Verdict] = append(parts[m.d.Verdict], m.name+" "+rangeText(m.d))
	}
	open := ""
	if l := parts[verdictUnclear]; len(l) == 1 {
		open = " Not proven: " + l[0] + "."
	}
	better, worse := strings.Join(parts[verdictBetter], ", "), strings.Join(parts[verdictWorse], ", ")
	switch {
	case better != "" && worse != "":
		return verdictMixed, "Mixed: better in " + better + "; worse in " + worse + "."
	case better != "":
		return verdictBetter, "B is better: " + better + "." + open
	case worse != "":
		return verdictWorse, "B is worse: " + worse + "." + open
	}
	return verdictUnclear, fmt.Sprintf("No difference proven. With this spread between runs, only changes of about %.1f%% in average FPS and %.1f%% in P1 would show up reliably. A smaller change may exist; more runs would find it.",
		*avg.MinDetectablePct, *p1.MinDetectablePct)
}

func anyRun(a, b []*Summary, is func(*Summary) bool) bool {
	return slices.ContainsFunc(a, is) || slices.ContainsFunc(b, is)
}

func topMode(s *Summary) string {
	if len(s.Metrics.PresentModes) == 0 {
		return ""
	}
	return s.Metrics.PresentModes[0].Name
}

func comparisonNotes(cmp Comparison, a, b []*Summary) []string {
	var n []string
	differs := func(get func(*Summary) string) bool {
		first := ""
		return anyRun(a, b, func(s *Summary) bool {
			v := get(s)
			if first == "" {
				first = v
			}
			return v != "" && v != first
		})
	}
	if differs(func(s *Summary) string { return strings.ToLower(s.Process) }) {
		n = append(n, "Different programs were captured: this comparison means nothing.")
	}
	if anyRun(a, b, func(s *Summary) bool { return s.Metrics.Capped }) {
		n = append(n, "At least one run hit a frame cap (fps_max, V-Sync, G-SYNC or a driver limit). A cap hides any gain in average FPS: for the test, set fps_max 0 in the main menu and turn V-Sync off yourself.")
	}
	for _, side := range [][]*Summary{a, b} {
		if len(side) > 1 && !slices.ContainsFunc(side, func(s *Summary) bool {
			return s.Metrics.AvgFPS != side[0].Metrics.AvgFPS || s.Metrics.Frames != side[0].Metrics.Frames
		}) {
			n = append(n, "All runs of one side are exactly alike. Real runs never are: was one file imported several times? Then the range is meaningless.")
			break
		}
	}
	if env := envDifferences(a, b); len(env) > 0 {
		n = append(n, "Not the same on both sides: "+strings.Join(env, "; ")+". Fine if that is what you tested, otherwise the result may come from it.")
	}
	n = append(n, bootNotes(cmp, a, b)...)
	if anyRun(a, b, func(s *Summary) bool { return s.Env != nil && s.Env.UptimeMin < 5 }) {
		n = append(n, "At least one run started less than 5 minutes after Windows: background work at sign-in can lower it.")
	}
	if differs(topMode) {
		n = append(n, "The present mode is not the same in all runs (fullscreen, borderless or an overlay): see 'cs2opt benchmark show'.")
	}
	if differs(func(s *Summary) string { return s.Columns["ft"] }) {
		n = append(n, "The captures use different frame time columns (another PresentMon version or mode).")
	}
	shortest, longest := math.Inf(1), 0.0
	for _, s := range append(slices.Clone(a), b...) {
		shortest, longest = min(shortest, s.Metrics.DurationS), max(longest, s.Metrics.DurationS)
	}
	if longest-shortest > 0.25*longest {
		n = append(n, "Capture durations differ by more than 25%.")
	}
	return n
}

// bootNotes covers what more runs in the same boot can never show: a different
// boot alone shifts FPS, so only going back and forth settles it.
func bootNotes(cmp Comparison, a, b []*Summary) []string {
	ra, rb := splitBoots(a), splitBoots(b)
	if len(ra) == 0 || len(rb) == 0 || cmp.Verdict == verdictTooFew {
		return nil
	}
	if rounds := min(len(ra), len(rb)); rounds >= 2 {
		get := comparedMetrics[0].get
		up, held := cmp.Deltas[0].B > cmp.Deltas[0].A, 0
		for i := range rounds {
			if (geoMean(metricValues(rb[i], get)) > geoMean(metricValues(ra[i], get))) == up {
				held++
			}
		}
		return []string{fmt.Sprintf("Boots: %d for A, %d for B. The direction of the average FPS change held in %d of %d rounds.", len(ra), len(rb), held, rounds)}
	}
	same := len(ra) == 1 && len(rb) == 1 && ra[0][0].Env != nil && len(splitBoots(append(slices.Clone(a), b...))) == 1
	if same || (cmp.Verdict != verdictBetter && cmp.Verdict != verdictWorse && cmp.Verdict != verdictMixed) {
		return nil
	}
	return []string{fmt.Sprintf("One side was measured in a single boot, and a different boot alone can look like this. To be sure: undo the change, restart, run %q again, apply it, restart, run %q again (same labels).", cmp.A, cmp.B)}
}
