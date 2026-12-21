package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// HardwareSummary is wired to the hw module (kept as a hook to avoid an
// import cycle and to keep this package testable).
var HardwareSummary func(c *cli.Ctx) (any, error)

func analysisCommands() []*cli.Command {
	return []*cli.Command{
		{Path: "scan", Summary: "Run every read-only check and list findings by severity and evidence", Run: runScan},
		{Path: "recommend", Summary: "Actionable, evidence-ranked recommendations with the command to apply each", Run: runRecommend},
		{Path: "health", Summary: "System health check (Windows, drivers, thermals, services, disk)", Run: runHealth},
		{Path: "report", Summary: "Write a full JSON + Markdown report of hardware, CS2 and findings", Run: runReport},
	}
}

func moduleFilter(s string) map[string]bool {
	if s == "" {
		return nil
	}
	m := map[string]bool{}
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(strings.ToLower(p)); p != "" {
			m[p] = true
		}
	}
	return m
}

func runChecks(c *cli.Ctx, modules map[string]bool, quick bool) advice.Result {
	sp := c.UI.Spin("analysing system")
	res := advice.RunAll(c, modules, quick, nil)
	sp.Stop()
	return res
}

type scanSummary struct {
	advice.Result
	Counts map[advice.Severity]int `json:"counts"`
}

func summarize(r advice.Result) scanSummary {
	s := scanSummary{Result: r, Counts: map[advice.Severity]int{}}
	for _, f := range r.Findings {
		s.Counts[f.Severity]++
	}
	return s
}

func renderSummary(c *cli.Ctx, s scanSummary, showOK bool) {
	advice.Render(c, s.Findings, showOK)
	u := c.UI
	u.Printf("\n  %s critical  %s warning  %s suggest  %s info  %s ok\n",
		u.Red(fmt.Sprint(s.Counts[advice.Critical])), u.Yellow(fmt.Sprint(s.Counts[advice.Warning])),
		u.Cyan(fmt.Sprint(s.Counts[advice.Suggest])), fmt.Sprint(s.Counts[advice.Info]), u.Green(fmt.Sprint(s.Counts[advice.OK])))
	if len(s.Errors) > 0 {
		names := make([]string, 0, len(s.Errors))
		for n := range s.Errors {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			u.Warn("check %s could not run: %s", n, s.Errors[n])
		}
	}
	u.Printf("  %s\n", u.Dim("Classes: A proven · B hardware-dependent · C negligible · D possible regression · E experimental"))
}

func renderTimings(c *cli.Ctx, ts []advice.Timing) {
	ts = append([]advice.Timing(nil), ts...)
	sort.SliceStable(ts, func(i, j int) bool { return ts[i].MS > ts[j].MS })
	total := 0.0
	var rows [][]string
	for _, t := range ts {
		total += t.MS
		rows = append(rows, []string{t.Check, fmt.Sprintf("%.2f s", t.MS/1000)})
	}
	c.UI.Header(fmt.Sprintf("Time per check (%.1f s together)", total/1000))
	c.UI.Table([]string{"CHECK", "TIME"}, rows)
}

func runScan(c *cli.Ctx, args []string) error {
	fs := c.Flags("scan", "")
	quick := fs.Bool("quick", false, "skip slow checks (network probes, update search)")
	mods := fs.String("module", "", "comma-separated modules (cs2,gpu,network,windows,system,hardware,display,power,bench)")
	all := fs.Bool("all", false, "also show checks that passed")
	timings := fs.Bool("timings", false, "also show how long each check took")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	s := summarize(runChecks(c, moduleFilter(*mods), *quick))
	return c.Emit(s, func() {
		c.UI.Header("System scan")
		renderSummary(c, s, *all)
		if *timings {
			renderTimings(c, s.Timings)
		}
		c.UI.Info("next: 'cs2opt recommend' for the action list, 'cs2opt benchmark run' to measure before changing anything")
	})
}

func runRecommend(c *cli.Ctx, args []string) error {
	fs := c.Flags("recommend", "Only findings with a remedy are listed. Class C/D/E items are hidden unless --all.")
	quick := fs.Bool("quick", false, "skip slow checks")
	all := fs.Bool("all", false, "include negligible (C), regression-risk (D) and experimental (E) items")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	res := runChecks(c, nil, *quick)
	var recs []advice.Finding
	for _, f := range res.Findings {
		if f.Severity == advice.OK || f.Severity == advice.Info || f.Fix == "" {
			continue
		}
		if !*all && (f.Class == advice.ClassNeutral || f.Class == advice.ClassRegression || f.Class == advice.ClassExperimental) {
			continue
		}
		recs = append(recs, f)
	}
	out := advice.Result{Findings: recs, Errors: res.Errors}
	return c.Emit(out, func() {
		u := c.UI
		u.Header("Recommendations (most important first)")
		if len(recs) == 0 {
			u.OK("nothing to recommend — measure with 'cs2opt benchmark run' to look for bottlenecks")
			return
		}
		for i, f := range recs {
			u.Printf("\n  %s %s %s\n", u.Bold(fmt.Sprintf("%2d.", i+1)), f.Title, u.Dim("["+string(f.Class)+" · "+f.Module+"]"))
			if f.Current != "" || f.Expected != "" {
				u.Printf("      %s → %s\n", f.Current, u.Green(f.Expected))
			}
			if f.Detail != "" {
				u.Printf("      %s\n", u.Dim(f.Detail))
			}
			u.Printf("      %s %s\n", u.Cyan("fix:"), f.Fix)
		}
		u.Printf("\n  %s\n", u.Dim("Every fix previews first; add --apply to change, and 'cs2opt rollback --last --apply' undoes it."))
	})
}

