package win

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const kindRepair = "repair"

var percentRe = regexp.MustCompile(`(\d{1,3}(?:[.,]\d+)?)\s?%`)

// LastPercent returns the last progress percentage in DISM output. DISM
// redraws its bar with \r and localises the decimal separator ("20,0%").
func LastPercent(out string) (float64, bool) {
	ms := percentRe.FindAllStringSubmatch(out, -1)
	for i := len(ms) - 1; i >= 0; i-- {
		v, err := strconv.ParseFloat(strings.Replace(ms[i][1], ",", ".", 1), 64)
		if err == nil && v >= 0 && v <= 100 {
			return v, true
		}
	}
	return 0, false
}

// DISMExit explains a DISM exit code (text output is localised; codes are not).
func DISMExit(code int) string {
	switch uint32(code) {
	case 0:
		return "success"
	case 87:
		return "invalid argument"
	case 740:
		return "elevation required"
	case 3010:
		return "success — reboot required"
	case 112:
		return "not enough disk space"
	case 0x800F081F:
		return "source files not found (0x800F081F): use /Source with matching install media"
	case 0x800F0906:
		return "could not download source files (0x800F0906): check internet/Windows Update"
	case 0x800F0907:
		return "source download blocked by policy (0x800F0907)"
	case 0x800F082F:
		return "pending servicing operation (0x800F082F): reboot and retry"
	case 1726:
		return "RPC call failed (1726): retry after reboot"
	}
	return fmt.Sprintf("failed (exit code %d / 0x%08X)", code, uint32(code))
}

// CBSSummary summarises the [SR] (SFC) lines of CBS.log.
type CBSSummary struct {
	Lines        int      `json:"srLines"`
	VerifyDone   bool     `json:"verifyComplete"`
	Repaired     int      `json:"repaired"`
	CannotRepair int      `json:"cannotRepair"`
	Samples      []string `json:"samples,omitempty"`
}

