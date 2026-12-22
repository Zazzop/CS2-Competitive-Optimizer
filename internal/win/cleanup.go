package win

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const kindCleanup = "cleanup"

type cleanCat struct {
	ID, Title string
	Roots     func() []string
	Pattern   string // non-empty: only top-level files matching this glob
	MinAge    time.Duration
	Default   bool
	Special   string // "do" or "wucleanup"
	Warning   string
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func localAppData() string {
	return env("LOCALAPPDATA", filepath.Join(env("USERPROFILE", `C:\Users\Default`), `AppData\Local`))
}

var cleanCats = []cleanCat{
	{ID: "temp", Title: "User temp files", Default: true, MinAge: 24 * time.Hour,
		Roots: func() []string { return []string{os.TempDir()} }},
	{ID: "wintemp", Title: "Windows temp files", Default: true, MinAge: 24 * time.Hour,
		Roots: func() []string { return []string{filepath.Join(env("SystemRoot", `C:\Windows`), "Temp")} }},
	{ID: "wer", Title: "Windows Error Reporting archives/queue", Default: true,
		Roots: func() []string {
			pd := env("ProgramData", `C:\ProgramData`)
			la := localAppData()
			return []string{filepath.Join(pd, `Microsoft\Windows\WER\ReportArchive`), filepath.Join(pd, `Microsoft\Windows\WER\ReportQueue`),
				filepath.Join(pd, `Microsoft\Windows\WER\Temp`), filepath.Join(la, `Microsoft\Windows\WER\ReportArchive`),
				filepath.Join(la, `Microsoft\Windows\WER\ReportQueue`)}
		}},
	{ID: "thumbs", Title: "Explorer thumbnail cache", Default: true, Pattern: "thumbcache_*.db",
		Roots:   func() []string { return []string{filepath.Join(localAppData(), `Microsoft\Windows\Explorer`)} },
		Warning: "files in use by Explorer are skipped"},
	{ID: "dxcache", Title: "DirectX / GPU driver shader caches",
		Roots: func() []string {
			la := localAppData()
			return []string{filepath.Join(la, "D3DSCache"), filepath.Join(la, `NVIDIA\DXCache`), filepath.Join(la, `NVIDIA\GLCache`),
				filepath.Join(la, `AMD\DxCache`), filepath.Join(la, `AMD\DxcCache`), filepath.Join(la, `AMD\VkCache`), filepath.Join(la, `Intel\ShaderCache`)}
		},
		Warning: "NOT a performance tweak: CS2 recompiles shaders afterwards (stutter in the first matches). Only useful after a GPU/driver change or a corrupt cache."},
	{ID: "do", Title: "Delivery Optimization cache", Special: "do",
		Roots: func() []string {
			return []string{filepath.Join(env("SystemRoot", `C:\Windows`), `ServiceProfiles\NetworkService\AppData\Local\Microsoft\Windows\DeliveryOptimization\Cache`)}
		},
		Warning: "deleted through Delete-DeliveryOptimizationCache (never by hand)"},
	{ID: "wucleanup", Title: "Windows Update component store cleanup", Special: "wucleanup",
		Roots:   func() []string { return nil },
		Warning: "DISM /StartComponentCleanup (no /ResetBase, so installed updates stay uninstallable); takes minutes"},
}

// unsafeRoot explains why a temp folder must not be swept ("" = fine). %TEMP%
// is user-configurable: when it points to a drive root (common with RAM disks)
// or to a folder that holds the user profile, Windows or programs, a sweep
// would delete personal files, not temporary ones.
func unsafeRoot(root string) string {
	root = filepath.Clean(root)
	if !filepath.IsAbs(root) {
		return "not an absolute path"
	}
	if filepath.Dir(root) == root {
		return "it is a drive root"
	}
	for _, k := range []string{"USERPROFILE", "APPDATA", "LOCALAPPDATA", "PUBLIC", "SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
		p := os.Getenv(k)
		if p == "" {
			continue
		}
		if p = filepath.Clean(p); strings.EqualFold(p, root) || within(strings.ToLower(root), strings.ToLower(p)) {
			return "it contains " + p
		}
	}
	if p := os.Getenv("USERPROFILE"); p != "" {
		for _, d := range []string{"Desktop", "Documents", "Downloads", "Pictures", "Videos", "Music"} {
			if strings.EqualFold(filepath.Join(p, d), root) {
				return "it is your " + d + " folder"
			}
		}
	}
	return ""
}

// CleanStat is the scan/delete outcome for one category.
type CleanStat struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Roots   []string `json:"roots"`
	Files   int      `json:"files"`
	Bytes   uint64   `json:"bytes"`
	Skipped int      `json:"skipped"`
	Freed   uint64   `json:"freed"`
	Note    string   `json:"note,omitempty"`
}

