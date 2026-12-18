package bench

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/gpu"
	"github.com/Zazzop/cs2opt/internal/hw"
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol || math.IsNaN(got) {
		t.Errorf("%s = %.9f, want %.9f", name, got, want)
	}
}

// Hand-computed R-8 values: h = (N+1/3)p + 1/3 on [1..5].
func TestQuantileR8HandComputed(t *testing.T) {
	x := []float64{1, 2, 3, 4, 5}
	near(t, "p0.5", QuantileR8(x, 0.5), 3, 1e-12)          // h = 3
	near(t, "p0.25", QuantileR8(x, 0.25), 5.0/3.0, 1e-12)  // h = 1.6667
	near(t, "p0.75", QuantileR8(x, 0.75), 13.0/3.0, 1e-12) // h = 4.3333
	near(t, "p0.01", QuantileR8(x, 0.01), 1, 1e-12)        // h < 1 -> x1
	near(t, "p0.9", QuantileR8(x, 0.9), 5, 1e-12)          // h >= N -> xN
	if !math.IsNaN(QuantileR8(nil, 0.5)) {
		t.Error("empty must be NaN")
	}
	near(t, "single", QuantileR8([]float64{7}, 0.3), 7, 0)
}

func ramp(n int) []float64 {
	ft := make([]float64, n)
	for i := range ft {
		ft[i] = float64(i + 1) // 1..n ms
	}
	return ft
}

func TestCapFrameXDefinitions(t *testing.T) {
	near(t, "avg", AvgFPS([]float64{10, 10, 10, 20}), 80, 1e-12) // 4*1000/50
	ft := ramp(100)
	// 1% low average: R-8 q(0.99) of frametimes = 99.6633 -> only the 100 ms frame -> 10 FPS.
	near(t, "low1avg", LowAverageFPS(ft, 0.01), 10, 1e-12)
	// 1% low integral: 1% of 5050 ms = 50.5 ms is reached by the 100 ms frame.
	near(t, "low1int", LowIntegralFPS(ft, 0.01), 10, 1e-12)
	// P1 of per-frame FPS: h = 100.3333*0.01 + 0.3333 = 1.33667 -> 10 + 0.336667*(1000/99-10).
	near(t, "p1", PercentileFPS(ft, 0.01), 10+(1.0/3.0+0.01*(100+1.0/3.0)-1)*(1000.0/99-10), 1e-9)
	near(t, "p1-literal", PercentileFPS(ft, 0.01), 10.034006734, 1e-8)
	// 10% low integral: limit 505 ms -> 100+99+98+97+96 = 490 < 505, +95 = 585 -> 1000/95.
	near(t, "low10int", LowIntegralFPS(ft, 0.10), 1000.0/95, 1e-12)
}

func steady(n int, ft, gpuRatio float64) []Frame {
	fs := make([]Frame, n)
	for i := range fs {
		fs[i] = Frame{FrameTimeMs: ft, GPUBusyMs: ft * gpuRatio, CPUBusyMs: ft * 0.9, ClickToPhoton: math.NaN(), DisplayMs: ft, PresentMode: "Hardware: Independent Flip"}
	}
	return fs
}

