package cs2

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Zazzop/cs2opt/internal/advice"
)

const srcConvars = "https://github.com/SteamDatabase/GameTracking-CS2/blob/master/DumpSource2/convars.txt"

// obsoleteConvars lists commands that still circulate in configs but do
// nothing in CS2, with what to use instead. Checked against the convar and
// command dump of CS2 1.42.0.2 (2026-12-16), see srcConvars.
var obsoleteConvars = map[string]string{
	// Crosshair rework of September 2026: sizes are pixels now. The first three
	// still exist as hidden leftovers, the others are gone.
	"cl_crosshairsize":               "use cl_crosshair_length (pixels)",
	"cl_crosshairthickness":          "use cl_crosshair_thickness (pixels)",
	"cl_crosshairalpha":              "use cl_crosshaircolor_a",
	"cl_crosshairgap":                "use cl_crosshair_gap (pixels)",
	"cl_crosshairusealpha":           "use cl_crosshaircolor_a",
	"cl_crosshaircolor":              "use cl_crosshaircolor_r, _g and _b",
	"cl_crosshair_outlinethickness":  "use cl_crosshair_drawoutline 0, 1 (full) or 2 (half)",
	"cl_crosshairgap_useweaponvalue": "removed with the crosshair rework",
	"cl_fixedcrosshairgap":           "use cl_crosshair_gap (pixels)",

	"cl_updaterate":      "CS2 has no such setting; the server decides",
	"cl_cmdrate":         "CS2 has no such setting; the server decides",
	"cl_interp":          "only prints a value in CS2; use the game setting \"Buffering to smooth over packet loss / jitter\"",
	"cl_interp_ratio":    "controlled by cl_net_buffer_ticks, which Valve says to change instead",
	"cl_lagcompensation": "removed",
	"cl_predictweapons":  "removed",

	"net_graph":                    "use the telemetry settings: cs2opt cs2 autoexec --telemetry",
	"net_graphproportionalfont":    "use the telemetry settings: cs2opt cs2 autoexec --telemetry",
	"cq_netgraph":                  "use the telemetry settings: cs2opt cs2 autoexec --telemetry",
	"cl_righthand":                 "use cl_prefer_lefthanded, or bind a key to switchhands",
	"cl_autowepswitch":             "removed, there is no replacement",
	"cl_bob_lower_amt":             "removed",
	"cl_bobamt_lat":                "removed",
	"cl_bobamt_vert":               "removed",
	"cl_bobcycle":                  "removed",
	"cl_viewmodel_shift_left_amt":  "removed",
	"cl_viewmodel_shift_right_amt": "removed",
	"zoom_sensitivity_ratio_mouse": "use zoom_sensitivity_ratio",
	"m_rawinput":                   "CS2 always uses raw input",
	"m_customaccel":                "CS2 always uses raw input",
	"m_mouseaccel1":                "CS2 always uses raw input",
	"m_mouseaccel2":                "CS2 always uses raw input",
	"mat_monitorgamma":             "use r_fullscreen_gamma",
	"mat_queue_mode":               "Source 1 material system",
	"mat_powersavingsmode":         "Source 1 material system",
	"voice_scale":                  "use snd_voipvolume",
	"voice_enable":                 "use the audio settings",
	"r_cleardecals":                "removed",
	"r_dynamic":                    "removed",
	"r_eyegloss":                   "removed",
	"cl_forcepreload":              "removed",
	"cl_disablefreezecam":          "removed",
	"cl_disablehtmlmotd":           "removed",
	"cl_downloadfilter":            "removed",
}

// maxExecDepth stops configs that exec each other from looping.
const maxExecDepth = 4

// configCommands splits one cfg line into commands: quotes are honoured,
// ";" separates, "//" starts a comment. Each command is [name, arg, …].
func configCommands(line string) [][]string {
	var out [][]string
	var cur []string
	var word strings.Builder
	quoted, inWord := false, false
	endWord := func() {
		if inWord {
			cur = append(cur, word.String())
			word.Reset()
			inWord = false
		}
	}
	endCommand := func() {
		endWord()
		if len(cur) > 0 {
			out = append(out, cur)
			cur = nil
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '"':
			quoted = !quoted
			inWord = true
		case quoted:
			word.WriteByte(c)
		case c == ';':
			endCommand()
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		case c == '/' && i+1 < len(line) && line[i+1] == '/':
			endCommand()
			return out
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	endCommand()
	return out
}

// checkConfigFile reports obsolete commands in a cfg file, inside its binds
// and aliases, and in the files it execs.
func checkConfigFile(dir, name string, depth int, seen map[string]bool) []IntegrityIssue {
	key := strings.ToLower(filepath.Clean(name))
	if depth > maxExecDepth || seen[key] {
		return nil
	}
	seen[key] = true
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil
	}
	var out []IntegrityIssue
	var check func(line int, cmds [][]string)
	check = func(line int, cmds [][]string) {
		for _, cmd := range cmds {
			verb := strings.ToLower(cmd[0])
			switch {
			case (verb == "bind" || verb == "alias") && len(cmd) > 2:
				check(line, configCommands(strings.Join(cmd[2:], " ")))
			case verb == "exec" && len(cmd) > 1:
				target := cmd[1]
				if filepath.Ext(target) == "" {
					target += ".cfg"
				}
				// Stay inside the cfg folder: "exec ..\..\x" is not ours to read.
				if filepath.IsLocal(target) {
					out = append(out, checkConfigFile(dir, target, depth+1, seen)...)
				}
			default:
				if use, ok := obsoleteConvars[verb]; ok {
					out = append(out, IntegrityIssue{File: name, Severity: advice.Info,
						Problem: fmt.Sprintf("line %d: %s has no effect in CS2", line, cmd[0]), Fix: use})
				}
			}
		}
	}
	for i, line := range strings.Split(string(b), "\n") {
		check(i+1, configCommands(line))
	}
	return out
}
