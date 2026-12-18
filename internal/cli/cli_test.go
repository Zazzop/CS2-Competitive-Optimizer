package cli

import (
	"errors"
	"strings"
	"testing"
)

func TestParseGlobal(t *testing.T) {
	o, rest, err := ParseGlobal([]string{"network", "--json", "ping", "-y", "--out", "r.csv", "--count", "5", "--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if !o.JSON || !o.Yes || !o.Apply || o.Out != "r.csv" {
		t.Fatalf("options not parsed: %+v", o)
	}
	if strings.Join(rest, " ") != "network ping --count 5" {
		t.Fatalf("rest = %v", rest)
	}
	if _, _, err := ParseGlobal([]string{"--out", "x.txt"}); !errors.Is(err, ErrUsage) {
		t.Fatalf("bad extension must be usage error, got %v", err)
	}
	if _, _, err := ParseGlobal([]string{"--out"}); !errors.Is(err, ErrUsage) {
		t.Fatalf("missing value must be usage error, got %v", err)
	}
}

func testApp() *App {
	a := NewApp()
	a.Group("network", "net")
	noop := func(*Ctx, []string) error { return nil }
	a.Add(&Command{Path: "network ping", Run: noop},
		&Command{Path: "network dns test", Run: noop},
		&Command{Path: "benchmark", Run: noop},
		&Command{Path: "fail", Run: func(*Ctx, []string) error { return errors.New("boom") }},
		&Command{Path: "panic", Run: func(*Ctx, []string) error { panic("bug") }},
	)
	return a
}

func TestResolveLongestPrefix(t *testing.T) {
	a := testApp()
	c, rest := a.Resolve([]string{"network", "dns", "test", "--count", "3"})
	if c == nil || c.Path != "network dns test" || strings.Join(rest, " ") != "--count 3" {
		t.Fatalf("got %v %v", c, rest)
	}
	c, rest = a.Resolve([]string{"benchmark", "--duration", "120"})
	if c == nil || c.Path != "benchmark" || len(rest) != 2 {
		t.Fatalf("got %v %v", c, rest)
	}
	if c, _ := a.Resolve([]string{"nope"}); c != nil {
		t.Fatal("unknown command resolved")
	}
}

func TestExecuteExitCodes(t *testing.T) {
	a := testApp()
	tc := NewTestCtx(t.TempDir(), "", false)
	cases := map[string]int{
		"network ping": ExitOK,
		"bogus cmd":    ExitUsage,
		"fail":         ExitError,
		"panic":        ExitError, // panics are contained, never crash
		"network":      ExitOK,    // group help
	}
	for in, want := range cases {
		if got := a.Execute(tc.Ctx, strings.Fields(in)); got != want {
			t.Errorf("%q exit = %d, want %d", in, got, want)
		}
	}
}

func samplePlan() Plan {
	return Plan{Title: "t", Changes: []Change{{Target: "x", From: "1", To: "2"}}}
}

func TestGatePreviewByDefault(t *testing.T) {
	tc := NewTestCtx(t.TempDir(), "y\n", true)
	tc.Elevated = true
	ss, err := tc.Gate(samplePlan())
	if err != nil || ss != nil {
		t.Fatalf("without --apply Gate must be preview only, got %v %v", ss, err)
	}
	if !strings.Contains(tc.Stderr.String(), "preview only") {
		t.Fatal("preview notice missing")
	}
}

func TestGateRequiresAdmin(t *testing.T) {
	tc := NewTestCtx(t.TempDir(), "y\n", true)
	tc.Opts.Apply = true
	if _, err := tc.Gate(samplePlan()); !errors.Is(err, ErrNeedAdmin) {
		t.Fatalf("non-admin apply must fail with ErrNeedAdmin, got %v", err)
	}
}

func TestGateRefusesWithoutConfirmation(t *testing.T) {
	// Non-interactive and no --yes: must refuse.
	tc := NewTestCtx(t.TempDir(), "", false)
	tc.Opts.Apply, tc.Elevated = true, true
	if _, err := tc.Gate(samplePlan()); !errors.Is(err, ErrCancelled) {
		t.Fatalf("expected cancel, got %v", err)
	}
	// Interactive, user answers "n".
	tc = NewTestCtx(t.TempDir(), "n\n", true)
	tc.Opts.Apply, tc.Elevated = true, true
	if _, err := tc.Gate(samplePlan()); !errors.Is(err, ErrCancelled) {
		t.Fatalf("expected cancel on 'n', got %v", err)
	}
	// Interactive, user answers "evet" (Turkish yes).
	tc = NewTestCtx(t.TempDir(), "evet\n", true)
	tc.Opts.Apply, tc.Elevated = true, true
	if ss, err := tc.Gate(samplePlan()); err != nil || ss == nil {
		t.Fatalf("expected session after confirmation, got %v %v", ss, err)
	}
}

func TestGateNothingToDo(t *testing.T) {
	tc := NewTestCtx(t.TempDir(), "", false)
	tc.Opts.Apply, tc.Elevated, tc.Opts.Yes = true, true, true
	if ss, err := tc.Gate(Plan{Title: "empty"}); ss != nil || err != nil {
		t.Fatalf("empty plan must not open a session: %v %v", ss, err)
	}
}

type csvResult struct{}

func (csvResult) CSV() ([]string, [][]string) { return []string{"a"}, [][]string{{"1"}} }

func TestEmitJSONAndExport(t *testing.T) {
	dir := t.TempDir()
	tc := NewTestCtx(dir, "", false)
	tc.SetJSON(true)
	tc.Opts.Out = dir + `\out.csv`
	if err := tc.Emit(csvResult{}, func() { t.Fatal("human renderer must not run in JSON mode") }); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.TrimSpace(tc.Stdout.String()), "{") {
		t.Fatalf("stdout must be JSON, got %q", tc.Stdout.String())
	}
	tc.Opts.Out = dir + `\x.csv`
	if err := tc.Emit(map[string]int{"a": 1}, nil); !errors.Is(err, ErrUsage) {
		t.Fatalf("non-CSV result to .csv must be usage error, got %v", err)
	}
}

func TestGateRefusesPerUserPlanForForeignAdmin(t *testing.T) {
	tc := NewTestCtx(t.TempDir(), "", false)
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	tc.ForeignUserSID = "S-1-5-21-1-2-3-1001"
	p := samplePlan()
	p.PerUserProfile = true
	if _, err := tc.Gate(p); err == nil || !strings.Contains(err.Error(), "different account") {
		t.Fatalf("expected refusal, got %v", err)
	}
	// Plans that only touch HKCU/HKLM still work (HKCU is redirected).
	if ss, err := tc.Gate(samplePlan()); err != nil || ss == nil {
		t.Fatalf("normal plan refused: %v", err)
	}
}