func TestComputeCapSpikesBound(t *testing.T) {
	// Capped at 400 FPS: every frame 2.5 ms, GPU 40% busy.
	m := Compute(steady(4000, 2.5, 0.4), Options{})
	if !m.Capped || m.CapFPS != 400 || m.Bottleneck != "frame-capped" || m.AvgFPS != 400 {
		t.Errorf("capped = %+v", m)
	}
	// Uncapped CPU-bound with jitter + spikes.
	var fs []Frame
	for i := 0; i < 3000; i++ {
		ft := 2.0 + float64(i%10)*0.2 // 2.0..3.8 ms
		fs = append(fs, Frame{FrameTimeMs: ft, GPUBusyMs: 1.0, CPUBusyMs: ft - 0.2, ClickToPhoton: math.NaN(), PresentMode: "Hardware: Independent Flip"})
	}
	for i := 0; i < 6; i++ {
		fs = append(fs, Frame{FrameTimeMs: 20, GPUBusyMs: 1, ClickToPhoton: 15, PresentMode: "Composed: Flip"})
	}
	m = Compute(fs, Options{SpikeMs: 8})
	if m.Capped || m.Bottleneck != "CPU-bound" || m.Spikes != 6 || m.ClickSamples != 6 || m.ClickToPhoton != 15 {
		t.Errorf("cpu-bound = %+v", m)
	}
	if m.PresentModes[0].Name != "Hardware: Independent Flip" || m.Halves[0].AvgFPS == 0 {
		t.Errorf("modes/halves = %+v %+v", m.PresentModes, m.Halves)
	}
	// GPU-bound: GPU busy 95% of frame time, with jitter so it is not "capped".
	var g []Frame
	for i := 0; i < 1000; i++ {
		ft := 5 + float64(i%7)*0.5
		g = append(g, Frame{FrameTimeMs: ft, GPUBusyMs: 0.95 * ft, ClickToPhoton: math.NaN()})
	}
	if m := Compute(g, Options{}); m.Bottleneck != "GPU-bound" || m.GPUBoundPct != 100 {
		t.Errorf("gpu-bound = %s %.0f", m.Bottleneck, m.GPUBoundPct)
	}
	if m := Compute(nil, Options{}); m.Frames != 0 {
		t.Error("empty")
	}
}

func TestParseCSVDefaultMode(t *testing.T) {
	f, _ := os.Open("testdata/SYNTHETIC-presentmon-2.6.1-default.csv")
	defer f.Close()
	cp, err := ParseCSV(f, "cs2.exe")
	if err != nil {
		t.Fatal(err)
	}
	// Main swap chain (4 frames) wins over the 1-frame GDI chain; dwm is another app.
	if cp.SwapChain != "0x000001A2B3C4D5E0" || len(cp.Frames) != 4 || cp.Columns["ft"] != "MsBetweenPresents" || cp.Columns["gpu"] != "MsGPUBusy" {
		t.Fatalf("capture = %+v frames=%d", cp, len(cp.Frames))
	}
	if cp.Frames[1].ClickToPhoton != 14.2 || !math.IsNaN(cp.Frames[0].ClickToPhoton) {
		t.Errorf("click = %v %v", cp.Frames[1].ClickToPhoton, cp.Frames[0].ClickToPhoton)
	}
	if len(cp.OtherApps) != 1 || cp.OtherApps[0] != "dwm.exe" {
		t.Errorf("other apps = %v", cp.OtherApps)
	}
	if _, err := ParseCSV(strings.NewReader("a,b\n1,2\n"), ""); err == nil {
		t.Error("non-PresentMon CSV must error")
	}
	if _, err := ParseCSV(strings.NewReader(""), ""); err == nil {
		t.Error("empty must error")
	}
	f2, _ := os.Open("testdata/SYNTHETIC-presentmon-2.6.1-default.csv")
	defer f2.Close()
	if _, err := ParseCSV(f2, "valorant.exe"); err == nil {
		t.Error("missing process must error")
	}
}

func utf16le(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := []byte{0xFF, 0xFE}
	for _, v := range u {
		b = binary.LittleEndian.AppendUint16(b, v)
	}
	return b
}

func TestParseCSVV2AndEncodings(t *testing.T) {
	raw, _ := os.ReadFile("testdata/SYNTHETIC-presentmon-v2-metrics.csv")
	for name, data := range map[string][]byte{
		"utf8":     raw,
		"utf8-bom": append([]byte{0xEF, 0xBB, 0xBF}, raw...),
		"utf16le":  utf16le(string(raw)),
	} {
		cp, err := ParseCSV(strings.NewReader(string(data)), "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if cp.Application != "cs2.exe" || len(cp.Frames) != 2 || cp.Columns["ft"] != "FrameTime" || cp.Columns["gpu"] != "GPUBusy" || cp.Frames[0].FrameTimeMs != 4 {
			t.Errorf("%s: %+v", name, cp)
		}
	}
}

