// Package bench measures CS2 frame pacing with Intel's PresentMon (ETW,
// read-only, no injection): timed and manual captures, CapFrameX-compatible
// statistics, CPU/GPU-bound analysis, telemetry and before/after comparison.
package bench

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

const module = "benchmark"

// processLister is swapped in tests.
var processLister core.ProcessLister = core.ListProcesses

func init() {
	advice.Register(advice.Check{Name: "benchmark: PresentMon availability and latest capture", Module: module, Run: Findings})
}

// Commands returns the benchmark and tools command groups.
func Commands() []*cli.Command {
	run := &cli.Command{Path: "benchmark run", Summary: "Timed PresentMon capture of cs2.exe (+ telemetry), saved and analysed", Run: runBenchmark}
	return []*cli.Command{
		{Path: "benchmark", Summary: "Same as 'benchmark run'", Run: runBenchmark, Hidden: false},
		run,
		{Path: "benchmark start", Summary: "Start a manual background capture (stop with 'benchmark stop')", Run: runStart},
		{Path: "benchmark stop", Summary: "Stop the manual capture and analyse it", Run: runStop},
		{Path: "benchmark list", Summary: "List saved benchmark sessions", Run: runList},
		{Path: "benchmark show", Summary: "Show one session's statistics: benchmark show <id>", Run: runShow},
		{Path: "benchmark compare", Summary: "Compare two sets of runs by label or id, with a 95% range: benchmark compare <before> <after>", Run: runCompare},
		{Path: "benchmark export", Summary: "Export a session: benchmark export <id> --to DIR (raw CSV + summary + telemetry)", Run: runExport},
		{Path: "benchmark import", Summary: "Analyse an existing PresentMon CSV: benchmark import <file.csv>", Run: runImport},
		{Path: "tools status", Summary: "PresentMon location, pinned hash check and capture rights", Run: runToolsStatus},
		{Path: "tools fetch presentmon", Summary: "Download the pinned PresentMon " + PresentMonVersion + " (SHA-256 verified) into Data\\tools", Run: runToolsFetch},
	}
}

