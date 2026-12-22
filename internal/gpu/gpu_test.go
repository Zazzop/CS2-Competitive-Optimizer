package gpu

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/hw"
	"github.com/Zazzop/cs2opt/internal/journal"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// SYNTHETIC line in sampleOrder built from values of the real T1000 capture,
// with RTX 3070-like load values (labelled synthetic).
const synthLoaded = "2026/12/16 10:43:02.387, 0, 00000000:01:00.0, NVIDIA GeForce RTX 3070, 621.47, P0, 97, 40, 68, 1935, 1935, 7000, 2100, 7001, 205.30, 210.10, 220.00, 220.00, 100.00, 240.00, 3100, 8192, 55, 0x0000000000000004, Not Active, Active, Not Active, Not Active, Not Active, Not Active, Not Active, Not Active, Not Active\n"

func newCtx(t *testing.T) *cli.TestCtx {
	t.Helper()
	ResetProbe()
	hw.ResetCache()
	oldLibs, oldExe := steamLibsFunc, cs2ExeFunc
	steamLibsFunc = func(*cli.Ctx) []string { return nil }
	cs2ExeFunc = func(*cli.Ctx) string { return "" }
	restoreMS := hw.SetModernStandbyProbe(func() (bool, error) { return false, nil })
	t.Cleanup(func() { ResetProbe(); hw.ResetCache(); steamLibsFunc, cs2ExeFunc = oldLibs, oldExe; restoreMS() })
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Runner.Responses[SMIExe+" --help-query-gpu"] = core.FakeResponse{Out: fixture(t, "help-query-gpu-621.47.txt")}
	tc.Runner.Responses[SMIExe+" --query-gpu=*"] = core.FakeResponse{Out: synthLoaded}
	return tc
}

func TestParseHelpQuery(t *testing.T) {
	m := ParseHelpQuery(fixture(t, "help-query-gpu-621.47.txt"))
	for _, f := range []string{"kmd_version", "driver_version", "clocks.gr", "clocks.current.graphics", "clocks_event_reasons.active",
		"clocks_throttle_reasons.active", "power.default_limit", "temperature.gpu", "name", "gpu_name"} {
		if !m[f] {
			t.Errorf("field %s missing", f)
		}
	}
	for k := range m {
		if strings.Contains(k, "volt") {
			t.Errorf("unexpected voltage field %s", k)
		}
	}
}