func TestCompareNoise(t *testing.T) {
	mk := func(id string, avg, p1 float64) *Summary {
		return &Summary{ID: id, Process: "cs2.exe", Metrics: Metrics{AvgFPS: avg, P1FPS: p1, P01FPS: p1 * 0.8, Low1AvgFPS: p1 * 0.9, FrameTimeStd: 0.5, SpikesPerMin: 1, DurationS: 60,
			Halves: [2]HalfMetrics{{AvgFPS: avg * 0.99, P1FPS: p1}, {AvgFPS: avg * 1.01, P1FPS: p1}}}}
	}
	cmp := Compare(mk("a", 400, 200), mk("b", 408, 230))
	got := map[string]string{}
	for _, d := range cmp.Deltas {
		got[d.Metric] = d.Verdict
	}
	if got["avg_fps"] != "noise" || got["p1_fps"] != "better" {
		t.Errorf("verdicts = %v", got)
	}
	cmp = Compare(mk("a", 400, 200), mk("b", 300, 150))
	if cmp.Deltas[0].Verdict != "worse" {
		t.Errorf("worse = %+v", cmp.Deltas[0])
	}
	// Large within-run spread widens the band.
	a := mk("a", 400, 200)
	a.Metrics.Halves = [2]HalfMetrics{{AvgFPS: 360}, {AvgFPS: 440}}
	if d := Compare(a, mk("b", 430, 200)).Deltas[0]; d.NoisePct < 19 || d.Verdict != "noise" {
		t.Errorf("spread band = %+v", d)
	}
}

func TestIDsAndCaptureArgs(t *testing.T) {
	if _, err := sessionDir(cli.NewTestCtx(t.TempDir(), "", false).Ctx, `..\..\windows`); err == nil {
		t.Error("path traversal id must be rejected")
	}
	id := newID("HAGS on / test!", mustTime())
	if id != "20261216-104300-hags-on-test" || !idRe.MatchString(id) || !idRe.MatchString(id+"-r3") {
		t.Errorf("id = %s", id)
	}
	a := strings.Join(CaptureArgs("cs2.exe", `C:\x y\p.csv`, 60, 5), " ")
	for _, want := range []string{"--process_name cs2.exe", "--timed 60", "--terminate_after_timed", "--delay 5", "--stop_existing_session", "--session_name CS2Optimizer", "--no_console_stats"} {
		if !strings.Contains(a, want) {
			t.Errorf("args missing %s: %s", want, a)
		}
	}
	if strings.Contains(a, "--v2_metrics") || strings.Contains(a, "--v1_metrics") {
		t.Error("default metric mode expected")
	}
	// Every flag we use is documented by PresentMon 2.6.1 --help (captured fixture).
	helpRaw, _ := os.ReadFile("testdata/presentmon-2.6.1-help.txt")
	help, enc := DecodeCSVBytes(helpRaw) // PresentMon writes its console output as UTF-16LE
	if enc != "utf-16le" {
		t.Errorf("help encoding = %s", enc)
	}
	for _, fl := range []string{"--process_name", "--output_file", "--timed", "--delay", "--terminate_after_timed", "--no_console_stats",
		"--stop_existing_session", "--session_name", "--terminate_existing_session"} {
		if !strings.Contains(string(help), fl+" ") {
			t.Errorf("flag %s not in PresentMon help", fl)
		}
	}
}

func mustTime() time.Time { return time.Date(2026, 12, 16, 10, 43, 0, 0, time.Local) }

