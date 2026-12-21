package cs2

import (
	"fmt"
	"os"
	"strings"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/vdf"
)

// Verdict on one launch option.
type Verdict string

const (
	Useful     Verdict = "useful"     // supported, documented/reproducible effect
	Neutral    Verdict = "neutral"    // supported, preference only
	Redundant  Verdict = "redundant"  // no effect in CS2 or duplicates a default/setting
	Deprecated Verdict = "deprecated" // CS:GO/Source 1 era, ignored by CS2
	Harmful    Verdict = "harmful"    // supported but likely to hurt
	Unknown    Verdict = "unknown"
)

// LaunchOpt is a catalog entry.
type LaunchOpt struct {
	Name    string       `json:"name"`
	Verdict Verdict      `json:"verdict"`
	Class   advice.Class `json:"class"`
	Why     string       `json:"why"`
	Source  string       `json:"source,omitempty"`
}

const (
	srcValveS2  = "https://developer.valvesoftware.com/wiki/Command_line_options_(Source_2)"
	srcAveYo    = "https://github.com/AveYo/Gaming/blob/main/CS2_launcher.bat"
	srcResearch = "docs/OPTIMIZATION_RESEARCH.md#launch-options"
)

// launchCatalog: conservative, evidence-first. Anything not listed is
// reported as "unknown" rather than guessed.
var launchCatalog = []LaunchOpt{
	{"-fullscreen", Neutral, advice.ClassNeutral, "forces exclusive fullscreen; same as the in-game Display Mode setting", srcAveYo},
	{"-coop_fullscreen", Neutral, advice.ClassNeutral, "forces fullscreen-windowed; verify PresentMode with a benchmark", srcAveYo},
	{"-sw", Neutral, advice.ClassNeutral, "windowed mode", srcValveS2},
	{"-windowed", Neutral, advice.ClassNeutral, "windowed mode", srcValveS2},
	{"-width", Neutral, advice.ClassNeutral, "forces resolution width; normally set in-game", srcValveS2},
	{"-w", Neutral, advice.ClassNeutral, "forces resolution width; normally set in-game", srcValveS2},
	{"-height", Neutral, advice.ClassNeutral, "forces resolution height; normally set in-game", srcValveS2},
	{"-h", Neutral, advice.ClassNeutral, "forces resolution height; normally set in-game", srcValveS2},
	{"-refresh", Useful, advice.ClassHardware, "forces the refresh rate when CS2 picks a lower one than the monitor supports (check with 'cs2opt display analyze')", srcAveYo},
	{"-freq", Useful, advice.ClassHardware, "alias of -refresh", srcValveS2},
	{"-sdl_displayindex", Neutral, advice.ClassNeutral, "selects the monitor on multi-monitor setups", srcAveYo},
	{"-console", Neutral, advice.ClassNeutral, "opens the developer console at start (preference)", srcValveS2},
	{"-language", Neutral, advice.ClassNeutral, "UI language (preference)", srcValveS2},
	{"+exec", Neutral, advice.ClassNeutral, "executes a config (e.g. +exec autoexec) — fine if you keep an autoexec", srcValveS2},
	{"-vulkan", Neutral, advice.ClassExperimental, "Vulkan renderer instead of DX11; hardware/driver dependent — benchmark both before keeping it", srcValveS2},
	{"-noreflex", Harmful, advice.ClassRegression, "disables NVIDIA Reflex (removes a documented latency reduction); only for troubleshooting", srcAveYo},
	{"-noantilag", Harmful, advice.ClassRegression, "disables AMD Anti-Lag; only for troubleshooting", srcAveYo},
	{"-allow_third_party_software", Harmful, advice.ClassRegression, "lets third-party software inject into CS2 (disables trusted mode); only needed for some capture/overlay tools and may affect Trust Factor", "https://help.steampowered.com/faqs/view/09A0-4879-4353-EF95"},
	{"-insecure", Harmful, advice.ClassRegression, "disables VAC: you cannot join secure (matchmaking/Premier) servers", srcValveS2},
	{"-threads", Harmful, advice.ClassRegression, "overrides the engine's automatic thread count; wrong values reduce performance", srcResearch},
	{"-high", Redundant, advice.ClassNeutral, "sets High process priority; no reproducible FPS gain in CS2 and can starve audio/input threads", srcResearch},
	{"-novid", Redundant, advice.ClassNeutral, "CS2 has no intro video; harmless but does nothing", srcResearch},
	{"-nojoy", Redundant, advice.ClassNeutral, "skips joystick init; no measurable effect", srcResearch},
	{"-tickrate", Redundant, advice.ClassNeutral, "only affects servers you host locally; matchmaking/FACEIT use their own tick", srcResearch},
	{"+fps_max", Redundant, advice.ClassNeutral, "valid, but better kept in-game/autoexec; see 'cs2opt cs2 video analyze'", srcResearch},
	{"+cl_updaterate", Deprecated, advice.ClassNeutral, "CS:GO networking cvar; does not exist in CS2", srcConvars},
	{"+cl_cmdrate", Deprecated, advice.ClassNeutral, "CS:GO networking cvar; does not exist in CS2", srcConvars},
	{"+cl_interp", Deprecated, advice.ClassNeutral, "only prints the current value in CS2; it cannot be set", srcConvars},
	{"+cl_interp_ratio", Deprecated, advice.ClassNeutral, "controlled by cl_net_buffer_ticks in CS2; Valve says not to change it directly", srcConvars},
	{"+rate", Redundant, advice.ClassNeutral, "CS2 already defaults to 786432, the value most guides tell you to set", srcResearch},
	{"+mat_queue_mode", Deprecated, advice.ClassNeutral, "Source 1 material system; does not exist in CS2", srcConvars},
	{"+cl_forcepreload", Deprecated, advice.ClassNeutral, "CS:GO only", srcResearch},
	{"+r_dynamic", Deprecated, advice.ClassNeutral, "CS:GO only", srcResearch},
	{"-d3d9ex", Deprecated, advice.ClassNeutral, "DirectX 9 option; CS2 is DX11/Vulkan", srcResearch},
	{"-nod3d9ex", Deprecated, advice.ClassNeutral, "DirectX 9 option; CS2 is DX11/Vulkan", srcResearch},
	{"-nod3d9ex1", Deprecated, advice.ClassNeutral, "DirectX 9 option; CS2 is DX11/Vulkan", srcResearch},
	{"-dxlevel", Deprecated, advice.ClassNeutral, "Source 1 only", srcResearch},
	{"-processheap", Deprecated, advice.ClassNeutral, "CS:GO era heap tweak", srcResearch},
	{"-heapsize", Deprecated, advice.ClassNeutral, "Source 1 only", srcResearch},
	{"-limitvsconst", Deprecated, advice.ClassNeutral, "Source 1 only", srcResearch},
	{"-softparticlesdefaultoff", Deprecated, advice.ClassNeutral, "Source 1 only", srcResearch},
	{"-forcenovsync", Deprecated, advice.ClassNeutral, "Source 1 only; use the in-game V-Sync setting", srcResearch},
	{"-noaafonts", Deprecated, advice.ClassNeutral, "Source 1 only", srcResearch},
	{"-noforcemaccel", Deprecated, advice.ClassNeutral, "CS:GO mouse option; CS2 always uses raw input", srcResearch},
	{"-noforcemparms", Deprecated, advice.ClassNeutral, "CS:GO mouse option; CS2 always uses raw input", srcResearch},
	{"-noforcemspd", Deprecated, advice.ClassNeutral, "CS:GO mouse option; CS2 always uses raw input", srcResearch},
	{"-useforcedmparms", Deprecated, advice.ClassNeutral, "CS:GO mouse option; CS2 always uses raw input", srcResearch},
	{"-preload", Deprecated, advice.ClassNeutral, "CS:GO only", srcResearch},
	{"-lv", Deprecated, advice.ClassNeutral, "low-violence mode from CS:GO", srcResearch},
	{"-mem", Deprecated, advice.ClassNeutral, "Source 1 only", srcResearch},
	{"-maxmem", Deprecated, advice.ClassNeutral, "Source 1 only", srcResearch},
}