func TestNewSMIResolvesNewestNames(t *testing.T) {
	tc := newCtx(t)
	smi, err := NewSMI(tc.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	arg, used := smi.QueryArgs(sampleOrder)
	if !strings.Contains(arg, "kmd_version") || strings.Contains(arg, "driver_version") || !strings.Contains(arg, "clocks_event_reasons.active") {
		t.Errorf("arg = %s", arg)
	}
	if len(used) != len(sampleOrder) {
		t.Errorf("used %d of %d fields", len(used), len(sampleOrder))
	}
	// Old driver: only driver_version / clocks_throttle_reasons.* known.
	ResetProbe()
	old := "\"driver_version\"\n\"name\"\n\"clocks_throttle_reasons.active\"\n\"clocks.gr\"\n"
	tc.Runner.Responses[SMIExe+" --help-query-gpu"] = core.FakeResponse{Out: old}
	smi, _ = NewSMI(tc.Ctx)
	arg, used = smi.QueryArgs(sampleOrder)
	if arg != "--query-gpu=name,driver_version,clocks.gr,clocks_throttle_reasons.active" || len(used) != 4 {
		t.Errorf("old-driver arg = %s used=%v", arg, used)
	}
}

func TestNoNVSMI(t *testing.T) {
	ResetProbe()
	defer ResetProbe()
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	if _, err := NewSMI(tc.Ctx); !errors.Is(err, ErrNoNVSMI) {
		t.Errorf("err = %v", err)
	}
}

func TestParseSamplesRealCapture(t *testing.T) {
	// Real capture order (see testdata/query-t1000.csv).
	used := []string{"timestamp", "index", "bus", "name", "driver", "driver2", "pstate", "util", "memutil", "temp", "clock", "clocksm", "clockmem",
		"maxclock", "maxmem", "power", "powerinst", "limit", "deflimit", "minlimit", "maxlimit", "memused", "memtotal", "fan", "reasons",
		"r.idle", "r.swpower", "r.hwslow", "r.hwthermal", "r.swthermal", "r.powerbrake"}
	ss, err := ParseSamples(fixture(t, "query-t1000.csv"), used, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s := ss[0]
	if s.Name != "Quadro T1000 with Max-Q Design" || s.PState != "P8" || s.TempC != 50.9 || s.ClockMHz != 300 || s.DefLimitW != 35 || s.MaxClockMHz != 1530 {
		t.Errorf("sample = %+v", s)
	}
	if !math.IsNaN(s.FanPct) {
		t.Errorf("fan [N/A] must be NaN, got %v", s.FanPct)
	}
	if !s.Reasons["gpu_idle"] || len(s.ActiveReasons()) != 0 {
		t.Errorf("reasons = %v active=%v", s.Reasons, s.ActiveReasons())
	}
}

func TestParseSamplesErrors(t *testing.T) {
	if _, err := ParseSamples("", []string{"name"}, time.Now()); err == nil {
		t.Error("empty must error")
	}
	if _, err := ParseSamples(fixture(t, "query-invalid-field.txt"), []string{"name", "x"}, time.Now()); err == nil {
		t.Error("invalid field message must error")
	}
	if _, err := ParseSamples("a, b, c\n", []string{"name"}, time.Now()); err == nil {
		t.Error("column mismatch must error")
	}
}

func TestParseClockList(t *testing.T) {
	got := ParseClockList(fixture(t, "supported-clocks-t1000.csv"))
	if len(got) == 0 || got[0] != 300 {
		t.Fatalf("clocks = %v", got[:min(3, len(got))])
	}
	for i := 1; i < len(got); i++ {
		if got[i] <= got[i-1] {
			t.Fatal("not sorted/unique")
		}
	}
}

func TestProductsAndDriverLookup(t *testing.T) {
	ps, err := ParseProducts([]byte(fixture(t, "nvidia-series.xml")), []byte(fixture(t, "nvidia-products.xml")))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		laptop bool
		psid   int
		pfid   int
	}{
		{"NVIDIA GeForce RTX 3070", false, 120, 933},
		{"NVIDIA GeForce RTX 3070 Laptop GPU", true, 123, 939},
		{"NVIDIA GeForce RTX 3070", true, 123, 939}, // laptop without suffix in name
		{"NVIDIA GeForce RTX 4090", false, 127, 995},
		{"NVIDIA GeForce RTX 5070", false, 131, 1070},
		{"NVIDIA Quadro T1000 with Max-Q Design", true, 74, 909},
		{"NVIDIA GeForce GTX 1080", false, 101, 815},
	}
	for _, c := range cases {
		p, ok := MatchProduct(ps, c.name, c.laptop)
		if !ok || p.PSID != c.psid || p.PFID != c.pfid {
			t.Errorf("%s laptop=%v -> %+v ok=%v", c.name, c.laptop, p, ok)
		}
	}
	if _, ok := MatchProduct(ps, "NVIDIA GeForce RTX 9999", false); ok {
		t.Error("unknown GPU must not match")
	}
	d, err := ParseDriverLookup([]byte(fixture(t, "nvidia-driver-lookup-120-933.json")))
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != "621.47" || d.Name != "GeForce Game Ready Driver" || !d.WHQL || !strings.HasPrefix(d.DownloadURL, "https://") {
		t.Errorf("driver = %+v", d)
	}
	if _, err := ParseDriverLookup([]byte(`{"Success":"0"}`)); err == nil {
		t.Error("failed lookup must error")
	}
}

func TestCompareVersions(t *testing.T) {
	if CompareVersions("610.12", "621.47") != -1 || CompareVersions("621.47", "621.47") != 0 || CompareVersions("621.50", "621.47") != 1 {
		t.Error("compare")
	}
}

func desktopCtx(t *testing.T) *cli.TestCtx {
	tc := newCtx(t)
	tc.Runner.Responses["ps:Win32_PhysicalMemory"] = core.FakeResponse{Out: fixture(t, "SYNTHETIC-detect-desktop-5700x3d.json")}
	return tc
}

func TestCheckDriversWithFakeHTTP(t *testing.T) {
	tc := desktopCtx(t)
	old := HTTPGet
	defer func() { HTTPGet = old }()
	var urls []string
	HTTPGet = func(_ context.Context, u string) ([]byte, error) {
		urls = append(urls, u)
		switch {
		case strings.HasSuffix(u, "TypeID=2"):
			return []byte(fixture(t, "nvidia-series.xml")), nil
		case strings.HasSuffix(u, "TypeID=3"):
			return []byte(fixture(t, "nvidia-products.xml")), nil
		case strings.Contains(u, "AjaxDriverService"):
			if !strings.Contains(u, "psid=120") || !strings.Contains(u, "pfid=933") || !strings.Contains(u, "osID=135") {
				t.Errorf("lookup url = %s", u)
			}
			return []byte(strings.Replace(fixture(t, "nvidia-driver-lookup-120-933.json"), `"Version" : "621.47"`, `"Version" : "630.10"`, 1)), nil
		}
		return nil, errors.New("unexpected url")
	}
	in, err := hw.Detect(tc.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	rep := CheckDrivers(tc.Ctx, in, true)
	if len(rep.GPUs) != 1 || rep.GPUs[0].Status != "outdated" || rep.GPUs[0].Installed != "621.47" || rep.GPUs[0].Latest.Version != "630.10" {
		t.Fatalf("report = %+v", rep.GPUs)
	}
	// An older driver that has its security fixes is information, not advice.
	fs, err := DriverFindings(tc.Ctx)
	if err != nil || len(fs) != 1 || fs[0].Severity != "info" || !strings.Contains(fs[0].Detail, "no proven gain") {
		t.Errorf("finding for a patched older driver = %+v %v", fs, err)
	}
	// Second check uses the on-disk XML cache (only the driver lookup is fetched).
	urls = nil
	CheckDrivers(tc.Ctx, in, true)
	if len(urls) != 1 {
		t.Errorf("expected cached product lists, fetched %v", urls)
	}
	// Network failure: report the official page instead of failing.
	HTTPGet = func(context.Context, string) ([]byte, error) { return nil, errors.New("offline") }
	os.RemoveAll(filepath.Join(tc.Paths.Data, "cache"))
	rep = CheckDrivers(tc.Ctx, in, true)
	if rep.GPUs[0].Status != "unknown" || rep.GPUs[0].Page != NVIDIADriverPage || rep.GPUs[0].Error == "" {
		t.Errorf("offline report = %+v", rep.GPUs[0])
	}
}

func TestBuildProfiles(t *testing.T) {
	ps := BuildProfiles("00000000:01:00.0", 1935, []int{210, 1500, 1740, 1875, 1890, 1905, 1935}, 220, 100, 240)
	if len(ps) != 3 {
		t.Fatal(len(ps))
	}
	cons, bal, perf := ps[0], ps[1], ps[2]
	// 0.90*1935 = 1741.5 -> snapped down to supported 1740; 0.8*220 = 176 W.
	if cons.LockMinMHz != 210 || cons.LockMaxMHz != 1740 || cons.PowerW != 176 {
		t.Errorf("conservative = %+v", cons)
	}
	// 0.97*1935 = 1876.95 -> 1875; 0.9*220 = 198 W.
	if bal.LockMaxMHz != 1875 || bal.PowerW != 198 {
		t.Errorf("balanced = %+v", bal)
	}
	if !perf.Reset || perf.PowerW != 220 || !strings.Contains(perf.Commands[0], "-rgc") {
		t.Errorf("performance = %+v", perf)
	}
	if cons.LockMinMHz == cons.LockMaxMHz {
		t.Error("min must never equal max")
	}
	// Power clamp to min limit.
	low := BuildProfiles("00000000:01:00.0", 1000, nil, 100, 90, 120)
	if low[0].PowerW != 90 || low[0].LockMinMHz != 210 {
		t.Errorf("clamped = %+v", low[0])
	}
	if !strings.Contains(cons.Expect, "UNVERIFIED") {
		t.Error("expected-effect text must be labelled as an estimate")
	}
}

func TestUndervoltRecommendNeedsLoad(t *testing.T) {
	tc := desktopCtx(t)
	idle := strings.Replace(synthLoaded, ", P0, 97,", ", P8, 3,", 1)
	tc.Runner.Responses[SMIExe+" --query-gpu=*"] = core.FakeResponse{Out: idle}
	if _, err := recommendProfiles(tc.Ctx, 0, 300*time.Millisecond, 0); err == nil || !strings.Contains(err.Error(), "no GPU load") {
		t.Errorf("err = %v", err)
	}
	tc.Runner.Responses[SMIExe+" -i 00000000:01:00.0 --query-supported-clocks=gr --format=csv,noheader,nounits"] = core.FakeResponse{Out: "1935\n1905\n210\n"}
	p, err := recommendProfiles(tc.Ctx, 0, 0, 1935)
	if err != nil {
		t.Fatal(err)
	}
	if p.SustainedMHz != 1935 || len(p.Profiles) != 3 || !strings.Contains(strings.Join(p.Notes, " "), "RTX 3070") {
		t.Errorf("plan = %+v", p)
	}
}

func TestUndervoltApplyPreviewAdminAndRollback(t *testing.T) {
	tc := desktopCtx(t)
	bus := "00000000:01:00.0"
	tc.Runner.Responses[SMIExe+" -i "+bus+" --query-supported-clocks=gr --format=csv,noheader,nounits"] = core.FakeResponse{Out: "210\n1740\n1875\n1935\n"}
	// Preview: nothing written.
	if err := applyProfile(tc.Ctx, 0, "balanced", 0, 1935); err != nil {
		t.Fatal(err)
	}
	for _, call := range tc.Runner.Calls {
		if strings.Contains(call, "-lgc") || strings.Contains(call, " -pl ") {
			t.Fatalf("preview executed a write: %s", call)
		}
	}
	// --apply without admin.
	tc.Opts.Apply, tc.Opts.Yes = true, true
	if err := applyProfile(tc.Ctx, 0, "balanced", 0, 1935); !errors.Is(err, cli.ErrNeedAdmin) {
		t.Fatalf("err = %v", err)
	}
	// Elevated apply: -lgc, -pl, verify (fake query returns 198 W after write).
	tc.Elevated = true
	tc.Runner.Responses[SMIExe+" -i "+bus+" -lgc 210,1875"] = core.FakeResponse{Out: "GPU clocks set to \"(gpcclkMin 210, gpcclkMax 1875)\" for GPU " + bus + "\nAll done."}
	tc.Runner.Responses[SMIExe+" -i "+bus+" -pl 198.00"] = core.FakeResponse{Out: "Power limit for GPU " + bus + " was set to 198.00 W from 220.00 W.\nAll done."}
	after := strings.Replace(synthLoaded, ", 220.00, 220.00, 100.00", ", 198.00, 220.00, 100.00", 1)
	tc.Runner.Responses[SMIExe+" --query-gpu=*"] = core.FakeResponse{Out: after}
	// Recommend reads current limit from the same response; current = 198 now, so
	// use a before-state of 220 by applying with the stock response first.
	tc.Runner.Responses[SMIExe+" --query-gpu=*"] = core.FakeResponse{Out: synthLoaded}
	err := func() error {
		// swap the response to the post-write state right after the -pl call
		return applyWithSwap(tc, after)
	}()
	if err != nil {
		t.Fatal(err)
	}
	st, err := journal.Open(filepath.Join(tc.Paths.State, "journal"), journal.Env{Run: tc.Runner, Reg: tc.FReg}, true)
	if err != nil {
		t.Fatal(err)
	}
	sessions, _ := st.Sessions()
	if len(sessions) != 1 || sessions[0].Entries[0].Kind != KindNVClocks {
		t.Fatalf("sessions = %+v", sessions)
	}
	tc.Runner.Responses[SMIExe+" -i "+bus+" -rgc"] = core.FakeResponse{Out: "All done."}
	tc.Runner.Responses[SMIExe+" -i "+bus+" -pl 220.00"] = core.FakeResponse{Out: "All done."}
	res := sessions[0].Rollback(context.Background())
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("rollback = %+v", res)
	}
	last := strings.Join(tc.Runner.Calls[len(tc.Runner.Calls)-2:], " | ")
	if !strings.Contains(last, "-rgc") || !strings.Contains(last, "-pl 220.00") {
		t.Errorf("rollback calls = %s", last)
	}
}

// applyWithSwap applies the balanced profile and switches the fake query
// output to the post-write state once -pl has run (verification step).
func applyWithSwap(tc *cli.TestCtx, after string) error {
	r := &swapRunner{FakeRunner: tc.Runner, after: after}
	tc.Run = r
	defer func() { tc.Run = tc.Runner }()
	return applyProfile(tc.Ctx, 0, "balanced", 0, 1935)
}

type swapRunner struct {
	*core.FakeRunner
	after string
}

func (s *swapRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := s.FakeRunner.Run(ctx, name, args...)
	if len(args) >= 3 && args[2] == "-pl" {
		s.FakeRunner.Responses[SMIExe+" --query-gpu=*"] = core.FakeResponse{Out: s.after}
	}
	return out, err
}

func TestUndervoltRefusesLaptopAndBadProfile(t *testing.T) {
	tc := newCtx(t)
	tc.Runner.Responses["ps:Win32_PhysicalMemory"] = core.FakeResponse{Out: fixture(t, "../../hw/testdata/detect-laptop-t1000.json")}
	if err := applyProfile(tc.Ctx, 0, "balanced", 0, 1500); err == nil || !strings.Contains(err.Error(), "laptop") {
		t.Errorf("err = %v", err)
	}
	if err := applyProfile(tc.Ctx, 0, "turbo", 0, 1500); !errors.Is(err, cli.ErrUsage) {
		t.Errorf("err = %v", err)
	}
}

func TestNVClocksHandlerValidate(t *testing.T) {
	h := nvClocksHandler{}
	bad := &journal.Entry{Before: []byte(`{"bus":"x; rm -rf","prevLimitW":200}`)}
	if h.Validate(bad) == nil {
		t.Error("bad bus must be rejected")
	}
	bad2 := &journal.Entry{Before: []byte(`{"bus":"00000000:01:00.0","prevLimitW":99999}`)}
	if h.Validate(bad2) == nil {
		t.Error("absurd watts must be rejected")
	}
	ok := &journal.Entry{Before: []byte(`{"bus":"00000000:01:00.0","prevLimitW":220}`)}
	if err := h.Validate(ok); err != nil {
		t.Error(err)
	}
}

func TestAnalyzeStability(t *testing.T) {
	mk := func(util, clk, temp float64, reasons ...string) Sample {
		s := Sample{Util: util, ClockMHz: clk, TempC: temp, Reasons: map[string]bool{}}
		for _, r := range reasons {
			s.Reasons[r] = true
		}
		return s
	}
	var ss []Sample
	for i := 0; i < 20; i++ {
		ss = append(ss, mk(95, 1900, 70))
	}
	r := AnalyzeStability(ss, nil)
	if r.ClockDrops != 0 || !strings.Contains(r.Verdict, "NOT proof") || r.MaxTempC != 70 {
		t.Errorf("clean run = %+v", r)
	}
	ss = append(ss, mk(95, 1200, 88, "hw_thermal_slowdown"))
	r = AnalyzeStability(ss, []DriverEvent{{Provider: "Display", ID: 4101}})
	if r.ClockDrops != 1 || !strings.Contains(r.Verdict, "UNSTABLE") || !strings.Contains(r.Verdict, "thermal") {
		t.Errorf("bad run = %+v", r)
	}
}

func TestPrefMerge(t *testing.T) {
	s := "AutoHDREnable=1;VRROptimizeEnable=0;"
	got := MergePref(s, "SwapEffectUpgradeEnable", "1")
	if got != "AutoHDREnable=1;VRROptimizeEnable=0;SwapEffectUpgradeEnable=1;" {
		t.Errorf("merge = %s", got)
	}
	got = MergePref("SwapEffectUpgradeEnable=0;AutoHDREnable=1;", "swapeffectupgradeenable", "1")
	if got != "SwapEffectUpgradeEnable=1;AutoHDREnable=1;" {
		t.Errorf("replace = %s", got)
	}
	if MergePref("", "GpuPreference", "2") != "GpuPreference=2;" {
		t.Error("empty merge")
	}
	if v, ok := GetPref("GpuPreference=2;", "gpupreference"); !ok || v != "2" {
		t.Error("get")
	}
}

func TestHAGSPreviewApplyRollback(t *testing.T) {
	tc := newCtx(t)
	tc.FReg.Set("HKLM", hagsKey, hagsValue, core.Dword(1))
	if err := runHAGS(tc.Ctx, []string{"--enable"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc.FReg.Get("HKLM", hagsKey, hagsValue); v.Num != 1 {
		t.Fatal("preview wrote the registry")
	}
	tc.Opts.Apply, tc.Opts.Yes = true, true
	if err := runHAGS(tc.Ctx, []string{"--enable"}); !errors.Is(err, cli.ErrNeedAdmin) {
		t.Fatalf("err = %v", err)
	}
	tc.Elevated = true
	if err := runHAGS(tc.Ctx, []string{"--enable"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc.FReg.Get("HKLM", hagsKey, hagsValue); v.Num != 2 {
		t.Fatalf("HwSchMode = %v", v)
	}
	st, _ := tc.Journal()
	ss, _ := st.Sessions()
	if res := ss[0].Rollback(context.Background()); len(res) != 1 || !res[0].OK {
		t.Fatalf("rollback = %+v", res)
	}
	if v, _ := tc.FReg.Get("HKLM", hagsKey, hagsValue); v.Num != 1 {
		t.Fatalf("rollback did not restore: %v", v)
	}
	if err := runHAGS(tc.Ctx, []string{"--enable", "--disable"}); !errors.Is(err, cli.ErrUsage) {
		t.Error("exclusive flags")
	}
}

func TestGameModeNoOpWhenAlreadyOn(t *testing.T) {
	tc := newCtx(t)
	tc.FReg.Set("HKCU", gameBarKey, gameModeValue, core.Dword(1))
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	if err := runGameMode(tc.Ctx, []string{"--enable"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tc.Stderr.String()+tc.Stdout.String(), "nothing to change") {
		t.Errorf("expected no-op, out=%s", tc.Stdout.String())
	}
}

func TestWindowedOptMergeApply(t *testing.T) {
	tc := desktopCtx(t)
	tc.FReg.Set("HKCU", gpuPrefKey, globalPrefVal, core.String("AutoHDREnable=1;"))
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	if err := runHWAccel(tc.Ctx, []string{"--windowed-opt", "on"}); err != nil {
		t.Fatal(err)
	}
	v, _ := tc.FReg.Get("HKCU", gpuPrefKey, globalPrefVal)
	if v.Str != "AutoHDREnable=1;SwapEffectUpgradeEnable=1;" {
		t.Errorf("value = %q", v.Str)
	}
	// GPU preference refused on a single-GPU desktop.
	if err := runHWAccel(tc.Ctx, []string{"--gpu-pref", "high"}); err == nil {
		t.Error("gpu-pref on non-hybrid must be refused (or CS2 missing)")
	}
}

func TestReadWinGPUState(t *testing.T) {
	reg := core.NewFakeRegistry()
	exe := `D:\Steam\steamapps\common\Counter-Strike Global Offensive\game\bin\win64\cs2.exe`
	reg.Set("HKCU", gpuPrefKey, exe, core.String("GpuPreference=2;"))
	reg.Set("HKCU", gpuPrefKey, globalPrefVal, core.String("SwapEffectUpgradeEnable=0;"))
	st := ReadWinGPUState(reg, exe, true)
	if st.CS2GPUPref != "high" || st.WindowedOpt != "off" || st.HAGS != "os-default" {
		t.Errorf("state = %+v", st)
	}
	fs := Analyze(nil, nil, st)
	ids := map[string]advice.Severity{}
	for _, f := range fs {
		ids[f.ID] = f.Severity
	}
	if ids["gpu.hybrid-pref"] != "ok" || ids["gpu.windowed-opt"] != "info" {
		t.Errorf("findings = %v", ids)
	}
}

func TestPerProcessGPUAndUtil3D(t *testing.T) {
	s := map[string]float64{
		`\GPU Engine(*)\Utilization Percentage|pid_100_luid_0x0_0x1B88C_phys_0_eng_0_engtype_3D`:   40,
		`\GPU Engine(*)\Utilization Percentage|pid_100_luid_0x0_0x1B88C_phys_0_eng_5_engtype_Copy`: 2,
		`\GPU Engine(*)\Utilization Percentage|pid_200_luid_0x0_0x1B88C_phys_0_eng_0_engtype_3D`:   0.1,
		`\GPU Engine(*)\Utilization Percentage|pid_300_luid_0x0_0x1B8DA_phys_0_eng_0_engtype_3D`:   7,
	}
	ps := PerProcessGPU(s, []core.Proc{{PID: 100, Name: "cs2.exe"}, {PID: 300, Name: "chrome.exe"}})
	if len(ps) != 2 || ps[0].Name != "cs2.exe" || ps[0].Pct != 42 || ps[1].Name != "chrome.exe" {
		t.Errorf("per process = %+v", ps)
	}
	if u := Util3D(s); u != 42.1 {
		t.Errorf("util3d = %v", u)
	}
}

func TestShaderCacheClear(t *testing.T) {
	tc := newCtx(t)
	root := t.TempDir()
	local := filepath.Join(root, "Local")
	prof := filepath.Join(root, "prof")
	oldEnv, oldPL := envFunc, processLister
	defer func() { envFunc, processLister = oldEnv, oldPL }()
	envFunc = func(k string) string {
		return map[string]string{"LOCALAPPDATA": local, "USERPROFILE": prof}[k]
	}
	processLister = func() ([]core.Proc, error) { return nil, nil }
	dx := filepath.Join(local, "NVIDIA", "DXCache")
	os.MkdirAll(filepath.Join(dx, "sub"), 0o755)
	os.WriteFile(filepath.Join(dx, "a.nvph"), make([]byte, 1000), 0o644)
	os.WriteFile(filepath.Join(dx, "sub", "b.toc"), make([]byte, 24), 0o644)
	keep := filepath.Join(local, "NVIDIA", "keep.txt") // outside the cache dir
	os.WriteFile(keep, []byte("x"), 0o644)
	// Report only.
	if err := runShaderCache(tc.Ctx, nil); err != nil {
		t.Fatal(err)
	}
	// Preview clear: nothing deleted.
	if err := runShaderCache(tc.Ctx, []string{"--clear"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dx, "a.nvph")); err != nil {
		t.Fatal("preview deleted files")
	}
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	if err := runShaderCache(tc.Ctx, []string{"--clear"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dx, "a.nvph")); !os.IsNotExist(err) {
		t.Error("cache file not deleted")
	}
	if _, err := os.Stat(dx); err != nil {
		t.Error("cache directory itself must remain")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("file outside cache dir was deleted")
	}
	// Refused while CS2 runs.
	processLister = func() ([]core.Proc, error) { return []core.Proc{{PID: 1, Name: "CS2.EXE"}}, nil }
	if err := runShaderCache(tc.Ctx, []string{"--clear"}); err == nil {
		t.Error("clear must be refused while CS2 runs")
	}
	// Rollback of a cache clear explains instead of pretending.
	if err := (shaderCacheHandler{}).Revert(context.Background(), journal.Env{}, &journal.Entry{}); err == nil || !strings.Contains(err.Error(), "rebuild") {
		t.Errorf("revert = %v", err)
	}
}

func TestSummarize(t *testing.T) {
	ss := []Sample{
		{ClockMHz: 1800, PowerW: 150, TempC: 60, Util: 90, MemClockMHz: 7000, FanPct: math.NaN(), PState: "P0", Reasons: map[string]bool{"sw_power_cap": true}},
		{ClockMHz: 1900, PowerW: 160, TempC: 62, Util: 95, MemClockMHz: 7000, FanPct: math.NaN(), PState: "P0"},
		{ClockMHz: 300, PowerW: 20, TempC: 45, Util: 1, MemClockMHz: 405, FanPct: math.NaN(), PState: "P8", Reasons: map[string]bool{"gpu_idle": true}},
	}
	st, ps, rs := Summarize(ss)
	if st[0].Metric != "clock_mhz" || st[0].Min != 300 || st[0].Max != 1900 || st[0].Median != 1800 {
		t.Errorf("stats = %+v", st[0])
	}
	for _, s := range st {
		if s.Metric == "fan_pct" {
			t.Error("all-NaN metric must be skipped")
		}
	}
	if ps[0].Name != "P0" || math.Abs(ps[0].Pct-66.67) > 0.1 || len(rs) != 1 || rs[0].Name != "sw_power_cap" {
		t.Errorf("pstates=%v reasons=%v", ps, rs)
	}
}

func TestTelemetryCommandCSV(t *testing.T) {
	tc := newCtx(t)
	tc.Opts.Out = filepath.Join(t.TempDir(), "t.csv")
	if err := runTelemetry(tc.Ctx, []string{"--interval", "100ms", "--duration", "250ms"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(tc.Opts.Out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "NVIDIA GeForce RTX 3070") || !strings.Contains(string(b), "sw_power_cap") {
		t.Errorf("csv = %s", b)
	}
}

// Fixed versions from NVIDIA bulletin 5861 (September 2026).
func TestNVIDIAPatched(t *testing.T) {
	for v, want := range map[string]bool{
		"621.47": true, "617.42": true, "616.56": true, "616.55": false, "615.10": false,
		"610.88": true, "612.00": true, "610.60": false, "596.86": false,
		"582.78": true, "582.16": false, "566.36": false, "": false,
	} {
		if got := NVIDIAPatched(v); got != want {
			t.Errorf("NVIDIAPatched(%q) = %v, want %v", v, got, want)
		}
	}
	if a := olderDriverAdvice("566.36"); !strings.Contains(a, "security") || !strings.Contains(a, "update") {
		t.Error(a)
	}
}