func setupRun(t *testing.T) *cli.TestCtx {
	t.Helper()
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	gpu.ResetProbe()
	oldPL, oldPerf, oldRun, oldOpen, oldSHA := processLister, perfLogUser, presentMonRunner, hw.OpenCounters, pinnedSHA

	t.Cleanup(func() {
		processLister, perfLogUser, presentMonRunner, hw.OpenCounters, pinnedSHA = oldPL, oldPerf, oldRun, oldOpen, oldSHA
		gpu.ResetProbe()
	})
	processLister = func() ([]core.Proc, error) { return []core.Proc{{PID: 4242, Name: "cs2.exe"}}, nil }
	perfLogUser = func() bool { return false }
	hw.OpenCounters = func([]string) (hw.Counters, error) {
		return &hw.FakeCounters{Samples: []map[string]float64{{ctrCPUUtil: 55, ctrCPUPerf: 140, ctrCPUFreq: 3000, ctrMemAvail: 20000}}}, nil
	}
	// SYNTHETIC capture written where PresentMon would write it.
	presentMonRunner = func(c *cli.Ctx, exe string, args []string) error {
		for i, a := range args {
			if a == "--output_file" {
				var b strings.Builder
				b.WriteString("Application,ProcessID,SwapChainAddress,PresentMode,MsBetweenPresents,MsGPUBusy,MsCPUBusy\n")
				for k := 0; k < 3000; k++ {
					ft := 2.2 + float64(k%5)*0.3
					b.WriteString("cs2.exe,4242,0x1,Hardware: Independent Flip," + strconvF(ft, 2) + ",1.00," + strconvF(ft-0.1, 2) + "\n")
				}
				return os.WriteFile(args[i+1], []byte(b.String()), 0o644)
			}
		}
		return errors.New("no --output_file")
	}
	os.MkdirAll(filepath.Join(tc.Paths.Data, "tools"), 0o755)
	stub := filepath.Join(tc.Paths.Data, "tools", PresentMonFile)
	os.WriteFile(stub, []byte("stub"), 0o644)
	pinnedSHA, _ = fileSHA256(stub) // the stub stands in for the pinned binary
	return tc
}

func TestBenchmarkRunRequiresRightsAndCS2(t *testing.T) {
	tc := setupRun(t)
	if err := runBenchmark(tc.Ctx, []string{"--duration", "5"}); !errors.Is(err, cli.ErrNeedAdmin) {
		t.Fatalf("err = %v", err)
	}
	perfLogUser = func() bool { return true }
	processLister = func() ([]core.Proc, error) { return nil, nil }
	if err := runBenchmark(tc.Ctx, []string{"--duration", "5"}); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("err = %v", err)
	}
	if err := runBenchmark(tc.Ctx, []string{"--runs", "9"}); !errors.Is(err, cli.ErrUsage) {
		t.Fatalf("err = %v", err)
	}
	os.RemoveAll(filepath.Join(tc.Paths.Data, "tools"))
	tc.Elevated = true
	if err := runBenchmark(tc.Ctx, []string{"--duration", "5"}); !errors.Is(err, ErrNoPresentMon) {
		t.Fatalf("err = %v", err)
	}
}

func TestBenchmarkRunListShowCompareExport(t *testing.T) {
	tc := setupRun(t)
	tc.Elevated = true
	if err := runBenchmark(tc.Ctx, []string{"--duration", "5", "--delay", "0", "--runs", "2", "--label", "baseline"}); err != nil {
		t.Fatal(err)
	}
	ss, err := ListSummaries(tc.Ctx)
	if err != nil || len(ss) != 2 {
		t.Fatalf("summaries = %d %v", len(ss), err)
	}
	s := ss[0]
	if s.Metrics.Frames != 3000 || s.Group == "" || s.Telemetry == nil || s.Telemetry.CPUEffMHzAvg != 4200 || !strings.Contains(s.Telemetry.CPUTemp, "kernel driver") {
		t.Errorf("summary = %+v telemetry=%+v", s, s.Telemetry)
	}
	if s.Metrics.Bottleneck != "CPU-bound" {
		t.Errorf("bottleneck = %s", s.Metrics.Bottleneck)
	}
	dir, _ := sessionDir(tc.Ctx, s.ID)
	for _, f := range []string{"presentmon.csv", "summary.json", "telemetry.csv"} {
		if !fileExists(filepath.Join(dir, f)) {
			t.Errorf("%s missing", f)
		}
	}
	tc.SetJSON(true)
	tc.Stdout.Reset()
	if err := runShow(tc.Ctx, []string{s.ID}); err != nil {
		t.Fatal(err)
	}
	var back Summary
	if err := json.Unmarshal(tc.Stdout.Bytes(), &back); err != nil || back.Metrics.Frames != 3000 {
		t.Errorf("show json: %v", err)
	}
	tc.Stdout.Reset()
	if err := runCompare(tc.Ctx, []string{ss[1].ID, ss[0].ID}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tc.Stdout.String(), `"verdict": "noise"`) {
		t.Errorf("identical runs must compare as noise: %s", tc.Stdout.String())
	}
	out := t.TempDir()
	if err := runExport(tc.Ctx, []string{s.ID, "--to", out}); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(out, s.ID+"-presentmon.csv")) {
		t.Error("export missing csv")
	}
	if err := runShow(tc.Ctx, []string{"nope"}); err == nil {
		t.Error("bad id must error")
	}
	if err := runCompare(tc.Ctx, []string{s.ID}); !errors.Is(err, cli.ErrUsage) {
		t.Error("compare needs 2 ids")
	}
}

