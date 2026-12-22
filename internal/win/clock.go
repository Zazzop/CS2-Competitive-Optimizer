package win

import (
	"strings"
	"unicode/utf8"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
)

const (
	srcBCDSet      = "https://learn.microsoft.com/en-us/windows-hardware/drivers/devtest/bcdedit--set"
	srcFaceitClock = "https://support.faceit.com/hc/en-us/articles/14605964372124"
)

// BootClock is a clock option in the current boot entry. Windows sets none of
// them by itself; Microsoft marks all three "only be used for debugging".
type BootClock struct {
	Option string `json:"option"`
	Value  string `json:"value"` // as Windows prints it, in the Windows language
}

var clockOptions = map[string]string{
	"useplatformclock":   "makes Windows read time from a slower clock on the mainboard, so every timer call in a game costs more",
	"useplatformtick":    "takes away the timers Windows uses by default",
	"disabledynamictick": "keeps the timer running when the PC is idle; there is no measured benefit for CS2",
}

// off/on words of `bcdedit /enum` in the languages known to us. The option
// names are never translated, only the values are.
var (
	bcdNo  = []string{"no", "hay", "nein", "non", "nej", "nei", "nie", "não", "нет", "ні"}
	bcdYes = []string{"yes", "evet", "ja", "oui", "sí", "sì", "si", "sim", "tak", "да", "так"}
)

// ParseBootClock finds the clock options that are switched on (or whose value
// is in a language not known here) in `bcdedit /enum {current}` output.
func ParseBootClock(out string) []BootClock {
	var found []BootClock
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) != 2 {
			continue
		}
		if _, ok := clockOptions[strings.ToLower(f[0])]; ok && !isBCDNo(f[1]) {
			found = append(found, BootClock{Option: strings.ToLower(f[0]), Value: f[1]})
		}
	}
	return found
}

func isBCDNo(v string) bool {
	if !utf8.ValidString(v) || strings.ContainsRune(v, utf8.RuneError) {
		return true // unreadable word: better to say nothing than to warn wrongly
	}
	v = strings.ToLower(v)
	for _, w := range bcdNo {
		// "Hayır" may lose its ı in the console code page.
		if v == w || (w == "hay" && strings.HasPrefix(v, w)) {
			return true
		}
	}
	return false
}

func isBCDYes(v string) bool {
	for _, w := range bcdYes {
		if strings.EqualFold(v, w) {
			return true
		}
	}
	return false
}

// checkBootClock only reads: cs2opt never writes boot options. Reading them
// needs administrator rights, so without them the check says nothing.
func checkBootClock(c *cli.Ctx) ([]advice.Finding, error) {
	if !c.Elevated {
		return nil, nil
	}
	out, err := c.Run.Run(c, "bcdedit.exe", "/enum", "{current}")
	if err != nil {
		return nil, err
	}
	var fs []advice.Finding
	for _, b := range ParseBootClock(string(out)) {
		f := advice.Finding{ID: "boot-" + b.Option, Title: "Debugging clock option set at boot: " + b.Option, Severity: advice.Info,
			Class: advice.ClassRegression, Current: b.Value, Expected: "not set",
			Detail: "This option " + clockOptions[b.Option] + ". Microsoft says to use it only for debugging. " +
				"cs2opt does not change boot options. To remove it yourself, run as administrator: bcdedit /deletevalue " + b.Option + " and restart.",
			Sources: []string{srcBCDSet}}
		if b.Option == "useplatformclock" {
			f.Sources = append(f.Sources, srcFaceitClock)
			f.Detail += " FACEIT support also asks players to turn it off."
			if isBCDYes(b.Value) {
				f.Severity = advice.Warning
			}
		}
		fs = append(fs, f)
	}
	return fs, nil
}
