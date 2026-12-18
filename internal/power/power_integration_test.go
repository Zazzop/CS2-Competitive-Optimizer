//go:build integration

package power

import (
	"testing"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// Read-only: powercfg /list and /getactivescheme only.
func TestIntegrationRead(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Run = core.ExecRunner{}
	st, err := Read(tc.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("active=%s (%s) schemes=%+v s0=%v", st.Active, st.ActiveName, st.Schemes, *st.ModernStandby)
}