// CleanReport is the result of `windows cleanup`.
type CleanReport struct {
	Categories []CleanStat `json:"categories"`
	Total      uint64      `json:"totalBytes"`
	Freed      uint64      `json:"freedBytes"`
	Applied    bool        `json:"applied"`
}

func (r CleanReport) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, c := range r.Categories {
		rows = append(rows, []string{c.ID, c.Title, fmt.Sprint(c.Files), fmt.Sprint(c.Bytes), fmt.Sprint(c.Freed), fmt.Sprint(c.Skipped), c.Note})
	}
	return []string{"id", "title", "files", "bytes", "freed", "skipped", "note"}, rows
}

// reparseCheck is swapped in tests on non-Windows file systems (never in practice).
var reparseCheck = isReparse

// within reports whether p is inside root (never equal to it).
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// Sweep scans (and with del=true deletes) files under root. It never follows
// or deletes reparse points (symlinks/junctions), never leaves root, skips
// files newer than minAge and silently skips locked files.
func Sweep(root, pattern string, minAge time.Duration, now time.Time, del bool, st *CleanStat) {
	root = filepath.Clean(root)
	fi, err := os.Lstat(root)
	if err != nil || !fi.IsDir() || reparseCheck(root) {
		return
	}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > 64 {
			return
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			st.Skipped++
			return
		}
		for _, e := range ents {
			full := filepath.Join(dir, e.Name())
			if !within(root, full) {
				continue
			}
			if reparseCheck(full) || e.Type()&os.ModeSymlink != 0 {
				st.Skipped++
				continue
			}
			if e.IsDir() {
				if pattern != "" {
					continue
				}
				walk(full, depth+1)
				if del {
					_ = os.Remove(full) // only succeeds when empty
				}
				continue
			}
			if pattern != "" {
				if ok, _ := filepath.Match(strings.ToLower(pattern), strings.ToLower(e.Name())); !ok {
					continue
				}
			}
			info, err := e.Info()
			if err != nil {
				st.Skipped++
				continue
			}
			if minAge > 0 && now.Sub(info.ModTime()) < minAge {
				continue
			}
			size := uint64(info.Size())
			st.Files++
			st.Bytes += size
			if del {
				if err := os.Remove(full); err != nil {
					st.Skipped++
				} else {
					st.Freed += size
				}
			}
		}
	}
	walk(root, 0)
}

type cleanupHandler struct{}

func (cleanupHandler) Validate(e *journal.Entry) error {
	for _, c := range cleanCats {
		if e.Target == "cleanup "+c.ID {
			return nil
		}
	}
	return errors.New("unknown cleanup category")
}

func (cleanupHandler) Revert(_ context.Context, _ journal.Env, e *journal.Entry) error {
	if failedApply(e) {
		return nil
	}
	return journal.CannotUndo("deleted temporary/cache files cannot be restored (they are regenerated by Windows/apps as needed)")
}

