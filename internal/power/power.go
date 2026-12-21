// Package power shows the Windows power plan and switches it ONLY on
// explicit request (opt-in; never part of automatic profiles). It relies on
// powercfg GUIDs, never on the (localized) plan names.
package power

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/hw"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const module = "power"

const src9Erza = "https://github.com/9Erza/CS2-Optimization-Guide"

// Built-in scheme GUIDs (Microsoft). AMD Ryzen Balanced came with old AMD
// chipset drivers only; its GUID is from community sources (UNVERIFIED).
const (
	GUIDBalanced    = "381b4222-f694-41f0-9685-ff5bb260df2e"
	GUIDHigh        = "8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c"
	GUIDUltimate    = "e9a42b02-d5df-448d-aa00-03f14749eb61"
	GUIDPowerSaver  = "a1841308-3541-4fab-bc81-f71556f20b4a"
	GUIDAMDBalanced = "9897998c-92de-4669-853f-b7cd3ecb2790"
	// KindPowerPlan is the journal kind for an active-scheme switch.
	KindPowerPlan = "powerplan"
	powercfg      = "powercfg.exe"
)

var known = map[string]string{
	GUIDBalanced: "Balanced", GUIDHigh: "High performance", GUIDUltimate: "Ultimate Performance",
	GUIDPowerSaver: "Power saver", GUIDAMDBalanced: "AMD Ryzen Balanced",
}

var planTargets = map[string]string{"balanced": GUIDBalanced, "high": GUIDHigh, "ultimate": GUIDUltimate, "amd-balanced": GUIDAMDBalanced}

func init() {
	journal.Register(KindPowerPlan, planHandler{})
	advice.Register(advice.Check{Name: "power: active plan", Module: module, Run: Findings})
}

// modernStandby is swapped in tests.
var modernStandby = hw.ModernStandby

// Commands returns the power command group.
func Commands() []*cli.Command {
	return []*cli.Command{
		{Path: "power show", Summary: "Active power plan (by GUID), available plans, Modern Standby (S0) check", Run: runShow},
		{Path: "power set", Summary: "Opt-in: switch to high|ultimate|balanced|amd-balanced (rollback restores the previous plan)", Mutates: true, Run: runSet},
	}
}

var guidRe = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// Scheme is one power scheme from powercfg /list.
type Scheme struct {
	GUID   string `json:"guid"`
	Name   string `json:"name"`   // as printed (may be localized)
	Known  string `json:"known"`  // English name for built-in GUIDs
	Active bool   `json:"active"` // marked with '*'
}

// ParseList parses powercfg /list using only GUIDs, parentheses and '*'
// (locale independent; names are displayed as-is).
func ParseList(out string) []Scheme {
	var res []Scheme
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		g := guidRe.FindString(line)
		if g == "" {
			continue
		}
		s := Scheme{GUID: strings.ToLower(g), Known: known[strings.ToLower(g)]}
		rest := line[strings.Index(line, g)+len(g):]
		if i, j := strings.Index(rest, "("), strings.LastIndex(rest, ")"); i >= 0 && j > i {
			s.Name = strings.TrimSpace(rest[i+1 : j])
			rest = rest[j+1:]
		}
		s.Active = strings.Contains(rest, "*")
		res = append(res, s)
	}
	return res
}

// ParseGUID returns the first GUID in powercfg output (getactivescheme,
// duplicatescheme).
func ParseGUID(out string) string { return strings.ToLower(guidRe.FindString(out)) }

// State is the result of power show.
type State struct {
	Active        string   `json:"active"`
	ActiveName    string   `json:"activeName"`
	Schemes       []Scheme `json:"schemes"`
	ModernStandby *bool    `json:"modernStandby,omitempty"`
	// X3DLayout is set on AMD X3D CPUs (hw.X3DLayout).
	X3DLayout hw.X3DLayout `json:"x3dLayout,omitempty"`
	Notes     []string     `json:"notes,omitempty"`
}

func (s State) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, sc := range s.Schemes {
		rows = append(rows, []string{sc.GUID, sc.Name, sc.Known, fmt.Sprint(sc.Active)})
	}
	return []string{"guid", "name", "builtin", "active"}, rows
}

// x3dNote: AMD parks the CCD without V-Cache through the Balanced plan's core
// parking; High performance keeps every core awake.
const x3dNote = "this CPU has 3D V-Cache on one of its two CCDs. Windows parks the other CCD for games only on the Balanced plan; High performance and Ultimate keep all cores awake, so CS2 can land on the slower CCD (" + srcX3DPlan + ")"

const srcX3DPlan = "https://www.xda-developers.com/your-high-performance-power-plan-might-be-hurting-your-cpus-gaming-performance/"

// parksCCD reports a CPU that needs the Balanced plan, or may need it.
func (s State) parksCCD() bool {
	return s.X3DLayout == hw.X3DOneOf2 || s.X3DLayout == hw.X3DUnknown
}

func (s State) highPlan() bool { return s.Active == GUIDHigh || s.Active == GUIDUltimate }