func catalogEntry(name string) (LaunchOpt, bool) {
	for _, o := range launchCatalog {
		if strings.EqualFold(o.Name, name) {
			return o, true
		}
	}
	return LaunchOpt{}, false
}

// Token is one option with its argument(s).
type Token struct {
	Name string   `json:"name"`
	Args []string `json:"args,omitempty"`
}

func (t Token) String() string { return strings.TrimSpace(t.Name + " " + strings.Join(t.Args, " ")) }

// SplitLaunch tokenises a launch option string: each -flag or +cvar starts a
// new token; following bare words are its arguments. Quotes are honoured.
func SplitLaunch(s string) []Token {
	var words []string
	var cur strings.Builder
	inQ := false
	for _, r := range s {
		switch {
		case r == '"':
			inQ = !inQ
		case (r == ' ' || r == '\t') && !inQ:
			if cur.Len() > 0 {
				words = append(words, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		words = append(words, cur.String())
	}
	var toks []Token
	for _, w := range words {
		if (strings.HasPrefix(w, "-") || strings.HasPrefix(w, "+")) && !isNumber(w) {
			toks = append(toks, Token{Name: w})
			continue
		}
		if len(toks) == 0 {
			toks = append(toks, Token{Name: w})
			continue
		}
		toks[len(toks)-1].Args = append(toks[len(toks)-1].Args, w)
	}
	return toks
}

func isNumber(s string) bool {
	s = strings.TrimLeft(s, "+-")
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

// LaunchAnalysis is the result of analysing a launch option string.
type LaunchAnalysis struct {
	Raw         string        `json:"raw"`
	Options     []AnalyzedOpt `json:"options"`
	Recommended string        `json:"recommended"`
	Duplicates  []string      `json:"duplicates,omitempty"`
}

// AnalyzedOpt is one option with its verdict.
type AnalyzedOpt struct {
	Token
	Verdict Verdict      `json:"verdict"`
	Class   advice.Class `json:"class"`
	Why     string       `json:"why"`
	Source  string       `json:"source,omitempty"`
	Keep    bool         `json:"keep"`
}

func (a LaunchAnalysis) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, o := range a.Options {
		rows = append(rows, []string{o.Token.String(), string(o.Verdict), string(o.Class), fmt.Sprint(o.Keep), o.Why})
	}
	return []string{"option", "verdict", "class", "keep", "reason"}, rows
}

// AnalyzeLaunch classifies every option and proposes a cleaned string that
// keeps useful/neutral/unknown options (unknown = user's call) and drops
// deprecated, redundant and harmful ones.
func AnalyzeLaunch(raw string) LaunchAnalysis {
	a := LaunchAnalysis{Raw: raw}
	seen := map[string]bool{}
	var keep []string
	for _, t := range SplitLaunch(raw) {
		e, ok := catalogEntry(t.Name)
		if !ok {
			e = LaunchOpt{Name: t.Name, Verdict: Unknown, Why: "not in the evidence catalog — kept, verify it yourself"}
		}
		key := strings.ToLower(t.Name)
		dup := seen[key] && !strings.EqualFold(t.Name, "+exec")
		seen[key] = true
		k := !dup && (e.Verdict == Useful || e.Verdict == Neutral || e.Verdict == Unknown)
		if dup {
			a.Duplicates = append(a.Duplicates, t.Name)
		}
		a.Options = append(a.Options, AnalyzedOpt{Token: t, Verdict: e.Verdict, Class: e.Class, Why: e.Why, Source: e.Source, Keep: k})
		if k {
			keep = append(keep, t.String())
		}
	}
	a.Recommended = strings.Join(keep, " ")
	return a
}

// readLaunchOptions returns the CS2 launch options for a user from localconfig.vdf.
func readLaunchOptions(path string) (string, *vdf.Node, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", nil, err
	}
	root, err := vdf.ParseString(string(b))
	if err != nil {
		return "", nil, fmt.Errorf("localconfig.vdf: %w", err)
	}
	return appsNode(root).String("730", "LaunchOptions"), root, nil
}

func appsNode(root *vdf.Node) *vdf.Node {
	steamN := root.Ensure("UserLocalConfigStore").Ensure("Software").Ensure("Valve").Ensure("Steam")
	if n := steamN.Get("apps"); n != nil && n.IsObject {
		return n
	}
	return steamN.Ensure("apps")
}

func launchCommands() []*cli.Command {
	return []*cli.Command{
		{Path: "cs2 launch analyze", Summary: "Classify current launch options: useful / deprecated / redundant / harmful", Run: runLaunchAnalyze},
		{Path: "cs2 launch set", Summary: "Write cleaned or custom launch options to Steam (Steam must be closed)", Mutates: true, Run: runLaunchSet},
		{Path: "cs2 launch catalog", Summary: "Show the launch-option evidence catalog", Run: func(c *cli.Ctx, args []string) error {
			if err := cli.Parse(c.Flags("cs2 launch catalog", ""), args, false); err != nil {
				return err
			}
			return c.Emit(launchCatalog, func() {
				var rows [][]string
				for _, o := range launchCatalog {
					rows = append(rows, []string{o.Name, string(o.Verdict), string(o.Class), o.Why})
				}
				c.UI.Table([]string{"OPTION", "VERDICT", "CLASS", "WHY"}, rows)
			})
		}},
	}
}

func launchTarget(c *cli.Ctx, account string) (path string, err error) {
	in, err := detect(c)
	if in == nil {
		return "", err
	}
	u, err := in.PrimaryUser(account)
	if err != nil {
		return "", err
	}
	return in.LocalConfigPath(u), nil
}

func runLaunchAnalyze(c *cli.Ctx, args []string) error {
	fs := c.Flags("cs2 launch analyze", "Reads Steam's localconfig.vdf, or analyses --options directly.")
	opts := fs.String("options", "", "analyse this string instead of the installed launch options")
	account := fs.String("user", "", "Steam account id (default: most recent)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	raw := *opts
	if raw == "" {
		path, err := launchTarget(c, *account)
		if err != nil {
			return err
		}
		raw, _, err = readLaunchOptions(path)
		if err != nil {
			return fmt.Errorf("cannot read launch options: %w", err)
		}
	}
	a := AnalyzeLaunch(raw)
	return c.Emit(a, func() { renderLaunch(c, a) })
}

func renderLaunch(c *cli.Ctx, a LaunchAnalysis) {
	u := c.UI
	u.Header("CS2 launch options")
	u.KV([][2]string{{"Current", orNA(a.Raw)}, {"Recommended", orNA(a.Recommended)}})
	if len(a.Options) == 0 {
		u.Info("no launch options set — that is fine; CS2 needs none for competitive play")
		return
	}
	var rows [][]string
	for _, o := range a.Options {
		v := string(o.Verdict)
		switch o.Verdict {
		case Harmful:
			v = u.Red(v)
		case Deprecated, Redundant:
			v = u.Yellow(v)
		case Useful:
			v = u.Green(v)
		}
		rows = append(rows, []string{o.Token.String(), v, string(o.Class), o.Why})
	}
	u.Table([]string{"OPTION", "VERDICT", "CLASS", "WHY"}, rows)
	if a.Recommended != a.Raw {
		u.Info("apply the cleaned string with: cs2opt cs2 launch set --clean --apply   (Steam must be closed)")
	}
}

func runLaunchSet(c *cli.Ctx, args []string) error {
	fs := c.Flags("cs2 launch set", "Either --clean (drop deprecated/redundant/harmful) or --options \"...\".")
	clean := fs.Bool("clean", false, "use the recommended cleaned string")
	opts := fs.String("options", "", "exact launch options to set (\"\" with --clear)")
	clear := fs.Bool("clear", false, "remove all launch options")
	account := fs.String("user", "", "Steam account id (default: most recent)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	n := 0
	for _, b := range []bool{*clean, *opts != "", *clear} {
		if b {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("%w: choose exactly one of --clean, --options, --clear", cli.ErrUsage)
	}
	path, err := launchTarget(c, *account)
	if err != nil {
		return err
	}
	cur, root, err := readLaunchOptions(path)
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", path, err)
	}
	want := *opts
	if *clean {
		want = AnalyzeLaunch(cur).Recommended
	}
	if *clear {
		want = ""
	}
	for _, o := range AnalyzeLaunch(want).Options {
		if o.Verdict == Harmful {
			c.UI.Warn("%s is classified harmful: %s", o.Token.Name, o.Why)
		}
	}
	plan := cli.Plan{Title: "CS2 launch options", Warning: "Steam must be fully closed, or it overwrites localconfig.vdf on exit."}
	if want != cur {
		plan.Changes = []cli.Change{{Target: path, From: orNA(cur), To: orNA(want), Note: "localconfig.vdf apps\\730\\LaunchOptions"}}
	}
	if c.Opts.Apply && len(plan.Changes) > 0 {
		if err := requireClosed(c, true); err != nil {
			return err
		}
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	app := appsNode(root).Ensure("730")
	if want == "" {
		app.Delete("LaunchOptions")
	} else {
		app.Set("LaunchOptions", want)
	}
	if err := journal.WriteFile(c, ss, path, []byte(vdf.Marshal(root))); err != nil {
		return err
	}
	c.UI.OK("launch options updated; start Steam and check CS2 › Properties › Launch Options")
	return nil
}

func init() {
	advice.Register(advice.Check{Name: "cs2-launch-options", Module: "cs2", Run: checkLaunch})
}

func checkLaunch(c *cli.Ctx) ([]advice.Finding, error) {
	path, err := launchTarget(c, "")
	if err != nil {
		return []advice.Finding{{ID: "cs2-not-found", Title: "CS2 installation not found — CS2 checks skipped", Severity: advice.Info, Current: "not found", Detail: err.Error(), Fix: "cs2opt cs2 detect"}}, nil
	}
	raw, _, err := readLaunchOptions(path)
	if err != nil {
		return nil, nil // no localconfig yet: nothing to analyse
	}
	var out []advice.Finding
	for _, o := range AnalyzeLaunch(raw).Options {
		switch o.Verdict {
		case Harmful:
			out = append(out, advice.Finding{ID: "launch-" + strings.Trim(o.Token.Name, "-+"), Title: "Harmful launch option " + o.Token.Name,
				Severity: advice.Warning, Class: o.Class, Current: o.Token.String(), Expected: "removed", Detail: o.Why,
				Fix: "cs2opt cs2 launch set --clean --apply", Sources: []string{o.Source}})
		case Deprecated, Redundant:
			out = append(out, advice.Finding{ID: "launch-" + strings.Trim(o.Token.Name, "-+"), Title: "Useless launch option " + o.Token.Name,
				Severity: advice.Info, Class: advice.ClassNeutral, Current: o.Token.String(), Expected: "removed", Detail: o.Why,
				Fix: "cs2opt cs2 launch set --clean --apply"})
		}
	}
	return out, nil
}