func TestImport(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	if err := runImport(tc.Ctx, []string{"testdata/SYNTHETIC-presentmon-2.6.1-default.csv", "--label", "old"}); err != nil {
		t.Fatal(err)
	}
	ss, _ := ListSummaries(tc.Ctx)
	if len(ss) != 1 || ss[0].Source != "import" || ss[0].Process != "cs2.exe" || ss[0].Metrics.Frames != 4 || len(ss[0].Notes) == 0 {
		t.Errorf("import = %+v", ss)
	}
	if err := runImport(tc.Ctx, []string{"testdata/missing.csv"}); err == nil {
		t.Error("missing file must error")
	}
}

func TestStartStop(t *testing.T) {
	tc := setupRun(t)
	tc.Elevated = true
	tc.Runner.Responses["ps:Start-Process"] = core.FakeResponse{Out: "31337\r\n"}
	if err := runStart(tc.Ctx, []string{"--label", "manual"}); err != nil {
		t.Fatal(err)
	}
	if err := runStart(tc.Ctx, nil); err == nil {
		t.Error("second start must be refused")
	}
	var a ActiveSession
	b, _ := os.ReadFile(activeFile(tc.Ctx))
	json.Unmarshal(b, &a)
	if a.PID != 31337 || !strings.HasSuffix(a.CSV, "presentmon.csv") {
		t.Fatalf("active = %+v", a)
	}
	// The PowerShell script quotes every argument.
	last := tc.Runner.Calls[len(tc.Runner.Calls)-1]
	if !strings.Contains(last, "'--session_name','CS2Optimizer'") || !strings.Contains(last, "-WindowStyle Hidden") {
		t.Errorf("script = %s", last)
	}
	presentMonRunner(tc.Ctx, "", []string{"--output_file", a.CSV})
	tc.Runner.Responses[a.Exe+" --terminate_existing_session --session_name CS2Optimizer"] = core.FakeResponse{}
	if err := runStop(tc.Ctx, nil); err != nil {
		t.Fatal(err)
	}
	if fileExists(activeFile(tc.Ctx)) {
		t.Error("active state not cleared")
	}
	s, err := LoadSummary(tc.Ctx, a.ID)
	if err != nil || s.Source != "presentmon-manual" || s.Metrics.Frames != 3000 {
		t.Errorf("stop summary = %+v %v", s, err)
	}
	if err := runStop(tc.Ctx, nil); err == nil {
		t.Error("stop without active capture must error")
	}
}

func TestFetchRejectsHashMismatch(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	old := download
	defer func() { download = old }()
	download = func(_ context.Context, url string, w io.Writer) error {
		if url != PresentMonURL {
			t.Errorf("url = %s", url)
		}
		_, err := w.Write([]byte("tampered binary"))
		return err
	}
	if _, err := Fetch(tc.Ctx); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("err = %v", err)
	}
	if m, _ := filepath.Glob(filepath.Join(tc.Paths.Data, "tools", "*")); len(m) != 0 {
		t.Errorf("rejected download left files: %v", m)
	}
	download = func(context.Context, string, io.Writer) error { return errors.New("offline") }
	if _, err := Fetch(tc.Ctx); err == nil {
		t.Error("network error must propagate")
	}
	// tools fetch refuses without confirmation in non-interactive mode.
	if err := runToolsFetch(tc.Ctx, nil); !errors.Is(err, cli.ErrCancelled) {
		t.Errorf("err = %v", err)
	}
}

