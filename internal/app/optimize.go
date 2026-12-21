package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
)

// Step is one sub-command of an optimisation profile.
type Step struct {
	Argv     []string `json:"argv"`
	Why      string   `json:"why"`
	Class    string   `json:"class"`
	Optional bool     `json:"optional"` // failure (e.g. CS2 not installed) does not abort
}

// OptProfile is a whole-system profile composed only of class A/B steps.
// Opt-in items (power plan, HAGS, undervolt, blocker, DNS, priority) are
// intentionally absent: they must be measured individually.
//
// CS2Steps change the game's own settings (launch options, cs2_video.txt).
// They run only with --cs2-settings: those are the player's choices, and a
// Windows optimisation must not rewrite them by itself.
type OptProfile struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Steps    []Step `json:"steps"`
	CS2Steps []Step `json:"cs2Steps"`
}

func safeTweaksStep() Step {
	return Step{Argv: []string{"windows", "tweaks", "apply", "--profile", "safe", "--class", "A,B"}, Why: "safe registry tweaks, classes A/B only", Class: "A/B"}
}

func gameModeStep() Step {
	return Step{Argv: []string{"gpu", "gamemode", "--enable"}, Why: "Game Mode on (part of AMD's core parking on dual-CCD X3D)", Class: "A"}
}

func cs2Steps(profile, why, class string) []Step {
	return []Step{
		{Argv: []string{"cs2", "launch", "set", "--clean"}, Why: "remove launch options that do nothing or do harm (-noreflex and -noantilag stay)", Class: "C", Optional: true},
		{Argv: []string{"pro", "apply", profile}, Why: why, Class: class, Optional: true},
	}
}

var optProfiles = []OptProfile{
	{
		ID: "competitive", Title: "Balanced competitive (recommended)",
		Steps:    []Step{safeTweaksStep(), gameModeStep()},
		CS2Steps: cs2Steps("balanced", "V-Sync off, fullscreen, max refresh, clear image at a moderate FPS cost", "A/B"),
	},
	{
		ID: "low-latency", Title: "Lowest input latency",
		Steps: []Step{safeTweaksStep(), gameModeStep(),
			{Argv: []string{"network", "nic", "tune", "--profile", "latency"}, Why: "network adapter power saving / EEE off (class B)", Class: "B", Optional: true}},
		CS2Steps: cs2Steps("low-latency", "V-Sync off, fullscreen, GPU kept un-saturated", "A/B"),
	},
	{
		ID: "max-fps", Title: "Maximum FPS",
		Steps:    []Step{safeTweaksStep(), gameModeStep()},
		CS2Steps: cs2Steps("max-fps", "cheapest GPU settings", "B"),
	},
}

// cs2SettingsNote tells the player that their game settings were left alone.
func cs2SettingsNote(profile string) string {
	return "CS2's own settings (launch options, video settings) were not touched. See them with 'cs2opt cs2 launch analyze' and 'cs2opt cs2 video analyze'; include them with: cs2opt optimize --profile " + profile + " --cs2-settings"
}

func findOptProfile(id string) (OptProfile, bool) {
	for _, p := range optProfiles {
		if strings.EqualFold(p.ID, id) {
			return p, true
		}
	}
	return OptProfile{}, false
}

type stepResult struct {
	Step   string `json:"step"`
	Status string `json:"status"` // ok, skipped, failed
	Error  string `json:"error,omitempty"`
	// Output is the step's own --json result (its plan).
	Output json.RawMessage `json:"output,omitempty"`
}

// runStep runs one sub-command. With --json its output is captured instead of
// printed, so that stdout holds a single JSON document for the whole profile.
func runStep(a *cli.App, c *cli.Ctx, argv []string) (json.RawMessage, error) {
	if !c.Opts.JSON {
		return nil, a.RunPath(c, argv)
	}
	stdout := c.UI.Out
	var buf bytes.Buffer
	c.UI.Out = &buf
	defer func() { c.UI.Out = stdout }()
	err := a.RunPath(c, argv)
	if out := bytes.TrimSpace(buf.Bytes()); json.Valid(out) {
		return out, err
	}
	return nil, err
}

