package bench

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// Reference values were computed independently in Python (Student's t from
// numeric integration, Welch on ln of each run).
func TestWelchKnownAnswers(t *testing.T) {
	for _, c := range []struct {
		name                 string
		a, b                 []float64
		delta, low, high, mn float64
	}{
		{"clear gain", []float64{400, 404, 396, 402, 398}, []float64{420, 424, 416, 422, 418}, 5.000, 3.795, 6.220, 1.605},
		{"inside the spread", []float64{400, 404, 396, 402, 398}, []float64{402, 406, 398, 404, 400}, 0.500, -0.679, 1.693, 1.640},
		{"three noisy runs", []float64{150, 165, 140}, []float64{158, 150, 171}, 5.361, -13.225, 27.928, 28.882},
		{"no spread at all", []float64{10, 10, 10}, []float64{11, 11, 11}, 10, 10, 10, 0},
	} {
		iv, ok := Welch(c.a, c.b)
		if !ok {
			t.Fatalf("%s: not computed", c.name)
		}
		near(t, c.name+" delta", iv.DeltaPct, c.delta, 0.002)
		near(t, c.name+" low", iv.LowPct, c.low, 0.002)
		near(t, c.name+" high", iv.HighPct, c.high, 0.002)
		near(t, c.name+" detectable", iv.MinDetectablePct, c.mn, 0.002)
	}
	for _, bad := range [][]float64{nil, {5}, {5, 0}, {5, -1}, {5, math.NaN()}, {5, math.Inf(1)}} {
		if _, ok := Welch(bad, []float64{1, 2, 3}); ok {
			t.Errorf("Welch accepted %v", bad)
		}
	}
}

func side(label string, boot time.Time, avg, p1 []float64) []*Summary {
	var out []*Summary
	for i := range avg {
		s := &Summary{ID: fmt.Sprintf("%s-%d-%d", label, boot.Unix(), i), Label: label, Process: "cs2.exe",
			Metrics: Metrics{AvgFPS: avg[i], P1FPS: p1[i], P01FPS: 100, Low1AvgFPS: 120, FrameTimeStd: 0.5, DurationS: 60}}
		if !boot.IsZero() {
			s.Env = &Env{Boot: boot, UptimeMin: 30, Driver: "621.47", Windows: "26200.1"}
		}
		out = append(out, s)
	}
	return out
}

var (
	avgBefore = []float64{400, 404, 396, 402, 398}
	avgAfter  = []float64{420, 424, 416, 422, 418}
	p1Wide    = []float64{150, 165, 140, 158, 171}
)

func delta(t *testing.T, c Comparison, metric string) Delta {
	t.Helper()
	for _, d := range c.Deltas {
		if d.Metric == metric {
			return d
		}
	}
	t.Fatalf("no metric %s", metric)
	return Delta{}
}

func TestCompareVerdicts(t *testing.T) {
	none := time.Time{}
	better := Compare("a", side("a", none, avgBefore, p1Wide), "b", side("b", none, avgAfter, p1Wide))
	if better.Verdict != verdictBetter || delta(t, better, "avg_fps").Verdict != verdictBetter || delta(t, better, "p1_fps").Verdict != verdictUnclear {
		t.Errorf("better = %+v", better)
	}
	if !strings.Contains(better.Summary, "+5.0%") || !strings.Contains(better.Summary, "Not proven: P1") {
		t.Errorf("summary = %s", better.Summary)
	}
	worse := Compare("b", side("b", none, avgAfter, p1Wide), "a", side("a", none, avgBefore, p1Wide))
	if worse.Verdict != verdictWorse {
		t.Errorf("worse = %+v", worse)
	}
	same := Compare("a", side("a", none, avgBefore, p1Wide), "b", side("b", none, avgBefore, p1Wide))
	if same.Verdict != verdictUnclear || !strings.Contains(same.Summary, "1.6% in average FPS") {
		t.Errorf("unchanged = %s %s", same.Verdict, same.Summary)
	}
	mixed := Compare("a", side("a", none, avgBefore, avgAfter), "b", side("b", none, avgAfter, avgBefore))
	if mixed.Verdict != verdictMixed {
		t.Errorf("mixed = %+v", mixed)
	}
	// Runs that differ by 3 % (SD) must not turn a 2 % shift into a gain.
	noisy := Compare("a", side("a", none, []float64{400, 412, 388, 421, 391}, p1Wide), "b", side("b", none, []float64{408, 420, 396, 429, 399}, p1Wide))
	if noisy.Verdict != verdictUnclear {
		t.Errorf("noisy = %+v", noisy)
	}
	// Two runs are not enough, however different they look.
	few := Compare("a", side("a", none, avgBefore[:2], p1Wide[:2]), "b", side("b", none, avgAfter, p1Wide))
	if few.Verdict != verdictTooFew || !strings.Contains(few.Summary, "2 against 5") || delta(t, few, "avg_fps").DeltaPct == nil {
		t.Errorf("few = %+v", few)
	}
}

