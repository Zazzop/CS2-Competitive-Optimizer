package app

import (
	"strings"
	"testing"

	"github.com/Zazzop/cs2opt/internal/cli"
)

// TestWiring checks the whole command table: Build must not panic
// (duplicate paths), every menu entry must reach at least one command, every
// optimize step must resolve to a real mutating command, and every command
// must answer --help without side effects.
func TestWiring(t *testing.T) {
	a := Build()
	cmds := a.Commands()
	if len(cmds) < 60 {
		t.Errorf("only %d commands registered", len(cmds))
	}
	paths := map[string]bool{}
	for _, c := range cmds {
		paths[c.Path] = true
		if c.Summary == "" {
			t.Errorf("%s has no summary", c.Path)
		}
	}
	for _, m := range a.Menu {
		found := false
		for _, p := range m.Prefixes {
			for path := range paths {
				if path == p || strings.HasPrefix(path, p+" ") {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("menu %q reaches no command", m.Title)
		}
	}
	for _, p := range optProfiles {
		for _, s := range append(append([]Step{}, p.Steps...), p.CS2Steps...) {
			cmd, _ := a.Resolve(s.Argv)
			if cmd == nil {
				t.Errorf("optimize %s step %v resolves to nothing", p.ID, s.Argv)
				continue
			}
			if !cmd.Mutates {
				t.Errorf("optimize step %s is not a mutating command", cmd.Path)
			}
		}
	}
	if c, _ := a.Resolve([]string{"windows", "restorepoint", "create"}); c == nil {
		t.Error("restore point command missing (optimize depends on it)")
	}
	for _, c := range cmds {
		tc := cli.NewTestCtx(t.TempDir(), "", false)
		if code := a.Execute(tc.Ctx, append(strings.Fields(c.Path), "--help")); code != cli.ExitOK {
			t.Errorf("%s --help exit %d: %s", c.Path, code, tc.Stderr.String())
		}
		if len(tc.Runner.Calls) > 0 {
			t.Errorf("%s --help executed external commands: %v", c.Path, tc.Runner.Calls)
		}
		if len(tc.FReg.Data) > 0 {
			t.Errorf("%s --help wrote to the registry", c.Path)
		}
	}
}

// TestMutatingCommandsArePreviewOnly runs every mutating command without
// --apply against fakes and asserts nothing is written to the registry and no
// rollback session is created.
func TestMutatingCommandsArePreviewOnly(t *testing.T) {
	a := Build()
	for _, c := range a.Commands() {
		if !c.Mutates {
			continue
		}
		tc := cli.NewTestCtx(t.TempDir(), "", false)
		tc.Elevated = true
		_ = a.Execute(tc.Ctx, strings.Fields(c.Path)) // errors are fine (fakes have no data)
		if len(tc.FReg.Data) > 0 {
			t.Errorf("%s wrote to the registry without --apply: %v", c.Path, tc.FReg.Data)
		}
		st, _ := tc.Journal()
		if ss, _ := st.Sessions(); len(ss) > 0 {
			t.Errorf("%s recorded changes without --apply", c.Path)
		}
		for _, call := range tc.Runner.Calls {
			l := strings.ToLower(call)
			for _, bad := range []string{"-setactive", "new-netfirewallrule", "set-dnsclientserveraddress", "remove-appxpackage",
				"pnputil", "checkpoint-computer", "set-netadapteradvancedproperty", "nvidia-smi -pl", "nvidia-smi -lgc", "sfc", "dism"} {
				if strings.Contains(l, bad) {
					t.Errorf("%s ran %q without --apply", c.Path, call)
				}
			}
		}
	}
}

// TestMutatingFlagsWithoutApplyChangeNothing runs the real state-changing
// flag combinations WITHOUT --apply, as an elevated user who would confirm,
// with TEMP/LOCALAPPDATA redirected to an empty temp dir. Nothing may be
// written, deleted or journaled. Direct syscalls (SetPriorityClass etc.) and
// file deletes are only reachable after c.Gate returns a session, which it
// never does without --apply.
func TestMutatingFlagsWithoutApplyChangeNothing(t *testing.T) {
	sandbox := t.TempDir()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	for _, k := range []string{"TEMP", "TMP"} {
		t.Setenv(k, sandbox)
	}
	canary := sandbox + `\canary.tmp`
	if err := writeFile(canary); err != nil {
		t.Fatal(err)
	}
	cases := [][]string{
		{"gpu", "hags", "--enable"},
		{"gpu", "gamemode", "--disable"},
		{"gpu", "hwaccel", "--windowed-opt", "on", "--gpu-pref", "high"},
		{"gpu", "shadercache", "--clear"},
		{"gpu", "undervolt", "--profile", "balanced"},
		{"power", "set", "--plan", "high"},
		{"system", "processes", "--priority", "cs2.exe", "--level", "high"},
		{"system", "processes", "--priority", "cs2.exe", "--level", "high", "--persist"},
		{"system", "services", "--set", "DiagTrack", "--start", "disabled"},
		{"system", "tasks", "--disable", `\Microsoft\Windows\Feedback\Siuf\DmClient`},
		{"system", "startup", "--disable", "OneDrive"},
		{"system", "usb", "--power-save", "off", "--input-devices"},
		{"windows", "cleanup", "--categories", "temp,wintemp,dxcache"},
		{"windows", "tweaks", "apply", "--profile", "safe"},
		{"windows", "tweaks", "defaults", "--placebo"},
		{"windows", "debloat", "--profile", "safe"},
		{"windows", "devices", "--remove", "--class", "Net"},
		{"windows", "update", "--exclude-drivers", "on"},
		{"windows", "restorepoint", "create"},
		{"windows", "repair", "--sfc"},
		{"network", "dns", "set", "--provider", "cloudflare"},
		{"network", "nic", "tune", "--profile", "latency"},
		{"network", "blocker", "block", "--pop", "sgp"},
		{"network", "blocker", "unblock", "--all"},
		{"network", "reset", "--dns", "--winsock"},
		{"cs2", "launch", "set", "--clean"},
		{"cs2", "autoexec", "--fps-cap", "300"},
		{"cs2", "gsi", "install"},
		{"pro", "apply", "low-latency"},
		{"optimize", "--profile", "low-latency"},
		{"optimize", "--profile", "low-latency", "--cs2-settings"},
		{"rollback", "--all"},
	}
	a := Build()
	for _, argv := range cases {
		tc := cli.NewTestCtx(t.TempDir(), "y\ny\ny\n", true)
		tc.Elevated = true
		_ = a.Execute(tc.Ctx, argv)
		name := strings.Join(argv, " ")
		if len(tc.FReg.Data) > 0 {
			t.Errorf("%s wrote to the registry without --apply", name)
		}
		st, _ := tc.Journal()
		if ss, _ := st.Sessions(); len(ss) > 0 {
			t.Errorf("%s journaled changes without --apply", name)
		}
		for _, call := range tc.Runner.Calls {
			l := strings.ToLower(call)
			for _, bad := range []string{"-setactive", "new-netfirewallrule", "remove-netfirewallrule", "set-dnsclientserveraddress",
				"remove-appxpackage", "pnputil", "checkpoint-computer", "set-netadapteradvancedproperty", "disable-scheduledtask",
				"set-service", "sc.exe config", "nvidia-smi -pl", "nvidia-smi -lgc", "sfc.exe", "sfc /scannow", "dism.exe", "netsh",
				"winsock", "restart-netadapter", "ipconfig"} {
				if strings.Contains(l, bad) {
					t.Errorf("%s ran %q without --apply", name, call)
				}
			}
		}
	}
	if !fileExists(canary) {
		t.Fatal("a preview deleted a file in TEMP")
	}
}

func TestInteractiveMenuFlow(t *testing.T) {
	a := Build()
	a.Banner = func(*cli.Ctx) [][2]string { return [][2]string{{"CPU", "test"}} }
	// main: 1 (CS2) → sub: 1 → args: none → Enter → sub: 0 back → main: 13 (Export) → 0 back → bad input → main: 0 exit
	tc := cli.NewTestCtx(t.TempDir(), "1\n1\n\n\n0\n13\n0\nabc\n0\n", true)
	if code := a.Execute(tc.Ctx, nil); code != cli.ExitOK {
		t.Fatalf("menu exit %d: %s", code, tc.Stderr.String())
	}
	out := tc.Stdout.String()
	for _, want := range []string{"CS2 COMPETITIVE OPTIMIZER", "[13] Export Reports", "[0] Exit", "CS2 Optimization", "report"} {
		if !strings.Contains(out, want) {
			t.Errorf("menu output missing %q", want)
		}
	}
	if !strings.Contains(tc.Stderr.String(), "invalid choice") {
		t.Error("invalid input not reported")
	}
	if len(tc.FReg.Data) > 0 {
		t.Error("menu navigation wrote to the registry")
	}
	// Non-interactive: menu falls back to help instead of blocking.
	tc2 := cli.NewTestCtx(t.TempDir(), "", false)
	if code := a.Execute(tc2.Ctx, nil); code != cli.ExitOK || !strings.Contains(tc2.Stdout.String(), "Command groups") {
		t.Fatalf("non-interactive menu: %d", code)
	}
}

func TestScanTimings(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	if err := runScan(tc.Ctx, []string{"--module", "power"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tc.Stdout.String(), "Time per check") {
		t.Error("times shown without --timings")
	}
	if err := runScan(tc.Ctx, []string{"--module", "power", "--timings"}); err != nil {
		t.Fatal(err)
	}
	if out := tc.Stdout.String(); !strings.Contains(out, "Time per check") || !strings.Contains(out, "power: active plan") {
		t.Errorf("no times in:\n%s", out)
	}
}
