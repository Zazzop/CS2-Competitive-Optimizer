package app

import (
	"encoding/json"
	"testing"

	"github.com/Zazzop/cs2opt/internal/cli"
)

// jsonCtx is an elevated context that answers with --json --apply --yes.
func jsonCtx(t *testing.T, dir string) *cli.TestCtx {
	t.Helper()
	tc := cli.NewTestCtx(dir, "", false)
	tc.Elevated = true
	tc.Opts.Apply, tc.Opts.Yes, tc.Opts.JSON, tc.UI.JSON = true, true, true, true
	return tc
}

// An older change must stay reachable with --last when newer sessions hold
// only entries that no rollback can undo (temp files, restore points).
func TestRollbackLastIsNotBlockedByIrreversibleSessions(t *testing.T) {
	dir := t.TempDir()
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("TEMP", tmp)
	t.Setenv("TMP", tmp)
	a := Build()

	tc := jsonCtx(t, dir)
	reg := tc.FReg
	if code := a.Execute(tc.Ctx, []string{"gpu", "hags", "--enable"}); code != cli.ExitOK {
		t.Fatalf("hags: exit %d: %s", code, tc.Stderr.String())
	}
	st, err := tc.Journal()
	if err != nil {
		t.Fatal(err)
	}
	older, _ := st.Sessions()
	if len(older) != 1 {
		t.Fatalf("sessions = %d", len(older))
	}
	// A newer session with one irreversible entry.
	ss := st.Begin("windows cleanup --apply")
	ss.ID = "99991231-235959-abcdef"
	if err := ss.Do(tc.Ctx, "cleanup", "cleanup temp", map[string]string{}, map[string]string{}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	for i, wantHAGS := range []bool{true, false} {
		tc := jsonCtx(t, dir)
		tc.Reg, tc.FReg = reg, reg
		if code := a.Execute(tc.Ctx, []string{"rollback", "--last"}); code != cli.ExitOK {
			t.Fatalf("rollback %d: exit %d: %s", i, code, tc.Stderr.String())
		}
		v, _ := reg.Get("HKLM", `SYSTEM\CurrentControlSet\Control\GraphicsDrivers`, "HwSchMode")
		if v.Exists != wantHAGS {
			t.Fatalf("after rollback %d: HwSchMode exists = %v, want %v", i, v.Exists, wantHAGS)
		}
	}
	all, _ := st.Sessions()
	for _, s := range all {
		if s.Pending() != 0 {
			t.Errorf("%s still lists %d change(s) to revert", s.ID, s.Pending())
		}
	}
}

// --json must leave exactly one JSON document on stdout, also after --apply
// and for a profile that runs many sub-commands.
func TestJSONOutputIsOneDocument(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := Build()
	tc := jsonCtx(t, t.TempDir())
	if code := a.Execute(tc.Ctx, []string{"gpu", "hags", "--enable"}); code != cli.ExitOK {
		t.Fatalf("exit %d: %s", code, tc.Stderr.String())
	}
	var p cli.Plan
	if err := json.Unmarshal(tc.Stdout.Bytes(), &p); err != nil {
		t.Fatalf("apply output is not JSON: %v: %q", err, tc.Stdout.String())
	}
	if !p.Applied || p.Session == "" || len(p.Changes) != 1 {
		t.Errorf("plan = %+v", p)
	}

	tc = jsonCtx(t, t.TempDir())
	tc.Opts.Apply = false
	_ = a.Execute(tc.Ctx, []string{"optimize", "--profile", "low-latency"})
	var steps []stepResult
	if err := json.Unmarshal(tc.Stdout.Bytes(), &steps); err != nil {
		t.Fatalf("optimize output is not one JSON document: %v: %.300q", err, tc.Stdout.String())
	}
	withOutput := 0
	for _, s := range steps {
		if len(s.Output) > 0 {
			withOutput++
		}
	}
	if withOutput == 0 {
		t.Error("no step carries its plan")
	}
}
