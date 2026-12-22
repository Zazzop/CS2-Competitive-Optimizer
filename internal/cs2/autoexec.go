package cs2

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/journal"
)

// autoexecAllowed is the allowlist of convars cs2opt will write, with what
// each does. Only numeric values are ever written.
var autoexecAllowed = map[string]string{
	"fps_max":                                      "frame-rate cap (0 = unlimited; default 400); applies at game start or in the main menu, CS2 ignores changes while you are on a server",
	"fps_max_ui":                                   "menu frame-rate cap (default 200)",
	"cl_hud_telemetry_frametime_show":              "show frame time/FPS in the HUD (0 never, 1 poor, 2 always)",
	"cl_hud_telemetry_ping_show":                   "show ping in the HUD (0/1/2)",
	"cl_hud_telemetry_net_misdelivery_show":        "show packet loss in the HUD (0/1/2)",
	"cl_hud_telemetry_serverrecvmargin_graph_show": "show server receive-margin graph (0/1/2)",
}

const autoexecMarker = "// --- managed by cs2opt (values below are replaced on re-apply) ---"

var autoexecLine = regexp.MustCompile(`^\s*([A-Za-z0-9_]+)\s+"?([^"\s]*)"?`)

// autoexecValue returns the last value set for a convar in an autoexec text.
func autoexecValue(text, name string) string {
	val := "(not set)"
	for _, l := range strings.Split(text, "\n") {
		if m := autoexecLine.FindStringSubmatch(l); m != nil && strings.EqualFold(m[1], name) {
			val = m[2]
		}
	}
	return val
}

// setAutoexecConvars updates or appends convars, preserving every other
// line (comments, binds, user content). Returns the new text and whether it
// changed.
func setAutoexecConvars(text string, vals map[string]string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	done := map[string]bool{}
	changed := false
	for i, l := range lines {
		m := autoexecLine.FindStringSubmatch(l)
		if m == nil || strings.HasPrefix(strings.TrimSpace(l), "//") {
			continue
		}
		for k, v := range vals {
			if strings.EqualFold(m[1], k) {
				nl := fmt.Sprintf("%s %s", k, v)
				if strings.TrimSpace(l) != nl {
					lines[i] = nl
					changed = true
				}
				done[k] = true
			}
		}
	}
	var missing []string
	for k := range vals {
		if !done[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		hasMarker := strings.Contains(text, autoexecMarker)
		if !hasMarker {
			lines = append(lines, autoexecMarker)
		}
		for _, k := range missing {
			lines = append(lines, fmt.Sprintf("%s %s", k, vals[k]))
		}
		changed = true
	}
	out := strings.Join(lines, "\n")
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	out = strings.TrimLeft(out, "\n")
	return out, changed
}

func autoexecCommands() []*cli.Command {
	return []*cli.Command{{
		Path:    "cs2 autoexec",
		Summary: "Show autoexec.cfg or set allowlisted convars (fps cap, HUD telemetry)",
		Usage:   "Examples:\n  cs2opt cs2 autoexec                     show current autoexec\n  cs2opt cs2 autoexec --fps-cap 400 --telemetry --apply",
		Mutates: true,
		Run:     runAutoexec,
	}}
}

func runAutoexec(c *cli.Ctx, args []string) error {
	fs := c.Flags("cs2 autoexec", "Only allowlisted numeric convars are written; your other lines are preserved. Add '+exec autoexec' to launch options if CS2 does not run it automatically.")
	fpsCap := fs.Int("fps-cap", -1, "set fps_max (0 = unlimited)")
	tele := fs.Bool("telemetry", false, "enable HUD frametime/ping/packet-loss telemetry (shown when poor)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	in, err := detect(c)
	if in == nil || in.GameCfgDir == "" {
		if err == nil {
			err = fmt.Errorf("CS2 game folder not found")
		}
		return err
	}
	path := filepath.Join(in.GameCfgDir, "autoexec.cfg")
	cur, _ := os.ReadFile(path)
	vals := map[string]string{}
	if *fpsCap >= 0 {
		if *fpsCap > 1000 {
			return fmt.Errorf("%w: --fps-cap must be 0..1000", cli.ErrUsage)
		}
		vals["fps_max"] = strconv.Itoa(*fpsCap)
	}
	if *tele {
		vals["cl_hud_telemetry_frametime_show"] = "1"
		vals["cl_hud_telemetry_ping_show"] = "1"
		vals["cl_hud_telemetry_net_misdelivery_show"] = "1"
	}
	if len(vals) == 0 {
		type show struct {
			Path    string            `json:"path"`
			Content string            `json:"content"`
			Allowed map[string]string `json:"allowedConvars"`
		}
		return c.Emit(show{path, string(cur), autoexecAllowed}, func() {
			c.UI.Header("autoexec.cfg")
			c.UI.Println("  " + path)
			if len(cur) == 0 {
				c.UI.Info("no autoexec.cfg yet")
			} else {
				c.UI.Println(string(cur))
			}
		})
	}
	newText, changed := setAutoexecConvars(string(cur), vals)
	plan := cli.Plan{Title: "autoexec.cfg"}
	if changed {
		keys := make([]string, 0, len(vals))
		for k := range vals {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if from := autoexecValue(string(cur), k); from != vals[k] {
				plan.Changes = append(plan.Changes, cli.Change{Target: k, From: from, To: vals[k], Note: autoexecAllowed[k]})
			}
		}
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	if err := journal.WriteFile(c, ss, path, []byte(newText)); err != nil {
		return err
	}
	c.UI.OK("autoexec.cfg updated (%s)", path)
	return nil
}
