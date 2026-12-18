package display

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

type fakeAPI struct {
	ds  []Display
	err error
}

func (f fakeAPI) Displays() ([]Display, error)     { return f.ds, f.err }
func (f fakeAPI) DDCProbe(Display) (string, error) { return "DDC/CI responds (brightness 80/100)", nil }

func modes(w, h int, rates ...int) []Mode {
	var m []Mode
	for _, r := range rates {
		m = append(m, Mode{Width: w, Height: h, RefreshHz: r, BitsPerPixel: 32})
	}
	return m
}

// SYNTHETIC: a ZOWIE XL2546K (1920x1080 @ 240) running 1280x960 @ 144.
func zowie() Display {
	ms := append(modes(1920, 1080, 60, 120, 144, 240), modes(1280, 960, 60, 100, 144, 240)...)
	ms = append(ms, modes(1024, 768, 60, 144)...)
	return Display{Device: `\\.\DISPLAY1`, Adapter: "NVIDIA GeForce RTX 3070", MonitorName: "Generic PnP Monitor",
		MonitorID: `MONITOR\BNQ7F64\{4d36e96e-e325-11ce-bfc1-08002be10318}\0001`, Primary: true,
		Current: Mode{Width: 1280, Height: 960, RefreshHz: 144}, Modes: ms, DPI: 96}
}

func TestAnalyzeZowieBelowMax(t *testing.T) {
	d := zowie()
	Attach([]Display{d}, nil)
	a := Analyze(d)
	if !a.BelowMax || a.MaxAtCurrent != 240 || a.MaxAnyHz != 240 || a.Native.Width != 1920 {
		t.Errorf("analysis = %+v", a)
	}
	d.Model, d.Maker = "ZOWIE XL LCD", "BNQ"
	a = Analyze(d)
	if !a.Zowie || len(a.Notes) < 2 || !strings.Contains(strings.Join(a.Notes, " "), "DyAc") || !strings.Contains(strings.Join(a.Notes, " "), "GPU scaling") {
		t.Errorf("notes = %v", a.Notes)
	}
	fs := Evaluate(Report{Displays: []Analysis{a}})
	if fs[0].Severity != "warning" || fs[0].Expected != "240 Hz" {
		t.Errorf("findings = %+v", fs)
	}
	// 4:3 only offers 144 Hz at 1024x768 here -> note about other resolutions.
	d.Current = Mode{Width: 1024, Height: 768, RefreshHz: 144}
	a = Analyze(d)
	if a.BelowMax || a.MaxAtCurrent != 144 || !strings.Contains(strings.Join(a.Notes, " "), "only at other resolutions") {
		t.Errorf("1024x768 = %+v", a)
	}
}

func TestAttachRealWMIFixture(t *testing.T) {
	var ids []MonitorID
	b, _ := os.ReadFile("testdata/wmimonitorid-laptop.json")
	if err := core.DecodeJSONList(b, &ids); err != nil {
		t.Fatal(err)
	}
	ds := []Display{
		{Device: `\\.\DISPLAY1`, MonitorID: `MONITOR\LEN40BA\{4d36e96e-e325-11ce-bfc1-08002be10318}\0000`, DPI: 144},
		{Device: `\\.\DISPLAY2`, MonitorID: `MONITOR\DELD0D9\{4d36e96e-e325-11ce-bfc1-08002be10318}\0001`, DPI: 96},
	}
	Attach(ds, ids)
	if ds[1].Model != "DELL P2419H" || ds[1].Maker != "DEL" || ds[1].Year != 2020 || ds[1].ScalePct != 100 {
		t.Errorf("dell = %+v", ds[1])
	}
	if !strings.Contains(ds[0].Model, "no EDID name") || ds[0].ScalePct != 150 {
		t.Errorf("laptop panel = %+v", ds[0])
	}
}

func TestCommandAndMaxRefresh(t *testing.T) {
	old := api
	defer func() { api = old }()
	d := zowie()
	second := Display{Device: `\\.\DISPLAY2`, Current: Mode{Width: 1920, Height: 1080, RefreshHz: 60}, Modes: modes(1920, 1080, 60)}
	api = fakeAPI{ds: []Display{second, d}}
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Runner.Responses["ps:WmiMonitorID"] = core.FakeResponse{Out: `[{"Instance":"DISPLAY\\BNQ7F64\\5&1","Active":true,"Manufacturer":[66,78,81,0],"Product":[55,70,54,52],"Name":[90,79,87,73,69,32,88,76,32,76,67,68,0],"Year":2023}]`}
	tc.SetJSON(true)
	if err := runAnalyze(tc.Ctx, []string{"--ddc"}); err != nil {
		t.Fatal(err)
	}
	out := tc.Stdout.String()
	if !strings.Contains(out, `"model": "ZOWIE XL LCD"`) || !strings.Contains(out, `"zowieOrBenq": true`) || !strings.Contains(out, "DDC/CI responds") {
		t.Errorf("json = %s", out)
	}
	if hz, err := MaxRefresh(tc.Ctx); err != nil || hz != 240 {
		t.Errorf("MaxRefresh = %d %v (must use the primary display)", hz, err)
	}
	if hz, _ := MaxRefreshAt(tc.Ctx, 1024, 768); hz != 144 {
		t.Errorf("MaxRefreshAt = %d", hz)
	}
	if hz, _ := MaxRefreshAt(tc.Ctx, 800, 600); hz != 0 {
		t.Errorf("unsupported res = %d", hz)
	}
	api = fakeAPI{err: errors.New("no displays")}
	if _, err := MaxRefresh(tc.Ctx); err == nil {
		t.Error("error must propagate")
	}
	if err := runAnalyze(tc.Ctx, nil); err == nil {
		t.Error("analyze must fail without displays")
	}
}

func TestPnPCode(t *testing.T) {
	if PnPCode(`DISPLAY\DELD0D9\5&fd35b47&0&UID4353_0`) != "DELD0D9" || PnPCode(`MONITOR\BNQ7F64\{x}\0001`) != "BNQ7F64" || PnPCode("garbage") != "" {
		t.Error("pnp")
	}
}