// Spikes going from 0 to something are shown as counts: a percentage of zero
// does not exist, and the metric is never judged.
func TestCompareSpikesFromZero(t *testing.T) {
	a, b := side("a", time.Time{}, avgBefore, p1Wide), side("b", time.Time{}, avgBefore, p1Wide)
	for _, s := range b {
		s.Metrics.SpikesPerMin = 50
	}
	cmp := Compare("a", a, "b", b)
	d := delta(t, cmp, "spikes_per_min")
	if d.A != 0 || math.Abs(d.B-50) > 1e-9 || d.DeltaPct != nil || d.Verdict != verdictInfo {
		t.Errorf("spikes = %+v", d)
	}
	if _, err := json.Marshal(cmp); err != nil {
		t.Error(err)
	}
	if _, rows := cmp.CSV(); len(rows) != len(cmp.Deltas) || rows[len(rows)-1][3] != "" {
		t.Errorf("csv = %v", rows)
	}
}

func TestCompareInputLatencyNeedsSamples(t *testing.T) {
	a, b := side("a", time.Time{}, avgBefore, p1Wide), side("b", time.Time{}, avgBefore, p1Wide)
	for i := range a {
		a[i].Metrics.InputLatency, a[i].Metrics.InputSamples = 8+0.05*float64(i), 1000
		b[i].Metrics.InputLatency, b[i].Metrics.InputSamples = 6+0.05*float64(i), 1000
	}
	if d := delta(t, Compare("a", a, "b", b), "input_latency_ms"); d.Verdict != verdictBetter || d.HigherWin {
		t.Errorf("lower latency = %+v", d)
	}
	b[2].Metrics.InputSamples = 40
	if d := delta(t, Compare("a", a, "b", b), "input_latency_ms"); d.Verdict != verdictInfo {
		t.Errorf("40 samples must not be judged: %+v", d)
	}
}

func TestCompareNotes(t *testing.T) {
	boot1 := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	boot2, boot3, boot4 := boot1.Add(time.Hour), boot1.Add(2*time.Hour), boot1.Add(3*time.Hour)
	a, b := side("a", boot1, avgBefore, p1Wide), side("b", boot2, avgAfter, p1Wide)
	b[0].Env.UptimeMin = 2
	b[1].Metrics.Capped = true
	for _, s := range b {
		s.Env.Driver = "617.42"
	}
	notes := strings.Join(Compare("a", a, "b", b).Notes, "\n")
	for _, want := range []string{"frame cap", "driver 621.47 → 617.42", "single boot", "less than 5 minutes"} {
		if !strings.Contains(notes, want) {
			t.Errorf("missing %q in:\n%s", want, notes)
		}
	}
	// Going back and forth: two rounds that agree.
	a = append(a, side("a", boot3, avgBefore, p1Wide)...)
	b = append(b, side("b", boot4, avgAfter, p1Wide)...)
	if notes = strings.Join(Compare("a", a, "b", b).Notes, "\n"); !strings.Contains(notes, "held in 2 of 2 rounds") || strings.Contains(notes, "single boot") {
		t.Errorf("rounds:\n%s", notes)
	}
	b[3].Process = "valorant.exe"
	if notes = strings.Join(Compare("a", a, "b", b).Notes, "\n"); !strings.Contains(notes, "means nothing") {
		t.Errorf("different programs not reported:\n%s", notes)
	}
}

// A summary written by version 1.0.0 (no env, no input latency, verdicts from
// the halves of one capture) must still open and compare.
const summaryV1 = `{"id":"20261218-1200%02d-old","label":"old","source":"presentmon-timed","process":"cs2.exe","started":"2026-12-18T12:00:00Z",
"requestedSeconds":60,"columns":{"ft":"MsBetweenPresents"},"metrics":{"frames":24000,"durationS":60,"avgFps":%d,"minFps":60,"maxFps":900,
"medianFps":400,"p1Fps":180,"p01Fps":null,"low1AvgFps":150,"low01AvgFps":90,"low1IntegralFps":140,"frameTimeAvgMs":2.5,"frameTimeStdMs":0.6,
"frameTimeVarMs2":0.36,"frameTimeMedianMs":2.4,"frameTimeP99Ms":5.1,"spikes":0,"spikeRule":"x","spikesPerMin":0,"gpuBoundPct":0,"cpuBoundPct":100,
"mixedPct":0,"boundKnown":true,"bottleneck":"CPU-bound","capped":false,"presentModes":[{"name":"Hardware: Independent Flip","pct":100}],
"halves":[{"avgFps":399,"p1Fps":180},{"avgFps":401,"p1Fps":181}]}}`