// Read collects the current state.
func Read(c *cli.Ctx) (State, error) {
	out, err := c.Run.Run(c, powercfg, "/list")
	if err != nil {
		return State{}, fmt.Errorf("powercfg /list: %w", err)
	}
	st := State{Schemes: ParseList(string(out))}
	if a, err := c.Run.Run(c, powercfg, "/getactivescheme"); err == nil {
		st.Active = ParseGUID(string(a))
	}
	for _, s := range st.Schemes {
		if st.Active == "" && s.Active {
			st.Active = s.GUID
		}
		if s.GUID == st.Active {
			st.ActiveName = s.Name
			if s.Known != "" {
				st.ActiveName = s.Known
			}
		}
	}
	if st.Active == "" {
		return st, errors.New("could not determine the active power scheme")
	}
	st.X3DLayout = hw.LayoutOf(hw.CPUName(c.Reg), 0)
	if st.parksCCD() {
		st.Notes = append(st.Notes, x3dNote)
	}
	if ms, err := modernStandby(); err == nil {
		st.ModernStandby = &ms
		if ms {
			st.Notes = append(st.Notes, "Modern Standby (S0) system: Windows only allows Balanced-derived plans. Use Settings › System › Power › Power mode = Best performance instead of High Performance/Ultimate.")
		}
	}
	return st, nil
}

func runShow(c *cli.Ctx, args []string) error {
	if err := cli.Parse(c.Flags("power show", "Read-only."), args, false); err != nil {
		return err
	}
	st, err := Read(c)
	if err != nil {
		return err
	}
	return c.Emit(st, func() {
		u := c.UI
		u.Header("Power plans")
		var rows [][]string
		for _, s := range st.Schemes {
			mark := ""
			if s.GUID == st.Active {
				mark = u.Green("active")
			}
			rows = append(rows, []string{s.GUID, s.Name, s.Known, mark})
		}
		u.Table([]string{"GUID", "NAME", "BUILT-IN", ""}, rows)
		ms := "unknown"
		if st.ModernStandby != nil {
			ms = map[bool]string{true: "yes (S0 Low Power Idle)", false: "no"}[*st.ModernStandby]
		}
		u.KV([][2]string{{"Modern Standby", ms}})
		for _, n := range st.Notes {
			u.Info("%s", n)
		}
		u.Info("cs2opt changes the plan only when you ask for it. In one CS2 test (7800X3D, April 2026) Balanced, High performance and Ultimate were equal: %s", src9Erza)
	})
}

// ---------------------------------------------------------------- set

// PlanBefore is the journal before-state.
type PlanBefore struct {
	PrevActive string `json:"prevActive"`
	Created    string `json:"created,omitempty"` // scheme GUID we duplicated (deleted on revert)
}

type planHandler struct{}

func (planHandler) Validate(e *journal.Entry) error {
	var b PlanBefore
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if !guidRe.MatchString(b.PrevActive) || len(b.PrevActive) != 36 {
		return fmt.Errorf("invalid scheme GUID %q", b.PrevActive)
	}
	if b.Created != "" && (len(b.Created) != 36 || !guidRe.MatchString(b.Created) || known[strings.ToLower(b.Created)] != "") {
		return fmt.Errorf("refusing to delete scheme %q", b.Created)
	}
	return nil
}

// Revert re-activates the previous scheme, then deletes a scheme we created.
func (planHandler) Revert(ctx context.Context, env journal.Env, e *journal.Entry) error {
	var b PlanBefore
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if _, err := env.Run.Run(ctx, powercfg, "/setactive", b.PrevActive); err != nil {
		return fmt.Errorf("re-activate %s: %w", b.PrevActive, err)
	}
	if b.Created != "" && !strings.EqualFold(b.Created, b.PrevActive) {
		if _, err := env.Run.Run(ctx, powercfg, "/delete", b.Created); err != nil {
			// already deleted is fine (idempotent); anything else is reported
			if out, lerr := env.Run.Run(ctx, powercfg, "/list"); lerr == nil && !strings.Contains(strings.ToLower(string(out)), strings.ToLower(b.Created)) {
				return nil
			}
			return fmt.Errorf("delete duplicated scheme %s: %w", b.Created, err)
		}
	}
	return nil
}

// createdFile remembers duplicates we made, so re-runs reuse them.
func createdFile(c *cli.Ctx) string {
	return filepath.Join(c.Paths.Data, "power", "created-schemes.json")
}