// presentMonRunner executes PresentMon (blocking); swapped in tests to
// write a synthetic CSV instead of capturing.
var presentMonRunner = func(c *cli.Ctx, exe string, args []string) error {
	// PresentMon ends by itself after --delay + --timed (at most 32 minutes).
	out, err := c.Run.Run(core.WithTimeout(c, 40*time.Minute), exe, args...)
	if err != nil {
		return fmt.Errorf("PresentMon failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func requireCapture(c *cli.Ctx, process string, needRunning bool) (string, string, error) {
	exe, src, err := Locate(c)
	if err != nil {
		return "", "", err
	}
	if ok, why := accessText(c); !ok {
		return "", "", fmt.Errorf("%w: PresentMon %s", cli.ErrNeedAdmin, why)
	}
	if needRunning && len(core.FindProcess(processLister, process)) == 0 {
		return "", "", fmt.Errorf("%s is not running — start CS2 (load a map) first, or use --process NAME for another game", process)
	}
	return exe, src, nil
}

func runBenchmark(c *cli.Ctx, args []string) error {
	fs := c.Flags("benchmark run", "Captures with PresentMon. It reads Windows event tracing (ETW) and does not touch the game process. FACEIT and Valve publish no\n"+
		"statement about PresentMon, so measure on a local map, not in a match. Needs admin or 'Performance Log Users'.\n"+
		"Take 5 runs per side on the same route: --runs 5 --label before, change one thing, --runs 5 --label after, then\n"+
		"'cs2opt benchmark compare before after'. Between runs the tool waits for you.")
	dur := fs.Int("duration", c.Cfg.BenchmarkSeconds, "capture seconds")
	delay := fs.Int("delay", 10, "seconds between start and recording (time to get back into the game)")
	runs := fs.Int("runs", 1, fmt.Sprintf("number of runs (1-%d); a comparison needs at least %d per side, better %d", maxRuns, minRuns, goodRuns))
	gap := fs.Int("gap", 0, "seconds to wait between runs instead of asking you to press Enter")
	label := fs.String("label", "", "label stored with the session (e.g. 'baseline', 'hags-on')")
	note := fs.String("note", "", "free text note")
	process := fs.String("process", "cs2.exe", "process to capture")
	spike := fs.Float64("spike-ms", 8, "absolute spike threshold (frametime > 2× median AND > this)")
	noTel := fs.Bool("no-telemetry", false, "do not sample CPU/GPU telemetry during the capture")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if *dur < 5 || *dur > 1800 || *runs < 1 || *runs > maxRuns || *delay < 0 || *delay > 120 || *gap < 0 || *gap > 600 {
		return fmt.Errorf("%w: --duration 5-1800, --runs 1-%d, --delay 0-120, --gap 0-600", cli.ErrUsage, maxRuns)
	}
	exe, src, err := requireCapture(c, *process, true)
	if err != nil {
		return err
	}
	group := ""
	if *runs > 1 {
		group = newID(*label, time.Now())
	}
	env := readEnv(c, time.Now())
	if env.UptimeMin < 5 {
		c.UI.Warn("Windows started %d minute(s) ago: wait until about 5 minutes after sign-in, or background work lowers the result", env.UptimeMin)
	}
	var done []*Summary
	for r := 1; r <= *runs; r++ {
		if c.Err() != nil || (r > 1 && !nextRun(c, r, *runs, *delay, *gap)) {
			break
		}
		id := freshID(c, *label, time.Now())
		if *runs > 1 {
			id += fmt.Sprintf("-r%d", r)
		}
		dir, err := sessionDir(c, id)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		csvPath := filepath.Join(dir, "presentmon.csv")
		started := time.Now()
		sp := c.UI.Spin(fmt.Sprintf("run %d/%d: recording %s for %ds after %ds delay — keep playing", r, *runs, *process, *dur, *delay))
		verNote, verr := verifyBeforeRun(c, exe, src)
		if verr != nil {
			sp.Stop()
			return verr
		}
		var smp *sampler
		if !*noTel {
			smp = startSampler(c, time.Second)
		}
		perr := presentMonRunner(c, exe, CaptureArgs(*process, csvPath, *dur, *delay))
		var pts []TelemetryPoint
		if smp != nil {
			pts = smp.Stop()
		}
		sp.Stop()
		if perr != nil {
			return perr
		}
		s, err := analyzeFile(csvPath, *process, Options{SpikeMs: *spike})
		if err != nil {
			return fmt.Errorf("run %d: %w", r, err)
		}
		s.ID, s.Label, s.Note, s.Group, s.Source, s.Started, s.Requested, s.Env = id, *label, *note, group, "presentmon-timed", started, *dur, env
		if *runs > 1 {
			s.Run = r
		}
		s.PresentMon = exe
		// Drop telemetry taken during the --delay window.
		var kept []TelemetryPoint
		for _, p := range pts {
			if !p.Time.Before(started.Add(time.Duration(*delay) * time.Second)) {
				kept = append(kept, p)
			}
		}
		if verNote != "" {
			s.Notes = append(s.Notes, verNote)
		}
		if smp != nil {
			ts := SummarizeTelemetry(kept)
			s.Telemetry = &ts
			s.Notes = append(s.Notes, smp.notes...)
		} else {
			s.Notes = append(s.Notes, "telemetry disabled (--no-telemetry)")
		}
		if err := saveSummary(c, s); err != nil {
			return err
		}
		h, rows := telemetryCSV(kept)
		if f, err := os.Create(filepath.Join(dir, "telemetry.csv")); err == nil {
			_ = core.WriteCSV(f, h, rows)
			f.Close()
		}
		done = append(done, s)
		if !c.Opts.JSON {
			renderSummary(c, s)
		}
	}
	if !c.Opts.JSON {
		if len(done) > 1 {
			renderRunSpread(c, done)
		} else if len(done) == 1 {
			c.UI.Info("one run cannot show whether a change helped: use --runs %d and a --label on each side", goodRuns)
		}
	}
	if c.Opts.JSON || c.Opts.Out != "" {
		return c.Emit(done, nil)
	}
	return nil
}

// maxRuns limits one 'benchmark run'.
const maxRuns = 10

// sleep is swapped in tests.
var sleep = func(c *cli.Ctx, d time.Duration) {
	select {
	case <-c.Done():
	case <-time.After(d):
	}
}

// nextRun gives the player time to go back to the start of the route: it asks
// for Enter, or waits --gap seconds. false = stop here and keep what we have.
func nextRun(c *cli.Ctx, r, runs, delay, gap int) bool {
	if gap == 0 && c.UI.Interactive {
		c.UI.Info("run %d/%d: go back to the start of your route, press Enter here, then switch to the game. Recording starts %d s later.", r, runs, delay)
		return !strings.EqualFold(c.UI.Ask("Enter = next run, q = stop: "), "q") && c.Err() == nil
	}
	if gap == 0 {
		gap = 20
	}
	c.UI.Info("run %d/%d starts in %d s: go back to the start of your route", r, runs, gap)
	sleep(c, time.Duration(gap)*time.Second)
	return c.Err() == nil
}

// renderRunSpread shows how much the runs differed: that spread, not the
// number of frames, decides which changes can be seen at all.
func renderRunSpread(c *cli.Ctx, ss []*Summary) {
	line := func(get func(Metrics) float64) string {
		v := metricValues(ss, get)
		t := fmt.Sprintf("%.1f (runs from %.1f to %.1f", geoMean(v), slices.Min(v), slices.Max(v))
		if _, variance, ok := logMeanVar(v); ok {
			t += fmt.Sprintf(", spread ±%.1f%%", 100*math.Expm1(math.Sqrt(variance)))
		}
		return t + ")"
	}
	c.UI.Header(fmt.Sprintf("Across %d runs", len(ss)))
	c.UI.KV([][2]string{{"Average FPS", line(func(m Metrics) float64 { return m.AvgFPS })}, {"P1 FPS", line(func(m Metrics) float64 { return m.P1FPS })}})
	if len(ss) < minRuns {
		c.UI.Info("a comparison needs at least %d runs per side, better %d", minRuns, goodRuns)
	}
}

func activeFile(c *cli.Ctx) string { return filepath.Join(benchRoot(c), "active.json") }

func runStart(c *cli.Ctx, args []string) error {
	fs := c.Flags("benchmark start", "Starts PresentMon in the background with the fixed session name "+SessionName+". Stop with 'cs2opt benchmark stop'.\nTelemetry is not sampled for manual sessions (the CLI exits while recording).")
	label := fs.String("label", "", "label")
	note := fs.String("note", "", "note")
	process := fs.String("process", "cs2.exe", "process to capture")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if b, err := os.ReadFile(activeFile(c)); err == nil && len(b) > 0 {
		return errors.New("a manual capture is already active — run 'cs2opt benchmark stop' first")
	}
	exe, src, err := requireCapture(c, *process, true)
	if err != nil {
		return err
	}
	verNote, err := verifyBeforeRun(c, exe, src)
	if err != nil {
		return err
	}
	if verNote != "" {
		c.UI.Warn("%s", verNote)
	}
	id := freshID(c, *label, time.Now())
	dir, err := sessionDir(c, id)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	a := ActiveSession{ID: id, Process: *process, Label: *label, Note: *note, Started: time.Now(), CSV: filepath.Join(dir, "presentmon.csv"), Exe: exe}
	pid, err := startBackground(c, exe, CaptureArgs(*process, a.CSV, 0, 0))
	if err != nil {
		return err
	}
	a.PID = pid
	if err := core.WriteJSONFile(activeFile(c), a); err != nil {
		return err
	}
	c.UI.OK("recording %s (PresentMon PID %d, session %s). Stop with: cs2opt benchmark stop", *process, pid, id)
	return c.Emit(a, nil)
}

// waitExit polls the process list until pid is gone (max d).
func waitExit(c *cli.Ctx, pid int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		alive := false
		if ps, err := processLister(); err == nil {
			for _, p := range ps {
				if int(p.PID) == pid {
					alive = true
				}
			}
		}
		if !alive {
			return true
		}
		select {
		case <-c.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return false
}

func runStop(c *cli.Ctx, args []string) error {
	fs := c.Flags("benchmark stop", "Stops the manual capture and analyses it.")
	spike := fs.Float64("spike-ms", 8, "absolute spike threshold")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	b, err := os.ReadFile(activeFile(c))
	if err != nil {
		return errors.New("no manual capture is active")
	}
	var a ActiveSession
	if err := jsonUnmarshal(b, &a); err != nil {
		return fmt.Errorf("active capture state is corrupt: %w", err)
	}
	// active.json is user-writable: run its program under the same rules as at the start.
	src := srcPath
	if exe, s, err := Locate(c); err == nil && strings.EqualFold(exe, a.Exe) {
		src = s
	}
	if _, err := verifyBeforeRun(c, a.Exe, src); err != nil {
		return err
	}
	if _, err := c.Run.Run(c, a.Exe, "--terminate_existing_session", "--session_name", SessionName); err != nil {
		c.UI.Warn("PresentMon stop returned: %v", err)
	}
	if !waitExit(c, a.PID, 15*time.Second) {
		c.UI.Warn("PresentMon (PID %d) did not exit within 15 s; analysing what was written", a.PID)
	}
	_ = os.Remove(activeFile(c))
	s, err := analyzeFile(a.CSV, a.Process, Options{SpikeMs: *spike})
	if err != nil {
		return err
	}
	s.ID, s.Label, s.Note, s.Source, s.Started, s.PresentMon, s.Env = a.ID, a.Label, a.Note, "presentmon-manual", a.Started, a.Exe, readEnv(c, time.Now())
	s.Notes = append(s.Notes, "manual session: no telemetry sampled")
	if err := saveSummary(c, s); err != nil {
		return err
	}
	return c.Emit(s, func() { renderSummary(c, s) })
}

// SummaryList is the result of benchmark list.
type SummaryList []*Summary

func (l SummaryList) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, s := range l {
		rows = append(rows, []string{s.ID, s.Label, s.Source, s.Process, strconvF(s.Metrics.DurationS, 1), strconvF(s.Metrics.AvgFPS, 1), strconvF(s.Metrics.P1FPS, 1), s.Metrics.Bottleneck})
	}
	return []string{"id", "label", "source", "process", "seconds", "avg_fps", "p1_fps", "bottleneck"}, rows
}

func runList(c *cli.Ctx, args []string) error {
	if err := cli.Parse(c.Flags("benchmark list", ""), args, false); err != nil {
		return err
	}
	ss, err := ListSummaries(c)
	if err != nil {
		return err
	}
	return c.Emit(SummaryList(ss), func() {
		if len(ss) == 0 {
			c.UI.Info("no benchmarks yet — run 'cs2opt benchmark run'")
			return
		}
		c.UI.Header("Benchmarks")
		_, rows := SummaryList(ss).CSV()
		c.UI.Table([]string{"ID", "LABEL", "SOURCE", "PROCESS", "SEC", "AVG FPS", "P1 FPS", "BOTTLENECK"}, rows)
	})
}

func oneID(c *cli.Ctx, path string, args []string, n int) ([]string, error) {
	fs := c.Flags(path, "")
	if err := cli.Parse(fs, args, true); err != nil {
		return nil, err
	}
	if fs.NArg() != n {
		return nil, fmt.Errorf("%w: expected %d benchmark id(s) — see 'cs2opt benchmark list'", cli.ErrUsage, n)
	}
	return fs.Args(), nil
}

func runShow(c *cli.Ctx, args []string) error {
	ids, err := oneID(c, "benchmark show", args, 1)
	if err != nil {
		return err
	}
	s, err := LoadSummary(c, ids[0])
	if err != nil {
		return err
	}
	return c.Emit(s, func() { renderSummary(c, s) })
}

func runCompare(c *cli.Ctx, args []string) error {
	fs := c.Flags("benchmark compare", "Usage: cs2opt benchmark compare <before> <after>\n"+
		"Each side is a label (all runs with it), the id of a 'benchmark run --runs N' group, or one run id.\n"+
		"A verdict needs at least 3 runs per side: the range comes from how much whole runs differ, not from the frames inside one run.")
	if err := cli.Parse(fs, args, true); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("%w: benchmark compare <before> <after>: two labels or ids, see 'cs2opt benchmark list'", cli.ErrUsage)
	}
	a, err := resolveRuns(c, fs.Arg(0))
	if err != nil {
		return err
	}
	b, err := resolveRuns(c, fs.Arg(1))
	if err != nil {
		return err
	}
	for _, x := range a {
		for _, y := range b {
			if x.ID == y.ID {
				return fmt.Errorf("%w: run %s is on both sides", cli.ErrUsage, x.ID)
			}
		}
	}
	cmp := Compare(fs.Arg(0), a, fs.Arg(1), b)
	return c.Emit(cmp, func() { renderComparison(c, cmp) })
}

func renderComparison(c *cli.Ctx, cmp Comparison) {
	u := c.UI
	u.Header(fmt.Sprintf("Compare A: %s (%d run(s)) → B: %s (%d run(s))", cmp.A, len(cmp.RunsA), cmp.B, len(cmp.RunsB)))
	var rows [][]string
	for _, d := range cmp.Deltas {
		delta, span, v := "-", "-", d.Verdict
		if d.DeltaPct != nil {
			delta = signed(d.DeltaPct)
		}
		if d.LowPct != nil {
			span = signed(d.LowPct) + " to " + signed(d.HighPct)
		}
		switch v {
		case verdictBetter:
			v = u.Green(v)
		case verdictWorse:
			v = u.Red(v)
		}
		prec := 1
		if strings.HasSuffix(d.Metric, "_ms") {
			prec = 2
		}
		rows = append(rows, []string{d.Metric, strconvF(d.A, prec), strconvF(d.B, prec), delta, span, v})
	}
	u.Table([]string{"METRIC", "A", "B", "CHANGE", "95% RANGE", "VERDICT"}, rows)
	u.Printf("\n  %s\n", u.Bold(cmp.Summary))
	for _, n := range cmp.Notes {
		u.Info("%s", n)
	}
	if slices.ContainsFunc(cmp.Deltas, func(d Delta) bool { return d.Verdict == verdictInfo }) {
		u.Info("rows marked info rest on a few frames per run and swing a lot: they are shown, not judged")
	}
}

func runExport(c *cli.Ctx, args []string) error {
	fs := c.Flags("benchmark export", "Copies presentmon.csv (PresentMon's own format, readable by CapFrameX-style tools), summary.json and telemetry.csv.")
	to := fs.String("to", "", "destination directory")
	if err := cli.Parse(fs, args, true); err != nil {
		return err
	}
	if fs.NArg() != 1 || *to == "" {
		return fmt.Errorf("%w: benchmark export <id> --to DIR", cli.ErrUsage)
	}
	dir, err := sessionDir(c, fs.Arg(0))
	if err != nil {
		return err
	}
	if _, err := LoadSummary(c, fs.Arg(0)); err != nil {
		return err
	}
	if err := os.MkdirAll(*to, 0o755); err != nil {
		return err
	}
	var copied []string
	for _, n := range []string{"presentmon.csv", "summary.json", "telemetry.csv"} {
		src := filepath.Join(dir, n)
		if !fileExists(src) {
			continue
		}
		dst := filepath.Join(*to, fs.Arg(0)+"-"+n)
		if err := copyFile(src, dst); err != nil {
			return err
		}
		copied = append(copied, dst)
	}
	c.UI.OK("exported %d file(s) to %s", len(copied), *to)
	return c.Emit(map[string]any{"files": copied}, nil)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func runImport(c *cli.Ctx, args []string) error {
	fs := c.Flags("benchmark import", "Analyses a PresentMon CSV (default, --v1_metrics or --v2_metrics columns; UTF-8/UTF-16) and stores it as a session.")
	label := fs.String("label", "", "label")
	process := fs.String("process", "", "application to analyse (default: the one with most frames)")
	spike := fs.Float64("spike-ms", 8, "absolute spike threshold")
	if err := cli.Parse(fs, args, true); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%w: benchmark import <file.csv>", cli.ErrUsage)
	}
	src := fs.Arg(0)
	s, err := analyzeFile(src, *process, Options{SpikeMs: *spike})
	if err != nil {
		return err
	}
	st, _ := os.Stat(src)
	s.ID = freshID(c, *label, time.Now())
	s.Label, s.Source = *label, "import"
	if st != nil {
		s.Started = st.ModTime()
	}
	dir, _ := sessionDir(c, s.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := copyFile(src, filepath.Join(dir, "presentmon.csv")); err != nil {
		return err
	}
	if err := saveSummary(c, s); err != nil {
		return err
	}
	return c.Emit(s, func() { renderSummary(c, s) })
}

func renderSummary(c *cli.Ctx, s *Summary) {
	u := c.UI
	m := s.Metrics
	title := "Benchmark " + s.ID
	if s.Label != "" {
		title += " (" + s.Label + ")"
	}
	u.Header(title)
	kv := [][2]string{
		{"Process / frames", fmt.Sprintf("%s / %d frames over %.1f s", s.Process, m.Frames, m.DurationS)},
		{"Average FPS", f1(m.AvgFPS) + "  (frames / time)"},
		{"P1 / P0.1 FPS", f1(m.P1FPS) + " / " + f1(m.P01FPS) + "  (R-8 percentile of per-frame FPS, CapFrameX P1)"},
		{"1% / 0.1% low (avg)", f1(m.Low1AvgFPS) + " / " + f1(m.Low01AvgFPS) + "  (mean of worst frames, CapFrameX 'low average')"},
		{"Min / median / max FPS", f1(m.MinFPS) + " / " + f1(m.MedianFPS) + " / " + f1(m.MaxFPS)},
		{"Frame time avg ± sd", fmt.Sprintf("%.2f ± %.2f ms (var %.2f, p99 %.2f ms)", m.FrameTimeAvg, m.FrameTimeStd, m.FrameTimeVar, m.FrameTimeP99)},
		{"Spikes", fmt.Sprintf("%d (%.1f/min; %s)", m.Spikes, m.SpikesPerMin, m.SpikeRule)},
		{"Bottleneck", boundText(m)},
	}
	var modes []string
	for _, p := range m.PresentModes {
		modes = append(modes, fmt.Sprintf("%s %.0f%%", p.Name, p.Pct))
	}
	if len(modes) > 0 {
		kv = append(kv, [2]string{"Present mode", strings.Join(modes, ", ")})
	}
	if m.ClickSamples > 0 {
		kv = append(kv, [2]string{"Click-to-photon", fmt.Sprintf("%.1f ms avg over %d clicks (software-visible part only)", m.ClickToPhoton, m.ClickSamples)})
	}
	if m.InputSamples > 0 {
		kv = append(kv, [2]string{"Input latency", fmt.Sprintf("%.1f ms median over %d frames with input (software part only: no mouse, USB or monitor delay)", m.InputLatency, m.InputSamples)})
	}
	if t := s.Telemetry; t != nil {
		kv = append(kv,
			[2]string{"CPU util / eff. clock", na(t.CPUUtilAvg, "%") + " / " + na(t.CPUEffMHzAvg, " MHz") + " (derived: Frequency × %Performance)"},
			[2]string{"GPU util / clock / max temp", na(t.GPUUtilAvg, "%") + " / " + na(t.GPUClockAvg, " MHz") + " / " + na(t.GPUTempMax, " °C")},
			[2]string{"Free RAM (min)", na(t.MemAvailMin, " MB")},
			[2]string{"CPU temperature", t.CPUTemp})
	}
	u.KV(kv)
	if m.Capped {
		u.Warn("%s", m.CapNote)
	}
	for _, p := range m.PresentModes {
		if strings.HasPrefix(p.Name, "Composed") && p.Pct > 20 {
			u.Warn("%.0f%% of frames were composed by DWM (%s) — exclusive fullscreen / independent flip has lower latency", p.Pct, p.Name)
		}
	}
	if a, b := m.Halves[0].AvgFPS, m.Halves[1].AvgFPS; a > 0 && b > 0 && math.Abs(b-a) > 0.05*a {
		u.Info("the second half ran at %+.0f%% average FPS against the first: the route has two different parts, or clocks and temperatures drifted", 100*(b-a)/a)
	}
	if s.Env != nil && s.Env.HAGS == "on" && m.BoundKnown {
		u.Info("HAGS is on: PresentMon then reads GPU busy times too high, so take the CPU/GPU split as a rough guide")
	}
	for _, n := range s.Notes {
		u.Info("%s", n)
	}
}

func boundText(m Metrics) string {
	if !m.BoundKnown {
		return m.Bottleneck
	}
	return fmt.Sprintf("%s (GPU-bound %.0f%%, CPU-bound %.0f%%, mixed %.0f%% of frames; GPU busy ≥90%% / <75%% of frame time)", m.Bottleneck, m.GPUBoundPct, m.CPUBoundPct, m.MixedPct)
}

func f1(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "n/a"
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

// na renders telemetry values; 0/NaN (stored as null) mean "not measured".
func na(v float64, unit string) string {
	if math.IsNaN(v) || v == 0 {
		return "n/a"
	}
	return strconv.FormatFloat(v, 'f', 0, 64) + unit
}

// Findings is the registered check.
func Findings(c *cli.Ctx) ([]advice.Finding, error) {
	var fs []advice.Finding
	if _, _, err := Locate(c); err != nil {
		fs = append(fs, advice.Finding{ID: "bench.presentmon", Module: module, Title: "PresentMon not installed (needed for measured benchmarks)",
			Severity: advice.Info, Class: advice.ClassProven, Fix: "cs2opt tools fetch presentmon"})
	}
	ss, err := ListSummaries(c)
	if err != nil || len(ss) == 0 {
		fs = append(fs, advice.Finding{ID: "bench.baseline", Module: module, Title: "No baseline benchmark — measure before changing anything",
			Severity: advice.Suggest, Class: advice.ClassProven, Fix: "cs2opt benchmark run --label baseline --runs 5"})
		return fs, nil
	}
	m := ss[0].Metrics
	f := advice.Finding{ID: "bench.latest", Module: module, Title: "Latest benchmark " + ss[0].ID, Severity: advice.Info, Class: advice.ClassProven,
		Current: fmt.Sprintf("avg %s / P1 %s FPS, %s", f1(m.AvgFPS), f1(m.P1FPS), m.Bottleneck)}
	if m.Capped {
		f.Severity, f.Detail = advice.Suggest, m.CapNote
	}
	return append(fs, f), nil
}
