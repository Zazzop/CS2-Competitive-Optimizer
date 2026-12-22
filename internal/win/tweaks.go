package win

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

// EntryStatus is the state of one registry value of a tweak.
type EntryStatus struct {
	Target  string        `json:"target"`
	Current core.RegValue `json:"current"`
	Desired core.RegValue `json:"desired"`
	OK      bool          `json:"ok"`
	Skip    string        `json:"skip,omitempty"`
}

// TweakStatus is the evaluated state of a tweak on this PC.
type TweakStatus struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Class       string        `json:"class"`
	ClassMean   string        `json:"classMeaning"`
	Profile     string        `json:"profile"`
	Category    string        `json:"category"`
	Confidence  string        `json:"confidence"`
	State       string        `json:"state"` // applied, not-applied, partial, skipped
	Computed    bool          `json:"computed,omitempty"`
	Reboot      bool          `json:"requiresReboot,omitempty"`
	Impact      string        `json:"impact"`
	Risks       string        `json:"risks"`
	Reversible  string        `json:"reversible"`
	Sources     []string      `json:"sources"`
	Entries     []EntryStatus `json:"entries"`
	Description string        `json:"description"`
}

// ClassMeaning explains the tweak evidence classes (research §0).
func ClassMeaning(c string) string {
	switch c {
	case "A":
		return "proven: documented mechanism removing a real interruption/overhead"
	case "B":
		return "hardware-dependent: real but situational (hardware/config dependent or desktop-only)"
	case "C":
		return "neutral/negligible for performance: privacy, UI, quality of life, or placebo"
	case "D":
		return "potential regression"
	case "E":
		return "experimental: unproven, opt-in only"
	}
	return "rejected"
}

func target(r RegEntry) string { return fmt.Sprintf(`%s\%s\%s`, r.Hive, r.Path, r.Name) }

// absentIsDesired lists tweaks whose Windows default (value absent) already
// is the desired state; they are only written when the value is set otherwise.
var absentIsDesired = map[string]bool{"game-mode-on": true}

// desired computes the wanted value for one entry, honouring COMPUTED tweaks.
func desired(t Tweak, r RegEntry, cur core.RegValue) (core.RegValue, string, error) {
	if !cur.Exists && absentIsDesired[t.ID] {
		return cur, "", nil
	}
	switch {
	case t.computedFlagsDef != "":
		v, note, ok := ClearFlagBit(cur, t.computedFlagsDef)
		if !ok {
			return cur, note, nil
		}
		return v, "", nil
	case t.computedMerge:
		base := ""
		if cur.Exists && (cur.Type == "SZ" || cur.Type == "EXPAND_SZ") {
			base = cur.Str
		} else if cur.Exists {
			return cur, "existing value has unexpected type " + cur.Type, nil
		}
		v := core.String(MergeToken(base, "SwapEffectUpgradeEnable", "1"))
		if cur.Exists && cur.Type == "EXPAND_SZ" {
			v.Type = "EXPAND_SZ"
		}
		// Already contains the token with value 1 => leave the string as is.
		if cur.Exists && strings.Contains(strings.ReplaceAll(strings.ToLower(cur.Str), " ", ""), "swapeffectupgradeenable=1;") {
			return cur, "", nil
		}
		return v, "", nil
	}
	v, err := r.Desired()
	return v, "", err
}

// Evaluate reads the current state of a tweak.
func Evaluate(reg core.Registry, t Tweak) TweakStatus {
	st := TweakStatus{ID: t.ID, Title: t.Title, Class: t.Class, ClassMean: ClassMeaning(t.Class), Profile: t.Profile,
		Category: t.Category, Confidence: t.Confidence, Computed: t.Computed(), Reboot: t.RequiresReboot,
		Impact: t.Impact, Risks: t.Risks, Sources: t.Sources, Description: t.Description,
		Reversible: "yes — previous value (or its absence) is journaled; cs2opt rollback restores it"}
	if t.ID == "recall-snapshots-off" {
		st.Reversible += " (but snapshots deleted while the policy was on do not come back)"
	}
	ok, skipped := 0, 0
	for _, r := range t.Registry {
		cur, err := reg.Get(r.Hive, r.Path, r.Name)
		es := EntryStatus{Target: target(r), Current: cur}
		if err != nil {
			es.Skip = "read error: " + err.Error()
			skipped++
			st.Entries = append(st.Entries, es)
			continue
		}
		want, skip, err := desired(t, r, cur)
		if err != nil {
			es.Skip = err.Error()
			skipped++
		} else if skip != "" {
			es.Skip = skip
			es.Desired = cur
			skipped++
		} else {
			es.Desired = want
			es.OK = cur.Equal(want)
			if es.OK {
				ok++
			}
		}
		st.Entries = append(st.Entries, es)
	}
	switch {
	case skipped > 0 && ok+skipped == len(t.Registry) && ok == 0:
		st.State = "skipped"
	case ok == len(t.Registry):
		st.State = "applied"
	case ok == 0 && skipped == 0:
		st.State = "not-applied"
	default:
		st.State = "partial"
	}
	return st
}

