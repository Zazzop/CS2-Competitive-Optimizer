//go:build integration

package bench

import (
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// Read-only: telemetry sampler against real PDH + nvidia-smi.
func TestIntegrationSampler(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Run = core.ExecRunner{Timeout: time.Minute}
	s := startSampler(tc.Ctx, 300*time.Millisecond)
	time.Sleep(1200 * time.Millisecond)
	pts := s.Stop()
	if len(pts) < 2 {
		t.Fatalf("points = %d notes=%v", len(pts), s.notes)
	}
	sum := SummarizeTelemetry(pts)
	t.Logf("points=%d cpu=%.1f%% eff=%.0f MHz memAvail=%.0f MB gpuUtil=%.0f gpuClock=%.0f notes=%v", sum.Points, sum.CPUUtilAvg, sum.CPUEffMHzAvg, sum.MemAvailMin, sum.GPUUtilAvg, sum.GPUClockAvg, s.notes)
	ok, why := accessText(tc.Ctx)
	t.Logf("capture access: %v %s", ok, why)
}