func loadCreated(c *cli.Ctx) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(createdFile(c)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func saveCreated(c *cli.Ctx, m map[string]string) {
	_ = os.MkdirAll(filepath.Dir(createdFile(c)), 0o755)
	_ = core.WriteJSONFile(createdFile(c), m)
}

func runSet(c *cli.Ctx, args []string) error {
	fs := c.Flags("power set", "Opt-in only. Switches the active plan; 'cs2opt rollback' restores the previous one (and deletes a plan this tool duplicated).\n"+
		"Class C on desktops: in one CS2 test (7800X3D, April 2026) Balanced, High performance and Ultimate were equal. Benchmark before and after.")
	plan := fs.String("plan", "", "high | ultimate | balanced | amd-balanced")
	force := fs.Bool("force", false, "allow high/ultimate on an X3D CPU that relies on the Balanced plan")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	base, ok := planTargets[strings.ToLower(*plan)]
	if !ok {
		return fmt.Errorf("%w: --plan must be high, ultimate, balanced or amd-balanced", cli.ErrUsage)
	}
	st, err := Read(c)
	if err != nil {
		return err
	}
	if st.ModernStandby != nil && *st.ModernStandby && (base == GUIDHigh || base == GUIDUltimate) {
		return errors.New("this PC uses Modern Standby (S0): Windows only allows Balanced-derived plans, and forcing High Performance/Ultimate is not supported. Use Settings › System › Power › Power mode = Best performance instead")
	}
	highTarget := base == GUIDHigh || base == GUIDUltimate
	if highTarget && st.parksCCD() && !*force {
		return fmt.Errorf("not switched: %s. Add --force to do it anyway, and compare with 'cs2opt benchmark'", x3dNote)
	}
	present := map[string]bool{}
	for _, s := range st.Schemes {
		present[s.GUID] = true
	}
	target, needDuplicate := base, false
	if !present[base] {
		switch base {
		case GUIDAMDBalanced:
			return errors.New("the AMD Ryzen Balanced plan is not installed — current AMD chipset drivers no longer ship it; Windows Balanced is the AMD-recommended plan on Windows 10 1903+/11")
		case GUIDBalanced:
			return errors.New("the Windows Balanced plan is missing — restore it with 'powercfg -restoredefaultschemes' (this resets all plans)")
		}
		created := loadCreated(c)
		if g := created[base]; g != "" && present[g] {
			target = g
		} else {
			needDuplicate = true
		}
	}
	p := cli.Plan{Title: "Power plan", Warning: "Power plan changes are opt-in and never part of automatic profiles. Undo: cs2opt rollback <session> --apply"}
	if highTarget && st.parksCCD() {
		p.Warning += "\n" + x3dNote
	}
	if target != st.Active || needDuplicate {
		to := known[base]
		if needDuplicate {
			to += " (duplicated from built-in template " + base + ")"
		}
		p.Changes = []cli.Change{{Target: "active power scheme", From: fmt.Sprintf("%s (%s)", st.ActiveName, st.Active), To: to}}
	}
	ss, err := c.Gate(p)
	if err != nil || ss == nil {
		return err
	}
	before := PlanBefore{PrevActive: st.Active}
	if needDuplicate {
		out, err := c.Run.Run(c, powercfg, "/duplicatescheme", base)
		if err != nil {
			return fmt.Errorf("powercfg /duplicatescheme: %w", err)
		}
		target = ParseGUID(string(out))
		if target == "" || target == base {
			return errors.New("powercfg /duplicatescheme returned no new GUID")
		}
		before.Created = target
		created := loadCreated(c)
		created[base] = target
		saveCreated(c, created)
	}
	err = ss.Do(c, KindPowerPlan, "active power scheme", before, map[string]string{"active": target}, func() error {
		_, err := c.Run.Run(c, powercfg, "/setactive", target)
		return err
	})
	if err != nil {
		return err
	}
	c.UI.OK("active power plan: %s (%s). Benchmark now and compare.", known[base], target)
	return nil
}

// Findings is the registered check (informational only — never automatic).
func Findings(c *cli.Ctx) ([]advice.Finding, error) {
	st, err := Read(c)
	if err != nil {
		return nil, err
	}
	return Analyze(st), nil
}

// Analyze is the pure evaluation.
func Analyze(st State) []advice.Finding {
	f := advice.Finding{ID: "power.plan", Module: module, Title: "Active power plan", Severity: advice.Info, Class: advice.ClassNeutral,
		Current: fmt.Sprintf("%s (%s)", st.ActiveName, st.Active),
		Detail:  "No reason to change it for CS2: in one test (7800X3D, April 2026) Balanced, High performance and Ultimate were equal. cs2opt never changes the plan by itself.",
		Sources: []string{src9Erza}}
	if st.ModernStandby != nil && *st.ModernStandby {
		f.Detail = "Modern Standby system: only Balanced-derived plans are allowed. For more performance use Settings › System › Power › Power mode = Best performance."
		f.Sources = []string{"https://learn.microsoft.com/en-us/windows/win32/Power/power-policy-settings"}
	} else if st.parksCCD() {
		f.Class, f.Detail, f.Sources = advice.ClassHardware, x3dNote, []string{srcX3DPlan}
		if st.highPlan() {
			f.Severity, f.Title, f.Expected = advice.Warning, "High performance plan on an X3D CPU that needs Balanced", "Balanced"
			f.Fix = "cs2opt power set --plan balanced"
		}
	}
	if st.Active == GUIDPowerSaver {
		f.Severity, f.Class, f.Title = advice.Warning, advice.ClassProven, "Power saver plan is active"
		f.Expected = "Balanced or High performance"
		f.Detail = "Opt-in, manual only (never applied automatically): cs2opt power set --plan balanced"
	}
	return []advice.Finding{f}
}