func optimizeCommand(a *cli.App) *cli.Command {
	return &cli.Command{
		Path:    "optimize",
		Summary: "Run a whole optimisation profile (competitive, low-latency, max-fps); preview unless --apply",
		Usage: "Runs each step's own preview. With --apply a restore point is created first,\n" +
			"you confirm once, and every change lands in one rollback session.\n" +
			"CS2's launch options and video settings are only changed with --cs2-settings.\n" +
			"Not included on purpose (measure individually): power plan, HAGS, GPU undervolt, server blocker, DNS, process priority.",
		Mutates: true,
		Run: func(c *cli.Ctx, args []string) error {
			fs := c.Flags("optimize", "")
			profile := fs.String("profile", "competitive", "competitive | low-latency | max-fps")
			noRP := fs.Bool("no-restore-point", false, "skip creating a Windows restore point")
			cs2Settings := fs.Bool("cs2-settings", false, "also clean CS2's launch options and apply the matching CS2 video profile (off by default)")
			if err := cli.Parse(fs, args, false); err != nil {
				return err
			}
			p, ok := findOptProfile(*profile)
			if !ok {
				return fmt.Errorf("%w: unknown profile %q (competitive, low-latency, max-fps)", cli.ErrUsage, *profile)
			}
			steps := append([]Step(nil), p.Steps...)
			if *cs2Settings {
				steps = append(steps, p.CS2Steps...)
			}
			c.UI.Header("Optimisation profile: " + p.Title)
			for i, s := range steps {
				c.UI.Printf("  %d. %-40s %s %s\n", i+1, "cs2opt "+strings.Join(s.Argv, " "), c.UI.Dim("["+s.Class+"]"), s.Why)
			}
			if c.Opts.Apply {
				if !c.Elevated {
					return cli.ErrNeedAdmin
				}
				if !c.UI.Confirm(fmt.Sprintf("Apply all %d steps? Each change is journaled and reversible with 'cs2opt rollback --last --apply'.", len(steps)), c.Opts.Yes) {
					return cli.ErrCancelled
				}
				c.Opts.Yes = true // confirmed once for the whole profile
				if !*noRP {
					if _, err := runStep(a, c, []string{"windows", "restorepoint", "create"}); err != nil {
						c.UI.Warn("restore point not created: %v", err)
						if !c.UI.Confirm("Continue without a restore point? (cs2opt's own rollback journal still records everything)", false) {
							return cli.ErrCancelled
						}
					}
				}
			}
			var results []stepResult
			failed := 0
			for _, s := range steps {
				if c.Err() != nil {
					return c.Err()
				}
				name := strings.Join(s.Argv, " ")
				out, err := runStep(a, c, s.Argv)
				r := stepResult{Step: name, Status: "ok", Output: out}
				switch {
				case err == nil:
				case errors.Is(err, cli.ErrCancelled):
					return err
				case s.Optional:
					r.Status, r.Error = "skipped", err.Error()
					c.UI.Warn("skipped %s: %v", name, err)
				default:
					r.Status, r.Error = "failed", err.Error()
					failed++
					c.UI.Fail("%s: %v", name, err)
				}
				results = append(results, r)
			}
			if c.Opts.JSON {
				_ = c.UI.EmitJSON(results)
			}
			extra := ""
			if *cs2Settings {
				extra = " --cs2-settings"
			} else {
				c.UI.Info("%s", cs2SettingsNote(p.ID))
			}
			if !c.Opts.Apply {
				c.UI.Info("this was a preview of all steps. Measure first: cs2opt benchmark run --runs 5 --label baseline; then: cs2opt optimize --profile %s%s --apply", p.ID, extra)
			} else {
				c.UI.Info("done. Measure again: cs2opt benchmark run --runs 5 --label %s, then: cs2opt benchmark compare baseline %s", p.ID, p.ID)
			}
			if failed > 0 {
				return fmt.Errorf("%d step(s) failed", failed)
			}
			return nil
		},
	}
}