func runHealth(c *cli.Ctx, args []string) error {
	fs := c.Flags("health", "")
	full := fs.Bool("full", false, "include slow checks")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	mods := map[string]bool{"windows": true, "system": true, "hardware": true, "gpu": true, "power": true, "display": true}
	s := summarize(runChecks(c, mods, !*full))
	return c.Emit(s, func() {
		c.UI.Header("System health")
		renderSummary(c, s, true)
		c.UI.Info("deeper repair tools: cs2opt windows repair (SFC/DISM), cs2opt windows restorepoint")
	})
}

// Report is the full exported state.
type Report struct {
	Tool      string        `json:"tool"`
	Version   string        `json:"version"`
	Generated time.Time     `json:"generated"`
	Elevated  bool          `json:"elevated"`
	Hardware  any           `json:"hardware,omitempty"`
	HwError   string        `json:"hardwareError,omitempty"`
	Scan      scanSummary   `json:"scan"`
	Sessions  []sessionView `json:"rollbackSessions,omitempty"`
	Notes     []string      `json:"notes"`
}

func runReport(c *cli.Ctx, args []string) error {
	fs := c.Flags("report", "Without --out, writes report-<time>.json and .md into the reports folder.")
	quick := fs.Bool("quick", false, "skip slow checks")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	r := Report{Tool: "cs2opt", Version: core.Version, Generated: time.Now(), Elevated: c.Elevated,
		Notes: []string{"All values are measured on this PC at generation time; nothing is estimated.",
			"FPS figures only come from 'cs2opt benchmark' sessions (PresentMon)."}}
	if HardwareSummary != nil {
		if hw, err := HardwareSummary(c); err != nil {
			r.HwError = err.Error()
		} else {
			r.Hardware = hw
		}
	}
	r.Scan = summarize(runChecks(c, nil, *quick))
	if st, err := c.Journal(); err == nil {
		if ss, err := st.Sessions(); err == nil {
			for _, s := range ss {
				r.Sessions = append(r.Sessions, sessionView{ID: s.ID, Command: s.Command, Created: s.Created.Format(time.RFC3339), Pending: s.Pending()})
			}
		}
	}
	if c.Opts.Out != "" || c.Opts.JSON {
		return c.Emit(r, nil)
	}
	dir, err := c.Paths.Sub("reports")
	if err != nil {
		return err
	}
	base := filepath.Join(dir, "report-"+r.Generated.Format("20060102-150405"))
	if err := core.WriteJSONFile(base+".json", r); err != nil {
		return err
	}
	if err := os.WriteFile(base+".md", []byte(reportMarkdown(r)), 0o644); err != nil {
		return err
	}
	c.UI.OK("report written:\n    %s.json\n    %s.md", base, base)
	return nil
}

func reportMarkdown(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# CS2 Competitive Optimizer report\n\nGenerated %s by cs2opt %s (elevated: %v)\n\n", r.Generated.Format(time.RFC1123), r.Version, r.Elevated)
	b.WriteString("## Findings\n\n| Severity | Class | Module | Finding | State | Fix |\n|---|---|---|---|---|---|\n")
	for _, f := range r.Scan.Findings {
		state := f.Current
		if f.Expected != "" {
			state += " → " + f.Expected
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | `%s` |\n", f.Severity, f.Class, f.Module, mdEsc(f.Title), mdEsc(state), f.Fix)
	}
	if len(r.Scan.Errors) > 0 {
		b.WriteString("\n## Checks that could not run\n\n")
		for n, e := range r.Scan.Errors {
			fmt.Fprintf(&b, "- **%s**: %s\n", n, mdEsc(e))
		}
	}
	if len(r.Sessions) > 0 {
		b.WriteString("\n## Changes made by cs2opt (rollback sessions)\n\n")
		for _, s := range r.Sessions {
			fmt.Fprintf(&b, "- `%s` %s: %s (pending reverts: %d)\n", s.ID, s.Created, mdEsc(s.Command), s.Pending)
		}
	}
	b.WriteString("\n## Notes\n\n")
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "- %s\n", n)
	}
	b.WriteString("\nClasses: A proven · B hardware-dependent · C negligible · D possible regression · E experimental\n")
	return b.String()
}

func mdEsc(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ") }
