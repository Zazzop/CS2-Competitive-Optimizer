// Package advice is the shared vocabulary for analysis results. Every module
// registers read-only Checks; `cs2opt scan`, `recommend` and `report`
// run them all and rank the findings by evidence class and severity.
package advice

import (
	"math"
	"sort"
	"sync"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
)

// Class is the evidence classification required by the research policy.
type Class string

const (
	ClassProven       Class = "A" // proven benefit
	ClassHardware     Class = "B" // hardware-dependent benefit
	ClassNeutral      Class = "C" // neutral / negligible
	ClassRegression   Class = "D" // potential regression
	ClassExperimental Class = "E" // experimental
)

// Severity of a finding.
type Severity string

const (
	OK       Severity = "ok"       // already optimal
	Info     Severity = "info"     // informational
	Suggest  Severity = "suggest"  // worthwhile improvement
	Warning  Severity = "warning"  // likely hurting performance/stability
	Critical Severity = "critical" // broken / unsafe state
)

// Finding is one analysed fact plus (optionally) a recommended action.
type Finding struct {
	ID       string   `json:"id"`
	Module   string   `json:"module"`
	Title    string   `json:"title"`
	Severity Severity `json:"severity"`
	Class    Class    `json:"class,omitempty"`
	Current  string   `json:"current,omitempty"`
	Expected string   `json:"expected,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	// Fix is the cs2opt command that previews/applies the remedy, if any.
	Fix     string   `json:"fix,omitempty"`
	Sources []string `json:"sources,omitempty"`
}

// Check is a read-only analysis routine.
type Check struct {
	Name   string
	Module string
	// Slow checks (network probes, SFC...) are skipped by `scan --quick`.
	Slow bool
	Run  func(c *cli.Ctx) ([]Finding, error)
}

var (
	mu     sync.Mutex
	checks []Check
)

// Register adds a check (call from a module's init()).
func Register(ch Check) {
	mu.Lock()
	defer mu.Unlock()
	checks = append(checks, ch)
}

// Checks returns all registered checks in registration order.
func Checks() []Check {
	mu.Lock()
	defer mu.Unlock()
	return append([]Check(nil), checks...)
}

func sevRank(s Severity) int {
	switch s {
	case Critical:
		return 0
	case Warning:
		return 1
	case Suggest:
		return 2
	case Info:
		return 3
	}
	return 4
}

func classRank(c Class) int {
	switch c {
	case ClassProven:
		return 0
	case ClassHardware:
		return 1
	case ClassExperimental:
		return 2
	case ClassNeutral:
		return 3
	case ClassRegression:
		return 4
	}
	return 5
}

// Rank sorts findings: severity first, then strength of evidence.
func Rank(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		if a, b := sevRank(fs[i].Severity), sevRank(fs[j].Severity); a != b {
			return a < b
		}
		return classRank(fs[i].Class) < classRank(fs[j].Class)
	})
}

// Result is the outcome of running a set of checks.
type Result struct {
	Findings []Finding         `json:"findings"`
	Errors   map[string]string `json:"errors,omitempty"`
	Timings  []Timing          `json:"timings,omitempty"`
}

// Timing is how long one check took.
type Timing struct {
	Check string  `json:"check"`
	MS    float64 `json:"ms"`
}

func (r Result) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, f := range r.Findings {
		rows = append(rows, []string{f.Module, f.ID, string(f.Severity), string(f.Class), f.Title, f.Current, f.Expected, f.Fix})
	}
	return []string{"module", "id", "severity", "class", "title", "current", "expected", "fix"}, rows
}

// RunAll executes checks (optionally only some modules, optionally skipping
// slow ones). A failing check is recorded, never fatal.
func RunAll(c *cli.Ctx, modules map[string]bool, quick bool, progress func(done, total int, name string)) Result {
	cs := Checks()
	var sel []Check
	for _, ch := range cs {
		if (len(modules) == 0 || modules[ch.Module]) && !(quick && ch.Slow) {
			sel = append(sel, ch)
		}
	}
	res := Result{Errors: map[string]string{}}
	for i, ch := range sel {
		if progress != nil {
			progress(i, len(sel), ch.Name)
		}
		if c.Err() != nil {
			res.Errors[ch.Name] = "cancelled"
			continue
		}
		start := time.Now()
		fs, err := safeRun(c, ch)
		res.Timings = append(res.Timings, Timing{Check: ch.Name, MS: math.Round(float64(time.Since(start).Microseconds())/100) / 10})
		if err != nil {
			res.Errors[ch.Name] = err.Error()
		}
		for k := range fs {
			if fs[k].Module == "" {
				fs[k].Module = ch.Module
			}
		}
		res.Findings = append(res.Findings, fs...)
	}
	if progress != nil {
		progress(len(sel), len(sel), "")
	}
	Rank(res.Findings)
	return res
}

func safeRun(c *cli.Ctx, ch Check) (fs []Finding, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &panicErr{r}
		}
	}()
	return ch.Run(c)
}

type panicErr struct{ v any }

func (p *panicErr) Error() string { return "check panicked: " + toString(p.v) }

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if e, ok := v.(error); ok {
		return e.Error()
	}
	return "unknown"
}

// Render prints findings as a table grouped by severity.
func Render(c *cli.Ctx, fs []Finding, showOK bool) {
	u := c.UI
	var rows [][]string
	for _, f := range fs {
		if f.Severity == OK && !showOK {
			continue
		}
		sev := string(f.Severity)
		switch f.Severity {
		case Critical:
			sev = u.Red(sev)
		case Warning:
			sev = u.Yellow(sev)
		case Suggest:
			sev = u.Cyan(sev)
		case OK:
			sev = u.Green(sev)
		}
		cur := f.Current
		if f.Expected != "" {
			cur += " → " + f.Expected
		}
		rows = append(rows, []string{sev, string(f.Class), f.Module, f.Title, cur, f.Fix})
	}
	if len(rows) == 0 {
		u.Printf("  %s\n", u.Green("no issues found"))
		return
	}
	u.Table([]string{"SEVERITY", "CLASS", "MODULE", "FINDING", "STATE", "FIX"}, rows)
}
