//go:build integration

package system

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/win/pnp"
)

func realCtx(t *testing.T) *cli.Ctx {
	return &cli.Ctx{Context: context.Background(), UI: core.NewUI(true, false), Run: core.ExecRunner{Timeout: 2 * time.Minute},
		Reg: core.WinRegistry{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Paths: core.Paths{Data: t.TempDir(), State: t.TempDir()}}
}

// All read-only.
func TestProbeReal(t *testing.T) {
	c := realCtx(t)
	s := time.Now()
	rep, err := sample(c, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("processes in %v, gpuNote=%q", time.Since(s), rep.GPUNote)
	for _, r := range rep.Rows[:8] {
		t.Logf("%6d %-28s cpu=%5.1f gpu=%5.1f ws=%d io=%.0f prio=%s aff=%s", r.PID, r.Name, r.CPU, r.GPU, r.WorkingSet, r.IORate, r.Priority, r.Affinity)
	}
	s = time.Now()
	es := ReadStartup(c.Reg)
	err = FillPublishers(c, es)
	t.Logf("startup %d entries in %v err=%v", len(es), time.Since(s), err)
	for _, e := range es {
		t.Logf("  %-30s %-14s en=%v pub=%q sig=%s target=%s", e.Name, e.Source, e.Enabled, e.Publisher, e.Signature, e.Target)
	}
	s = time.Now()
	ts, err := ListTasks(c)
	t.Logf("tasks %d in %v err=%v", len(ts), time.Since(s), err)
	for _, tk := range ts {
		if tk.Curated != "" && tk.Curated != "never-touch" {
			t.Logf("  %s enabled=%v last=%s", tk.Path, tk.Enabled, tk.LastRun)
		}
	}
	devs, _ := pnp.Enumerate(false)
	u := BuildUSB(devs)
	var power []PowerEntry
	perr := psJSON(c, c.Run, powerListScript, &power)
	ac, dc, sserr := SelectiveSuspend()
	b, _ := json.MarshalIndent(u, "", " ")
	t.Logf("usb: %s\npower entries=%d err=%v ss=%d/%d %v", b, len(power), perr, ac, dc, sserr)
}