func TestResolveAndCompareOldFiles(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	for i := range 3 {
		dir := filepath.Join(benchRoot(tc.Ctx), fmt.Sprintf("20261218-1200%02d-old", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "summary.json"), fmt.Appendf(nil, summaryV1, i, 398+2*i), 0o644); err != nil {
			t.Fatal(err)
		}
		s := &Summary{ID: fmt.Sprintf("20261221-1200%02d-new", i), Label: "New", Group: "20261221-120000-new", Process: "cs2.exe",
			Metrics: Metrics{Frames: 24000, AvgFPS: 440 + 2*float64(i), P1FPS: 180, DurationS: 60}}
		if err := saveSummary(tc.Ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	for ref, n := range map[string]int{"OLD": 3, "new": 3, "20261221-120000-new": 1, "20261218-120001-old": 1} {
		if runs, err := resolveRuns(tc.Ctx, ref); err != nil || len(runs) != n {
			t.Errorf("%s: %d runs, %v (want %d)", ref, len(runs), err, n)
		}
	}
	if _, err := resolveRuns(tc.Ctx, "nope"); err == nil || !strings.Contains(err.Error(), "labels in use: New, old") {
		t.Errorf("unknown label: %v", err)
	}
	if err := runCompare(tc.Ctx, []string{"old", "new"}); err != nil {
		t.Fatal(err)
	}
	if out := tc.Stdout.String(); !strings.Contains(out, "B is better: average FPS") || !strings.Contains(out, "old (3 run(s))") {
		t.Errorf("output:\n%s", out)
	}
	if err := runCompare(tc.Ctx, []string{"old", "20261218-120001-old"}); !errors.Is(err, cli.ErrUsage) {
		t.Errorf("a run on both sides: %v", err)
	}
	if err := runShow(tc.Ctx, []string{"20261218-120001-old"}); err != nil {
		t.Errorf("old summary cannot be shown: %v", err)
	}
}

// The player needs time to walk back to the start of the route.
func TestRunsWaitForThePlayer(t *testing.T) {
	tc := setupRun(t)
	tc.Elevated = true
	var waited []time.Duration
	sleep = func(_ *cli.Ctx, d time.Duration) { waited = append(waited, d) }
	args := []string{"--duration", "5", "--delay", "0", "--no-telemetry", "--label", "x", "--runs", "3"}
	if err := runBenchmark(tc.Ctx, append(args, "--gap", "45")); err != nil {
		t.Fatal(err)
	}
	if len(waited) != 2 || waited[0] != 45*time.Second {
		t.Errorf("waited = %v", waited)
	}
	// On a console the tool asks, and q keeps the runs already taken.
	it := cli.NewTestCtx(t.TempDir(), "\nq\n", true)
	it.Elevated, it.Cfg.PresentMonPath = true, filepath.Join(tc.Paths.Data, "tools", PresentMonFile)
	if err := runBenchmark(it.Ctx, args); err != nil {
		t.Fatal(err)
	}
	if ss, _ := ListSummaries(it.Ctx); len(ss) != 2 || len(waited) != 2 {
		t.Errorf("interactive: %d runs, waits %v", len(ss), waited)
	}
}

func TestImportsInTheSameSecondStaySeparate(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	for range 3 {
		if err := runImport(tc.Ctx, []string{"testdata/SYNTHETIC-presentmon-2.6.1-default.csv", "--label", "same"}); err != nil {
			t.Fatal(err)
		}
	}
	if ss, _ := ListSummaries(tc.Ctx); len(ss) != 3 {
		t.Errorf("%d sessions stored, want 3", len(ss))
	}
}

func TestEnvRecorded(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	old := sinceBoot
	defer func() { sinceBoot = old }()
	sinceBoot = func() time.Duration { return 90 * time.Minute }
	nt := `SOFTWARE\Microsoft\Windows NT\CurrentVersion`
	tc.FReg.Set("HKLM", nt, "CurrentBuildNumber", core.String("26200"))
	tc.FReg.Set("HKLM", nt, "UBR", core.Dword(10253))
	tc.FReg.Set("HKLM", `SYSTEM\CurrentControlSet\Control\GraphicsDrivers`, "HwSchMode", core.Dword(2))
	e := readEnv(tc.Ctx, mustTime())
	if e.Windows != "26200.10253" || e.HAGS != "on" || e.UptimeMin != 90 || !e.Boot.Equal(mustTime().Add(-90*time.Minute)) {
		t.Errorf("env = %+v", e)
	}
}

func TestInputLatencyColumn(t *testing.T) {
	frames := steady(5, 2, 0.5)
	for i := range frames {
		frames[i].InputMs = math.NaN()
	}
	if m := Compute(frames, Options{}); m.InputSamples != 0 {
		t.Errorf("NaN counted as input: %+v", m)
	}
	frames[0].InputMs, frames[2].InputMs, frames[4].InputMs = 9, 3, 6
	if m := Compute(frames, Options{}); m.InputSamples != 3 || m.InputLatency != 6 {
		t.Errorf("input latency = %v over %d", m.InputLatency, m.InputSamples)
	}
}