func runCleanup(c *cli.Ctx, args []string) error {
	var ids []string
	for _, cc := range cleanCats {
		ids = append(ids, cc.ID)
	}
	fs := c.Flags("windows cleanup", "Size report by default; deletes with --apply. Categories: "+strings.Join(ids, ",")+
		"\nDefault: temp,wintemp,wer,thumbs. dxcache, do and wucleanup are opt-in. Downloads and the Recycle Bin are never touched.")
	cats := fs.String("categories", "temp,wintemp,wer,thumbs", "comma-separated categories")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	var sel []cleanCat
	for _, id := range splitList(*cats) {
		found := false
		for _, cc := range cleanCats {
			if strings.EqualFold(cc.ID, id) {
				sel = append(sel, cc)
				found = true
			}
		}
		if !found {
			return fmt.Errorf("%w: unknown category %q (valid: %s)", cli.ErrUsage, id, strings.Join(ids, ","))
		}
	}
	now := time.Now()
	rep := CleanReport{}
	plan := cli.Plan{Title: "Disk cleanup", PerUserProfile: true}
	var warns []string
	for _, cc := range sel {
		st := CleanStat{ID: cc.ID, Title: cc.Title, Roots: cc.Roots()}
		if cc.ID == "temp" {
			if why := unsafeRoot(st.Roots[0]); why != "" {
				c.UI.Warn("temp: not cleaning %s: %s. Point the TEMP variable to a folder of its own first", st.Roots[0], why)
				st.Note, st.Roots = "skipped: "+why, nil
			}
		}
		switch cc.Special {
		case "wucleanup":
			st.Note = "size not measured (use DISM /AnalyzeComponentStore)"
		default:
			for _, r := range st.Roots {
				Sweep(r, cc.Pattern, cc.MinAge, now, false, &st)
			}
			if !c.Elevated && (cc.ID == "wintemp" || cc.ID == "wer" || cc.ID == "do") {
				st.Note = "partial size (some folders need administrator rights to read)"
			}
		}
		if cc.Warning != "" {
			warns = append(warns, cc.ID+": "+cc.Warning)
		}
		rep.Total += st.Bytes
		rep.Categories = append(rep.Categories, st)
		if st.Bytes > 0 || cc.Special != "" {
			plan.Changes = append(plan.Changes, cli.Change{Target: cc.Title, From: human(st.Bytes), To: "deleted", Note: st.Note})
		}
	}
	plan.Warning = strings.Join(warns, "\n")
	if !c.Opts.Apply {
		if err := emitClean(c, rep); err != nil {
			return err
		}
		for _, w := range warns {
			c.UI.Warn("%s", w)
		}
		c.UI.Info("size report only — nothing deleted. Re-run with --apply (administrator) to delete.")
		return nil
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for i, cc := range sel {
		st := &rep.Categories[i]
		if cc.Special == "" && len(st.Roots) == 0 {
			continue // skipped above
		}
		err := ss.Do(c, kindCleanup, "cleanup "+cc.ID, map[string]any{"category": cc.ID, "bytes": st.Bytes}, map[string]any{"category": cc.ID}, func() error {
			switch cc.Special {
			case "do":
				before := st.Bytes
				if _, err := ps(c, c.Run, "Delete-DeliveryOptimizationCache -Force"); err != nil {
					return err
				}
				st.Freed = before
				st.Note = "freed amount = size measured before deletion"
			case "wucleanup":
				sp := c.UI.Spin("DISM /StartComponentCleanup running (minutes)")
				_, err := c.Run.Run(core.WithTimeout(c, core.TimeoutRepair), "dism.exe", "/Online", "/Cleanup-Image", "/StartComponentCleanup")
				sp.Stop()
				var ee *core.ExecError
				if errors.As(err, &ee) {
					return fmt.Errorf("DISM: %s", DISMExit(ee.ExitCode))
				}
				return err
			default:
				st.Files, st.Bytes, st.Skipped = 0, 0, 0
				for _, r := range st.Roots {
					Sweep(r, cc.Pattern, cc.MinAge, now, true, st)
				}
			}
			return nil
		})
		if err != nil {
			c.UI.Warn("%s: %v", cc.ID, err)
		}
		rep.Freed += st.Freed
	}
	rep.Applied = true
	return emitClean(c, rep)
}

func emitClean(c *cli.Ctx, rep CleanReport) error {
	return c.Emit(rep, func() {
		c.UI.Header("Disk cleanup")
		var rows [][]string
		for _, s := range rep.Categories {
			rows = append(rows, []string{s.ID, s.Title, fmt.Sprint(s.Files), human(s.Bytes), human(s.Freed), fmt.Sprint(s.Skipped), s.Note})
		}
		c.UI.Table([]string{"ID", "CATEGORY", "FILES", "SIZE", "FREED", "SKIPPED", "NOTE"}, rows)
		if rep.Applied {
			c.UI.OK("freed %s (locked/in-use files and links were skipped)", human(rep.Freed))
		} else {
			c.UI.Info("reclaimable: %s", human(rep.Total))
		}
	})
}
