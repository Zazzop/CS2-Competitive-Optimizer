//go:build integration

package gpu

import (
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/hw"
)

// Read-only checks on the real machine (no writes, no nvidia-smi -pl/-lgc):
// go test -tags integration ./internal/gpu/
func realCtx(t *testing.T) *cli.TestCtx {
	ResetProbe()
	hw.ResetCache()
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Run = core.ExecRunner{Timeout: time.Minute}
	tc.Reg = core.WinRegistry{}
	return tc
}

func TestIntegrationAnalyzeAndTelemetry(t *testing.T) {
	tc := realCtx(t)
	res, in, err := collect(tc.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("hybrid=%v windows=%+v", in.Hybrid, res.Windows)
	for _, s := range res.Live {
		t.Logf("live: %s %s %s clock=%.0f temp=%.1f limit=%.0f/%.0f reasons=%v", s.Name, s.Driver, s.PState, s.ClockMHz, s.TempC, s.LimitW, s.DefLimitW, s.ActiveReasons())
	}
	for _, f := range res.Findings {
		t.Logf("finding %s [%s] %s", f.ID, f.Severity, f.Current)
	}
	smi, err := NewSMI(tc.Ctx)
	if err != nil {
		t.Skip(err)
	}
	ss, err := Sampler(tc.Ctx, smi, 200*time.Millisecond, time.Second, nil)
	if err != nil || len(ss) < 3 {
		t.Fatalf("samples %d %v", len(ss), err)
	}
	clocks, err := smi.SupportedGraphicsClocks(ss[0].Bus)
	t.Logf("supported clocks: %d (lowest %v) err=%v", len(clocks), clocks[:min(1, len(clocks))], err)
}

func TestIntegrationDriverLookup(t *testing.T) {
	tc := realCtx(t)
	in, err := hw.Detect(tc.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range CheckDrivers(tc.Ctx, in, true).GPUs {
		latest := ""
		if g.Latest != nil {
			latest = g.Latest.Version + " " + g.Latest.ReleaseDate
		}
		t.Logf("%s installed=%s latest=%s status=%s product=%+v err=%s", g.GPU, g.Installed, latest, g.Status, g.Product, g.Error)
	}
}
