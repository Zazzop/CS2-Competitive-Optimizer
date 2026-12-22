package power

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/hw"
	"github.com/Zazzop/cs2opt/internal/journal"
)

func fx(t *testing.T, n string) string {
	b, err := os.ReadFile("testdata/" + n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseListEnglishAndTurkish(t *testing.T) {
	en := ParseList(fx(t, "powercfg-list-en.txt"))
	if len(en) != 1 || en[0].GUID != GUIDBalanced || !en[0].Active || en[0].Known != "Balanced" {
		t.Errorf("en = %+v", en)
	}
	tr := ParseList(fx(t, "powercfg-list-tr-synthetic.txt"))
	if len(tr) != 3 || !tr[0].Active || tr[1].Active || tr[1].GUID != GUIDHigh || tr[1].Name != "Yüksek performans" {
		t.Errorf("tr = %+v", tr)
	}
	if g := ParseGUID(fx(t, "powercfg-getactive-en.txt")); g != GUIDBalanced {
		t.Errorf("active = %s", g)
	}
	if ParseList("") != nil || ParseGUID("garbage") != "" {
		t.Error("empty/garbage")
	}
}

func ctx(t *testing.T, list string, s0 bool) *cli.TestCtx {
	t.Helper()
	old := modernStandby
	modernStandby = func() (bool, error) { return s0, nil }
	t.Cleanup(func() { modernStandby = old })
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Runner.Responses["powercfg.exe /list"] = core.FakeResponse{Out: list}
	tc.Runner.Responses["powercfg.exe /getactivescheme"] = core.FakeResponse{Out: "Power Scheme GUID: " + ParseList(list)[0].GUID + "  (x)"}
	return tc
}

func TestSetRefusedOnModernStandby(t *testing.T) {
	tc := ctx(t, fx(t, "powercfg-list-en.txt"), true)
	err := runSet(tc.Ctx, []string{"--plan", "high"})
	if err == nil || !strings.Contains(err.Error(), "Modern Standby") {
		t.Errorf("err = %v", err)
	}
	if err := runSet(tc.Ctx, []string{"--plan", "turbo"}); !errors.Is(err, cli.ErrUsage) {
		t.Errorf("err = %v", err)
	}
}

func TestSetHighPreviewAdminApplyRollback(t *testing.T) {
	tc := ctx(t, fx(t, "powercfg-list-tr-synthetic.txt"), false)
	if err := runSet(tc.Ctx, []string{"--plan", "high"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range tc.Runner.Calls {
		if strings.Contains(c, "/setactive") {
			t.Fatal("preview changed the plan")
		}
	}
	tc.Opts.Apply, tc.Opts.Yes = true, true
	if err := runSet(tc.Ctx, []string{"--plan", "high"}); !errors.Is(err, cli.ErrNeedAdmin) {
		t.Fatalf("err = %v", err)
	}
	tc.Elevated = true
	tc.Runner.Responses["powercfg.exe /setactive "+GUIDHigh] = core.FakeResponse{}
	tc.Runner.Responses["powercfg.exe /setactive "+GUIDBalanced] = core.FakeResponse{}
	if err := runSet(tc.Ctx, []string{"--plan", "high"}); err != nil {
		t.Fatal(err)
	}
	st, _ := tc.Journal()
	ss, _ := st.Sessions()
	if len(ss) != 1 {
		t.Fatal("no session")
	}
	res := ss[0].Rollback(context.Background())
	if len(res) != 1 || !res[0].OK || tc.Runner.Calls[len(tc.Runner.Calls)-1] != "powercfg.exe /setactive "+GUIDBalanced {
		t.Errorf("rollback = %+v calls=%v", res, tc.Runner.Calls)
	}
}

func TestSetUltimateDuplicatesAndRollbackDeletes(t *testing.T) {
	tc := ctx(t, fx(t, "powercfg-list-en.txt"), false)
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	newGUID := "11111111-2222-3333-4444-555555555555"
	tc.Runner.Responses["powercfg.exe /duplicatescheme "+GUIDUltimate] = core.FakeResponse{Out: "Power Scheme GUID: " + newGUID + "  (Ultimate Performance)"}
	tc.Runner.Responses["powercfg.exe /setactive "+newGUID] = core.FakeResponse{}
	tc.Runner.Responses["powercfg.exe /setactive "+GUIDBalanced] = core.FakeResponse{}
	tc.Runner.Responses["powercfg.exe /delete "+newGUID] = core.FakeResponse{}
	if err := runSet(tc.Ctx, []string{"--plan", "ultimate"}); err != nil {
		t.Fatal(err)
	}
	st, _ := tc.Journal()
	ss, _ := st.Sessions()
	res := ss[0].Rollback(context.Background())
	calls := strings.Join(tc.Runner.Calls, "\n")
	if !res[0].OK || !strings.Contains(calls, "/setactive "+GUIDBalanced) || !strings.HasSuffix(calls, "/delete "+newGUID) {
		t.Errorf("rollback=%+v calls=%s", res, calls)
	}
}

func TestAMDBalancedMissing(t *testing.T) {
	tc := ctx(t, fx(t, "powercfg-list-en.txt"), false)
	if err := runSet(tc.Ctx, []string{"--plan", "amd-balanced"}); err == nil || !strings.Contains(err.Error(), "no longer ship") {
		t.Errorf("err = %v", err)
	}
}

func TestNoOpWhenAlreadyActive(t *testing.T) {
	tc := ctx(t, fx(t, "powercfg-list-en.txt"), false)
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	if err := runSet(tc.Ctx, []string{"--plan", "balanced"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range tc.Runner.Calls {
		if strings.Contains(c, "/setactive") {
			t.Error("no-op must not call setactive")
		}
	}
}

func TestHandlerValidate(t *testing.T) {
	h := planHandler{}
	for _, bad := range []string{`{"prevActive":"x"}`, `{"prevActive":"` + GUIDBalanced + `","created":"` + GUIDHigh + `"}`} {
		if h.Validate(&journal.Entry{Before: []byte(bad)}) == nil {
			t.Errorf("must reject %s", bad)
		}
	}
	if err := h.Validate(&journal.Entry{Before: []byte(`{"prevActive":"` + GUIDBalanced + `"}`)}); err != nil {
		t.Error(err)
	}
}

func TestAnalyzeAndShowErrors(t *testing.T) {
	ms := true
	fs := Analyze(State{Active: GUIDBalanced, ActiveName: "Balanced", ModernStandby: &ms})
	if fs[0].Fix != "" || !strings.Contains(fs[0].Detail, "Best performance") {
		t.Errorf("s0 finding = %+v", fs[0])
	}
	fs = Analyze(State{Active: GUIDPowerSaver})
	if fs[0].Severity != "warning" {
		t.Errorf("power saver = %+v", fs[0])
	}
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	if err := runShow(tc.Ctx, nil); err == nil {
		t.Error("missing powercfg must error")
	}
}

// On a CPU with V-Cache on one of two CCDs the high plans need --force; other
// CPUs, and the way back to Balanced, are not affected.
func TestHighPlanGuardOnDualCCDX3D(t *testing.T) {
	const key = `HARDWARE\DESCRIPTION\System\CentralProcessor\0`
	for _, c := range []struct {
		cpu    string
		args   []string
		refuse bool
	}{
		{"AMD Ryzen 9 7950X3D 16-Core Processor", []string{"--plan", "high"}, true},
		{"AMD Ryzen 9 9955HX3D 16-Core Processor", []string{"--plan", "ultimate"}, true},
		{"AMD Ryzen 9 1234X3D 24-Core Processor", []string{"--plan", "high"}, true},
		{"AMD Ryzen 9 7950X3D 16-Core Processor", []string{"--plan", "high", "--force"}, false},
		{"AMD Ryzen 9 7950X3D 16-Core Processor", []string{"--plan", "balanced"}, false},
		{"AMD Ryzen 9 9950X3D2 Dual Edition 16-Core Processor", []string{"--plan", "high"}, false},
		{"AMD Ryzen 7 7800X3D 8-Core Processor", []string{"--plan", "high"}, false},
		{"", []string{"--plan", "high"}, false},
	} {
		tc := ctx(t, fx(t, "powercfg-list-tr-synthetic.txt"), false)
		tc.FReg.Set("HKLM", key, "ProcessorNameString", core.String(c.cpu))
		err := runSet(tc.Ctx, c.args)
		if refused := err != nil && strings.Contains(err.Error(), "--force"); refused != c.refuse {
			t.Errorf("%s %v: err = %v, want refusal %v", c.cpu, c.args, err, c.refuse)
		}
	}
	f := Analyze(State{Active: GUIDHigh, ActiveName: "High performance", X3DLayout: hw.X3DOneOf2})[0]
	if f.Severity != "warning" || !strings.Contains(f.Fix, "balanced") {
		t.Errorf("high plan on dual-CCD X3D = %+v", f)
	}
	f = Analyze(State{Active: GUIDBalanced, ActiveName: "Balanced"})[0]
	if f.Severity != "info" || f.Fix != "" {
		t.Errorf("Balanced needs no change: %+v", f)
	}
}
