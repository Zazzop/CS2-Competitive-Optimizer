//go:build integration

package hw

import (
	"context"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// Read-only checks against the real machine: go test -tags integration ./internal/hw/
func TestIntegrationDetect(t *testing.T) {
	ResetCache()
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Run = core.ExecRunner{}
	tc.Reg = core.WinRegistry{}
	t0 := time.Now()
	devs, derr := EnumDisplayAdapters()
	t.Logf("dxgi %v %d %v", time.Since(t0), len(devs), derr)
	t0 = time.Now()
	ms, merr := ModernStandby()
	t.Logf("aoac %v %v %v", time.Since(t0), ms, merr)
	t0 = time.Now()
	_, perr := core.PowerShell(context.Background(), tc.Run, "@("+detectScript+") | ConvertTo-Json -Depth 6 -Compress")
	t.Logf("ps %v %v", time.Since(t0), perr)
	tc.Context = context.Background()
	in, err := Detect(tc.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("CPU %+v", in.CPU)
	t.Logf("GPUs %+v", in.GPUs)
	t.Logf("RAM %s | %s | %s", MemorySummary(in.Memory), in.Memory.XMP, in.Memory.XMPNote)
	if in.ModernStandby != nil {
		t.Logf("Modern Standby: %v", *in.ModernStandby)
	}
	for _, f := range Analyze(in) {
		t.Logf("finding %s: %s", f.ID, f.Title)
	}
}

func TestIntegrationPDH(t *testing.T) {
	q, err := OpenCounters([]string{
		`\Processor Information(_Total)\% Processor Performance`,
		`\Processor Information(_Total)\Processor Frequency`,
		`\Processor Information(_Total)\% Processor Utility`,
		`\GPU Engine(*engtype_3D)\Utilization Percentage`,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	s, err := q.Sample()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for k, v := range s {
		if n < 12 {
			t.Logf("%s = %.2f", k, v)
		}
		n++
	}
	if _, ok := s[`\Processor Information(_Total)\Processor Frequency`]; !ok {
		t.Error("Processor Frequency missing")
	}
}
