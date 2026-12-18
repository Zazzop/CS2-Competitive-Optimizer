//go:build integration

package win

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

func realCtx(t *testing.T) *cli.Ctx {
	return &cli.Ctx{Context: context.Background(), UI: core.NewUI(true, false), Run: core.ExecRunner{Timeout: 2 * time.Minute},
		Reg: core.WinRegistry{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Paths: core.Paths{Data: t.TempDir(), State: t.TempDir()}}
}

// Read-only probes of the real machine (no changes).
func TestAnalyzeReal(t *testing.T) {
	c := realCtx(t)
	s := time.Now()
	a := Analyze(c)
	b, _ := json.MarshalIndent(a, "", " ")
	t.Logf("analyze in %v:\n%s", time.Since(s), b)
	v, _ := c.Reg.Get("HKLM", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\SPP\Clients`, "{09F7EDC5-294E-4180-AF6A-FB0E6A0E9513}")
	t.Logf("SPP clients: %+v", v)
	for _, tw := range Catalog() {
		st := Evaluate(c.Reg, tw)
		t.Logf("%-40s %s", tw.ID, st.State)
	}
	u, err := ReadUpdateStatus(c, false)
	t.Logf("update: %+v %v", u.DOMode, err)
	if os.Getenv("CS2OPT_CHIPSET") != "" {
		var hs []HWInfo
		err := psJSON(c, c.Run, chipsetScript, &hs)
		b, _ := json.MarshalIndent(hs, "", " ")
		t.Logf("chipset err=%v %s", err, b)
	}
}