func TestLocateOrder(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	oldPath := pathEnv
	defer func() { pathEnv = oldPath }()
	pdir := t.TempDir()
	os.WriteFile(filepath.Join(pdir, "PresentMon.exe"), []byte("x"), 0o644)
	pathEnv = func() string { return pdir }
	if p, src, err := Locate(tc.Ctx); err != nil || src != "PATH" || !strings.HasSuffix(p, "PresentMon.exe") {
		t.Errorf("PATH locate = %s %s %v", p, src, err)
	}
	tc.Cfg.PresentMonPath = filepath.Join(pdir, "missing.exe")
	if _, _, err := Locate(tc.Ctx); err == nil {
		t.Error("bad config path must error")
	}
	tc.Cfg.PresentMonPath = ""
	pathEnv = func() string { return "" }
	if _, _, err := Locate(tc.Ctx); !errors.Is(err, ErrNoPresentMon) {
		t.Errorf("err = %v", err)
	}
}

func TestNaNSafeJSON(t *testing.T) {
	b, err := json.Marshal(Metrics{AvgFPS: math.NaN(), P1FPS: 1})
	if err != nil || !strings.Contains(string(b), `"avgFps":null`) {
		t.Errorf("json = %s %v", b, err)
	}
	if _, err := json.Marshal(SummarizeTelemetry(nil)); err != nil {
		t.Errorf("empty telemetry json: %v", err)
	}
}

func TestTamperedPresentMonRefused(t *testing.T) {
	tc := setupRun(t)
	tc.Elevated = true
	ran := false
	presentMonRunner = func(*cli.Ctx, string, []string) error { ran = true; return nil }
	os.WriteFile(filepath.Join(tc.Paths.Data, "tools", PresentMonFile), []byte("replaced by malware"), 0o644)
	if err := runBenchmark(tc.Ctx, []string{"--duration", "5", "--no-telemetry"}); err == nil || !strings.Contains(err.Error(), "refusing to run") {
		t.Fatalf("err = %v", err)
	}
	if ran {
		t.Error("tampered binary was executed")
	}
	// Unpinned sources run with an explicit "not hash-verified" note.
	note, err := verifyBeforeRun(`C:\tools\PresentMon.exe`, "PATH")
	if err != nil || !strings.Contains(note, "not hash-verified") {
		t.Errorf("note=%q err=%v", note, err)
	}
}

func TestNoTelemetryFlag(t *testing.T) {
	tc := setupRun(t)
	tc.Elevated = true
	if err := runBenchmark(tc.Ctx, []string{"--duration", "5", "--delay", "0", "--no-telemetry"}); err != nil {
		t.Fatal(err)
	}
	ss, _ := ListSummaries(tc.Ctx)
	if len(ss) != 1 || ss[0].Telemetry != nil || !strings.Contains(strings.Join(ss[0].Notes, " "), "--no-telemetry") {
		t.Errorf("summary = %+v", ss)
	}
}

func TestSamplerStreamsGPUOnce(t *testing.T) {
	tc := setupRun(t)
	help, _ := os.ReadFile("../gpu/testdata/help-query-gpu-621.47.txt")
	tc.Runner.Responses[gpu.SMIExe+" --help-query-gpu"] = core.FakeResponse{Out: string(help)}
	row := "2026/12/16 10:43:02.387, 0, 00000000:01:00.0, NVIDIA GeForce RTX 3070, 621.47, P0, 55, 40, 68, 1935, 1935, 7000, 2100, 7001, 150.0, 151.0, 220.00, 220.00, 100.00, 240.00, 3100, 8192, 55, 0x0, Not Active, Not Active, Not Active, Not Active, Not Active, Not Active, Not Active, Not Active, Not Active\n"
	tc.Runner.Responses[gpu.SMIExe+" --query-gpu=*"] = core.FakeResponse{Out: row + row + "2026/12/16 10:43:04.387, 0, 0000"} // truncated last row
	s := startSampler(tc.Ctx, 100*time.Millisecond)
	time.Sleep(250 * time.Millisecond)
	pts := s.Stop()
	n := 0
	for _, c := range tc.Runner.Calls {
		if strings.Contains(c, "--query-gpu=") {
			n++
			if !strings.Contains(c, "-lms 100") {
				t.Errorf("expected one streaming process: %s", c)
			}
		}
	}
	sum := SummarizeTelemetry(pts)
	if n != 1 || sum.GPUClockAvg != 1935 || sum.GPUUtilAvg != 55 {
		t.Errorf("nvidia-smi calls=%d summary=%+v", n, sum)
	}
}