var cbsTime = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}),`)

// ParseCBS reads CBS.log text (English, not localised) and summarises SFC
// lines written at or after since (zero = all).
func ParseCBS(text string, since time.Time) CBSSummary {
	var s CBSSummary
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.Contains(line, "[SR]") {
			continue
		}
		if !since.IsZero() {
			m := cbsTime.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			t, err := time.ParseInLocation("2006-01-02 15:04:05", m[1], time.Local)
			if err != nil || t.Before(since) {
				continue
			}
		}
		s.Lines++
		switch {
		case strings.Contains(line, "Cannot repair member file"):
			s.CannotRepair++
			if len(s.Samples) < 10 {
				s.Samples = append(s.Samples, strings.TrimSpace(line[strings.Index(line, "[SR]"):]))
			}
		case strings.Contains(line, "Repairing corrupted file") || strings.Contains(line, "Repaired file"):
			s.Repaired++
			if len(s.Samples) < 10 {
				s.Samples = append(s.Samples, strings.TrimSpace(line[strings.Index(line, "[SR]"):]))
			}
		case strings.Contains(line, "Verify complete"):
			s.VerifyDone = true
		}
	}
	return s
}

// RepairResult is the outcome of a repair step.
type RepairResult struct {
	Step     string      `json:"step"`
	Command  string      `json:"command"`
	ExitCode int         `json:"exitCode"`
	Meaning  string      `json:"meaning"`
	Progress float64     `json:"lastProgress,omitempty"`
	CBS      *CBSSummary `json:"cbs,omitempty"`
	Logs     []string    `json:"logs"`
	Duration string      `json:"duration"`
}

type repairHandler struct{}

func (repairHandler) Validate(e *journal.Entry) error {
	if !strings.HasPrefix(e.Target, "sfc ") && !strings.HasPrefix(e.Target, "dism ") {
		return errors.New("not a repair entry")
	}
	return nil
}

func (repairHandler) Revert(_ context.Context, _ journal.Env, e *journal.Entry) error {
	if failedApply(e) {
		return nil
	}
	return journal.CannotUndo("SFC/DISM repairs restore Microsoft's original system files and cannot be undone (use a restore point if needed)")
}

func runRepair(c *cli.Ctx, args []string) error {
	fs := c.Flags("windows repair", "Runs Microsoft's integrity tools. Read-only checks: --sfc-verify, --dism-check, --dism-scan. Repairs (preview unless --apply): --sfc, --dism-restore.\nRecommended order: --dism-check, --dism-restore (if corruption), then --sfc.")
	sfc := fs.Bool("sfc", false, "sfc /scannow (repairs)")
	sfcVerify := fs.Bool("sfc-verify", false, "sfc /verifyonly (read-only)")
	check := fs.Bool("dism-check", false, "DISM /CheckHealth (seconds, read-only)")
	scan := fs.Bool("dism-scan", false, "DISM /ScanHealth (minutes, read-only)")
	restore := fs.Bool("dism-restore", false, "DISM /RestoreHealth (repairs; uses Windows Update)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	n := 0
	for _, b := range []bool{*sfc, *sfcVerify, *check, *scan, *restore} {
		if b {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("%w: choose exactly one of --sfc, --sfc-verify, --dism-check, --dism-scan, --dism-restore", cli.ErrUsage)
	}
	windir := os.Getenv("SystemRoot")
	if windir == "" {
		windir = `C:\Windows`
	}
	var exe string
	var argv []string
	var step string
	mutating := false
	switch {
	case *sfc:
		exe, argv, step, mutating = "sfc.exe", []string{"/scannow"}, "sfc /scannow", true
	case *sfcVerify:
		exe, argv, step = "sfc.exe", []string{"/verifyonly"}, "sfc /verifyonly"
	case *check:
		exe, argv, step = "dism.exe", []string{"/Online", "/Cleanup-Image", "/CheckHealth"}, "dism /CheckHealth"
	case *scan:
		exe, argv, step = "dism.exe", []string{"/Online", "/Cleanup-Image", "/ScanHealth"}, "dism /ScanHealth"
	case *restore:
		exe, argv, step, mutating = "dism.exe", []string{"/Online", "/Cleanup-Image", "/RestoreHealth"}, "dism /RestoreHealth", true
	}
	run := func() (RepairResult, error) {
		res := RepairResult{Step: step, Command: exe + " " + strings.Join(argv, " "),
			Logs: []string{filepath.Join(windir, `Logs\CBS\CBS.log`), filepath.Join(windir, `Logs\DISM\dism.log`)}}
		start := time.Now()
		sp := c.UI.Spin(step + " running — this can take 5-20 minutes; output is shown when it finishes")
		out, err := c.Run.Run(core.WithTimeout(c, core.TimeoutRepair), exe, argv...)
		sp.Stop()
		res.Duration = time.Since(start).Round(time.Second).String()
		var ee *core.ExecError
		switch {
		case err == nil:
		case errors.As(err, &ee):
			res.ExitCode = ee.ExitCode
		case errors.Is(err, core.ErrNotFound):
			return res, fmt.Errorf("%s not found — it ships with Windows; run from an x64 terminal", exe)
		default:
			return res, err
		}
		if p, ok := LastPercent(string(out)); ok {
			res.Progress = p
		}
		if exe == "dism.exe" {
			res.Meaning = DISMExit(res.ExitCode)
		} else {
			res.Meaning = "see CBS.log summary (sfc exit codes are not documented; text output is localised)"
			if b, err := os.ReadFile(res.Logs[0]); err == nil {
				s := ParseCBS(string(b), start.Add(-time.Minute))
				res.CBS = &s
				switch {
				case s.CannotRepair > 0:
					res.Meaning = fmt.Sprintf("corruption found that SFC could NOT repair (%d files) — run --dism-restore, reboot, then --sfc again", s.CannotRepair)
				case s.Repaired > 0:
					res.Meaning = fmt.Sprintf("SFC repaired %d file(s) — reboot", s.Repaired)
				case s.VerifyDone:
					res.Meaning = "no integrity violations recorded"
				}
			}
		}
		return res, nil
	}
	if !mutating {
		if err := c.RequireAdmin(step + " needs administrator rights"); err != nil {
			return err
		}
		res, err := run()
		if err != nil {
			return err
		}
		return emitRepair(c, res)
	}
	plan := cli.Plan{Title: "System file repair", Changes: []cli.Change{{Target: step, From: "-", To: "run", Note: "replaces corrupted system files with Microsoft originals"}},
		Warning: "Not reversible by rollback (it restores Microsoft's own files). Close games first; a reboot may be required."}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	var res RepairResult
	if err := ss.Do(c, kindRepair, step, map[string]string{"step": step}, map[string]string{"step": step}, func() error {
		var e error
		res, e = run()
		return e
	}); err != nil {
		return err
	}
	return emitRepair(c, res)
}

func emitRepair(c *cli.Ctx, res RepairResult) error {
	return c.Emit(res, func() {
		c.UI.Header(res.Step)
		kv := [][2]string{{"Command", res.Command}, {"Exit code", fmt.Sprint(res.ExitCode)}, {"Result", res.Meaning}, {"Duration", res.Duration}}
		if res.Progress > 0 {
			kv = append(kv, [2]string{"Last progress", fmt.Sprintf("%.1f%%", res.Progress)})
		}
		if res.CBS != nil {
			kv = append(kv, [2]string{"CBS [SR] lines", fmt.Sprintf("%d (repaired %d, cannot repair %d)", res.CBS.Lines, res.CBS.Repaired, res.CBS.CannotRepair)})
		}
		kv = append(kv, [2]string{"Logs", strings.Join(res.Logs, "  ")})
		c.UI.KV(kv)
		if res.CBS != nil {
			for _, s := range res.CBS.Samples {
				c.UI.Println("  " + s)
			}
		}
	})
}