// Selection filters the catalog.
type Selection struct {
	Profile    string   // safe|moderate|advanced (cumulative); "" = all
	Classes    []string // nil = all
	IDs        []string // explicit ids (override profile/class)
	Categories []string
}

func profileRank(p string) int {
	switch p {
	case "safe":
		return 1
	case "moderate":
		return 2
	case "advanced":
		return 3
	}
	return 0
}

// Select returns the catalog tweaks matching sel.
func Select(sel Selection) ([]Tweak, error) {
	if sel.Profile != "" && profileRank(sel.Profile) == 0 {
		return nil, fmt.Errorf("%w: --profile must be safe, moderate or advanced", cli.ErrUsage)
	}
	var out []Tweak
	if len(sel.IDs) > 0 {
		for _, id := range sel.IDs {
			found := false
			for _, t := range catalog {
				if strings.EqualFold(t.ID, id) {
					out = append(out, t)
					found = true
				}
			}
			for _, t := range retiredTweaks {
				if strings.EqualFold(t.ID, id) {
					return nil, fmt.Errorf("%w: %s is no longer offered. %s", cli.ErrUsage, t.ID, t.Retired)
				}
			}
			if !found {
				return nil, fmt.Errorf("%w: unknown tweak id %q (see: cs2opt windows tweaks list)", cli.ErrUsage, id)
			}
		}
		return out, nil
	}
	for _, t := range catalog {
		if sel.Profile != "" && profileRank(t.Profile) > profileRank(sel.Profile) {
			continue
		}
		if len(sel.Classes) > 0 && !containsFold(sel.Classes, t.Class) {
			continue
		}
		if len(sel.Categories) > 0 && !containsFold(sel.Categories, t.Category) {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(strings.TrimSpace(x), s) {
			return true
		}
	}
	return false
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// TweakList is the result of `windows tweaks list`.
type TweakList struct {
	Tweaks  []TweakStatus `json:"tweaks"`
	Applied int           `json:"applied"`
	Total   int           `json:"total"`
}

func (l TweakList) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, t := range l.Tweaks {
		rows = append(rows, []string{t.ID, t.Class, t.Profile, t.Category, t.State, t.Confidence, t.Title, t.Impact, t.Risks})
	}
	return []string{"id", "class", "profile", "category", "state", "confidence", "title", "impact", "risks"}, rows
}

func tweakCommands() []*cli.Command {
	return []*cli.Command{
		{Path: "windows tweaks list", Summary: "Registry tweak catalog with class, evidence, risk and current state", Run: runTweaksList},
		{Path: "windows tweaks apply", Summary: "Apply catalog tweaks by profile/class or id (journaled, reversible)", Mutates: true, Run: runTweaksApply,
			Usage: "Examples:\n  cs2opt windows tweaks apply --profile safe            (classes A,B by default)\n  cs2opt windows tweaks apply --profile moderate --class A,B,D --apply\n  cs2opt windows tweaks apply --id sticky-keys-hotkey-off,game-dvr-background-recording-off --apply\nUndo with: cs2opt rollback <session> --apply"},
		{Path: "windows tweaks defaults", Summary: "Reset known placebo tweaks (SystemResponsiveness, NetworkThrottlingIndex, MMCSS Games, ...) to Windows defaults", Mutates: true, Run: runTweaksDefaults},
	}
}

func selectionFlags(c *cli.Ctx, path, usage string, args []string) (Selection, bool, error) {
	fs := c.Flags(path, usage)
	profile := fs.String("profile", "", "safe | moderate | advanced (cumulative)")
	class := fs.String("class", "", "comma-separated classes, e.g. A,B")
	ids := fs.String("id", "", "comma-separated tweak ids")
	cat := fs.String("category", "", "comma-separated categories")
	verbose := fs.Bool("details", false, "show reason/impact/risk for every tweak")
	if err := cli.Parse(fs, args, false); err != nil {
		return Selection{}, false, err
	}
	return Selection{Profile: strings.ToLower(*profile), Classes: splitList(strings.ToUpper(*class)),
		IDs: splitList(*ids), Categories: splitList(*cat)}, *verbose, nil
}

func runTweaksList(c *cli.Ctx, args []string) error {
	sel, details, err := selectionFlags(c, "windows tweaks list", "", args)
	if err != nil {
		return err
	}
	ts, err := Select(sel)
	if err != nil {
		return err
	}
	var res TweakList
	for _, t := range ts {
		st := Evaluate(c.Reg, t)
		if st.State == "applied" {
			res.Applied++
		}
		res.Tweaks = append(res.Tweaks, st)
	}
	res.Total = len(res.Tweaks)
	return c.Emit(res, func() {
		u := c.UI
		u.Header(fmt.Sprintf("Windows tweak catalog — %d/%d applied", res.Applied, res.Total))
		var rows [][]string
		for _, t := range res.Tweaks {
			state := t.State
			switch t.State {
			case "applied":
				state = u.Green(state)
			case "skipped":
				state = u.Yellow(state)
			}
			flags := ""
			if t.Computed {
				flags += "computed "
			}
			if t.Reboot {
				flags += "reboot"
			}
			rows = append(rows, []string{t.ID, t.Class, t.Profile, t.Confidence, state, t.Title, flags})
		}
		u.Table([]string{"ID", "CLASS", "PROFILE", "CONF", "STATE", "TITLE", "NOTES"}, rows)
		u.Println("Classes: A proven · B hardware-dependent · C neutral/negligible (privacy, UI, placebo) · D potential regression · E experimental")
		if details {
			for _, t := range res.Tweaks {
				u.Header(t.ID + " — " + t.Title)
				u.KV([][2]string{{"Class", t.Class + " (" + t.ClassMean + ")"}, {"Impact", t.Impact}, {"Risks", t.Risks},
					{"Reversible", t.Reversible}, {"Sources", strings.Join(t.Sources, " ")}})
				for _, e := range t.Entries {
					line := fmt.Sprintf("  %s: %s → %s", e.Target, e.Current, e.Desired)
					if e.Skip != "" {
						line += "  (skip: " + e.Skip + ")"
					}
					u.Println(line)
				}
			}
		} else {
			u.Info("details per tweak (reason, impact, risk, sources): add --details or --json")
		}
	})
}

func runTweaksApply(c *cli.Ctx, args []string) error {
	sel, _, err := selectionFlags(c, "windows tweaks apply", "", args)
	if err != nil {
		return err
	}
	if sel.Profile == "" && len(sel.IDs) == 0 {
		return fmt.Errorf("%w: choose --profile safe|moderate|advanced or --id a,b", cli.ErrUsage)
	}
	if len(sel.IDs) == 0 && len(sel.Classes) == 0 {
		sel.Classes = []string{"A", "B"}
		c.UI.Info("no --class given: applying classes A and B only (add --class A,B,D for privacy/UI tweaks)")
	}
	ts, err := Select(sel)
	if err != nil {
		return err
	}
	return ApplyTweaks(c, ts)
}

// ApplyTweaks previews/applies tweaks through the safety gate. Exported so
// the lead's `optimize` command can reuse it.
func ApplyTweaks(c *cli.Ctx, ts []Tweak) error {
	plan := cli.Plan{Title: "Windows registry tweaks"}
	type item struct {
		t    Tweak
		r    RegEntry
		want core.RegValue
	}
	var items []item
	var warn []string
	var skipped []string
	for _, t := range ts {
		st := Evaluate(c.Reg, t)
		for i, e := range st.Entries {
			if e.Skip != "" {
				skipped = append(skipped, t.ID+": "+e.Skip)
				continue
			}
			if e.OK {
				continue
			}
			items = append(items, item{t, t.Registry[i], e.Desired})
			note := fmt.Sprintf("%s [class %s]", t.ID, t.Class)
			if t.RequiresReboot {
				note += " reboot/sign-out"
			}
			plan.Changes = append(plan.Changes, cli.Change{Target: e.Target, From: e.Current.String(), To: e.Desired.String(), Note: note})
		}
		if t.Class == "C" || t.Class == "D" || t.Class == "E" {
			warn = append(warn, t.ID+" is class "+t.Class+" (no proven FPS/latency benefit): "+t.Impact)
		}
		if t.Profile != "safe" && st.State != "applied" {
			warn = append(warn, t.ID+" risk: "+t.Risks)
		}
	}
	for _, s := range skipped {
		c.UI.Warn("skipped %s", s)
	}
	sort.Strings(warn)
	plan.Warning = strings.Join(warn, "\n")
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	liveIDs := map[string]bool{}
	for _, it := range items {
		if _, err := journal.SetRegistry(c, ss, c.Reg, it.r.Hive, it.r.Path, it.r.Name, it.want); err != nil {
			return fmt.Errorf("%s: %w", it.t.ID, err)
		}
		liveIDs[it.t.ID] = true
	}
	for id := range liveIDs {
		if err := Live.Apply(id); err != nil {
			c.UI.Warn("%s: written to the registry, but live apply failed (%v) — takes effect at next sign-in", id, err)
		}
	}
	plan.Applied = true
	c.UI.OK("%d registry value(s) changed", len(items))
	c.UI.Info("mouse/accessibility changes are applied live; after a rollback they revert at next sign-in")
	return nil
}

// LiveApplier pushes registry-backed user settings to the running session.
type LiveApplier interface {
	Apply(tweakID string) error
}

// Live is swapped in tests.
var Live LiveApplier = spiLive{}

// ------------------------------------------------------------ placebo reset

// PlaceboDefault is a known placebo tweak and its Windows default.
type PlaceboDefault struct {
	Hive, Path, Name string
	Default          core.RegValue
	Also             []core.RegValue // other values Windows itself writes (treated as default)
	Why              string
}

var placeboDefaults = []PlaceboDefault{
	{"HKLM", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile`, "SystemResponsiveness", core.Dword(20), nil,
		"Microsoft: values below 10 count as 20; only threads registered with MMCSS are affected, and CS2's engine does not seem to register"},
	{"HKLM", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile`, "NetworkThrottlingIndex", core.Dword(10), nil,
		"throttles non-multimedia packet processing only while MMCSS playback runs; no CS2 evidence"},
	{"HKLM", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile\Tasks\Games`, "GPU Priority", core.Dword(8), nil,
		"MS: 'This priority is not yet used'"},
	{"HKLM", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile\Tasks\Games`, "Priority", core.Dword(2), nil,
		"only for threads registered with the MMCSS Games task"},
	{"HKLM", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile\Tasks\Games`, "Scheduling Category", core.String("Medium"), nil,
		"only for threads registered with the MMCSS Games task"},
	{"HKLM", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile\Tasks\Games`, "SFIO Priority", core.String("Normal"), nil,
		"MS: 'This value is not used'"},
	{"HKLM", `SYSTEM\CurrentControlSet\Control\PriorityControl`, "Win32PrioritySeparation", core.Dword(2), []core.RegValue{core.Dword(0x26)},
		"2 and 0x26 both mean the Windows 'Programs' setting; no other value has evidence for games"},
	{"HKLM", `SYSTEM\CurrentControlSet\Control\PriorityControl`, "IRQ8Priority", core.Absent(), nil,
		"no effect on modern Windows (myth)"},
	{"HKLM", `SYSTEM\CurrentControlSet\Control\Session Manager\kernel`, "GlobalTimerResolutionRequests", core.Absent(), nil,
		"raises idle power; CS2 asks for its own fine timer"},
	{"HKLM", `SYSTEM\CurrentControlSet\Control\Power\PowerThrottling`, "PowerThrottlingOff", core.Absent(), nil,
		"foreground game is never throttled; can push background work to P-cores"},
}

// PlaceboFinding is one placebo value found on this PC.
type PlaceboFinding struct {
	Target  string        `json:"target"`
	Current core.RegValue `json:"current"`
	Default core.RegValue `json:"default"`
	Why     string        `json:"why"`
}

// FindPlacebo lists placebo tweaks that differ from Windows defaults.
func FindPlacebo(reg core.Registry) []PlaceboFinding {
	var out []PlaceboFinding
	for _, p := range placeboDefaults {
		cur, err := reg.Get(p.Hive, p.Path, p.Name)
		if err != nil || !cur.Exists {
			continue // absent: Windows uses its built-in default
		}
		if cur.Equal(p.Default) {
			continue
		}
		isDef := false
		for _, a := range p.Also {
			if cur.Equal(a) {
				isDef = true
			}
		}
		if isDef {
			continue
		}
		out = append(out, PlaceboFinding{Target: fmt.Sprintf(`%s\%s\%s`, p.Hive, p.Path, p.Name), Current: cur, Default: p.Default, Why: p.Why})
	}
	return out
}

func runTweaksDefaults(c *cli.Ctx, args []string) error {
	fs := c.Flags("windows tweaks defaults", "Resets known placebo registry tweaks (set by 'gaming tweak' guides) to the Windows defaults.")
	placebo := fs.Bool("placebo", false, "required: reset the known placebo tweaks")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if !*placebo {
		return fmt.Errorf("%w: add --placebo (the only supported set)", cli.ErrUsage)
	}
	found := FindPlacebo(c.Reg)
	plan := cli.Plan{Title: "Reset placebo tweaks to Windows defaults"}
	for _, f := range found {
		plan.Changes = append(plan.Changes, cli.Change{Target: f.Target, From: f.Current.String(), To: f.Default.String(), Note: f.Why})
	}
	plan.Warning = "Most of these need a reboot to take effect. Undo with cs2opt rollback."
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for _, p := range placeboDefaults {
		for _, f := range found {
			if f.Target == fmt.Sprintf(`%s\%s\%s`, p.Hive, p.Path, p.Name) {
				if _, err := journal.SetRegistry(c, ss, c.Reg, p.Hive, p.Path, p.Name, p.Default); err != nil {
					return err
				}
			}
		}
	}
	c.UI.OK("%d value(s) reset to Windows defaults (reboot recommended)", len(found))
	return nil
}
