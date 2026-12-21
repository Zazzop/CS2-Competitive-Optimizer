package gpu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/steam"
)

// KindShaderCache records a (non-reversible) shader cache clear.
const KindShaderCache = "gpu-shadercache"

func init() {
	journal.Register(KindShaderCache, shaderCacheHandler{})
}

// CacheDir is one known shader cache location.
type CacheDir struct {
	Owner  string `json:"owner"`
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Bytes  int64  `json:"bytes"`
	Files  int    `json:"files"`
	Note   string `json:"note,omitempty"`
}

// processLister is swapped in tests.
var processLister core.ProcessLister = core.ListProcesses

// envFunc is swapped in tests.
var envFunc = os.Getenv

// KnownCacheDirs returns every shader cache directory this tool may clear.
// Nothing outside this list is ever deleted.
func KnownCacheDirs(steamLibs []string) []CacheDir {
	local := envFunc("LOCALAPPDATA")
	prof := envFunc("USERPROFILE")
	var ds []CacheDir
	add := func(owner, p, note string) {
		if p != "" && filepath.IsAbs(p) {
			ds = append(ds, CacheDir{Owner: owner, Path: filepath.Clean(p), Note: note})
		}
	}
	if local != "" {
		add("NVIDIA DirectX", filepath.Join(local, "NVIDIA", "DXCache"), "")
		add("NVIDIA OpenGL/Vulkan", filepath.Join(local, "NVIDIA", "GLCache"), "")
		add("Windows D3D", filepath.Join(local, "D3DSCache"), "Disk Cleanup › DirectX Shader Cache")
		add("AMD DirectX", filepath.Join(local, "AMD", "DxCache"), "")
		add("AMD DXC", filepath.Join(local, "AMD", "DxcCache"), "")
		add("AMD Vulkan", filepath.Join(local, "AMD", "VkCache"), "")
		add("AMD OpenGL", filepath.Join(local, "AMD", "GLCache"), "")
		add("Intel", filepath.Join(local, "Intel", "ShaderCache"), "path unverified")
	}
	if prof != "" {
		ll := filepath.Join(prof, "AppData", "LocalLow", "NVIDIA")
		add("NVIDIA DirectX (LocalLow)", filepath.Join(ll, "DXCache"), "newer drivers")
		add("NVIDIA per-driver DX", filepath.Join(ll, "PerDriverVersion", "DXCache"), "drivers ~545+")
		add("NVIDIA per-driver GL", filepath.Join(ll, "PerDriverVersion", "GLCache"), "")
	}
	for _, lib := range steamLibs {
		add("Steam shader pre-cache (CS2)", filepath.Join(lib, "steamapps", "shadercache", steam.CS2AppID), "Steam regenerates/re-downloads it")
	}
	return ds
}

// isInside reports whether p is strictly inside root.
func isInside(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

// measure fills Exists/Bytes/Files without following links/junctions.
func measure(d *CacheDir) {
	st, err := os.Lstat(d.Path)
	if err != nil || !st.IsDir() {
		return
	}
	d.Exists = true
	_ = filepath.WalkDir(d.Path, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if e.Type().IsRegular() {
			if info, err := e.Info(); err == nil {
				d.Bytes += info.Size()
				d.Files++
			}
		}
		return nil
	})
}

// ClearResult reports one directory's clear.
type ClearResult struct {
	Path    string `json:"path"`
	Deleted int    `json:"deleted"`
	Freed   int64  `json:"freedBytes"`
	Skipped int    `json:"skippedLocked"`
}

// clearDir deletes the *contents* of a known cache dir, never the dir
// itself, never following reparse points, skipping locked files.
func clearDir(root string) ClearResult {
	r := ClearResult{Path: root}
	var dirs []string
	_ = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		if !isInside(root, p) {
			return fs.SkipDir
		}
		if e.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		info, ierr := e.Info()
		if err := os.Remove(p); err != nil {
			r.Skipped++
			return nil
		}
		r.Deleted++
		if ierr == nil {
			r.Freed += info.Size()
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i]) // only succeeds when empty
	}
	return r
}

type shaderCacheHandler struct{}

func (shaderCacheHandler) Validate(e *journal.Entry) error {
	var b struct {
		Dirs []string `json:"dirs"`
	}
	return json.Unmarshal(e.Before, &b)
}

func (shaderCacheHandler) Revert(context.Context, journal.Env, *journal.Entry) error {
	return journal.CannotUndo("shader caches cannot be restored and do not need to be: the driver/Windows/Steam rebuild them automatically the next time each game runs (expect a few minutes of first-run stutter)")
}

// ShaderCacheReport is the result of gpu shadercache.
type ShaderCacheReport struct {
	Dirs    []CacheDir    `json:"dirs"`
	Total   int64         `json:"totalBytes"`
	Cleared []ClearResult `json:"cleared,omitempty"`
}

func (r ShaderCacheReport) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, d := range r.Dirs {
		rows = append(rows, []string{d.Owner, d.Path, fmt.Sprint(d.Exists), fmt.Sprint(d.Bytes), fmt.Sprint(d.Files)})
	}
	return []string{"owner", "path", "exists", "bytes", "files"}, rows
}

// steamLibsFunc and cs2ExeFunc are swapped in tests so they never see a real Steam install.
var (
	steamLibsFunc = steamLibraries
	cs2ExeFunc    = cs2ExePath
)

func steamLibraries(c *cli.Ctx) []string {
	in, err := steam.Detect(c.Reg, c.Cfg.SteamPath)
	if in == nil || (err != nil && !errors.Is(err, steam.ErrCS2NotFound)) {
		return nil
	}
	if in.CS2Library != "" {
		return []string{in.CS2Library}
	}
	return in.Libraries
}

func runShaderCache(c *cli.Ctx, args []string) error {
	fs := c.Flags("gpu shadercache", "Shows shader cache sizes. --clear deletes cache *contents* (troubleshooting only: after a driver update or with corrupted-cache stutter).\nClearing is NOT a performance tweak: every game recompiles shaders on its next start (first-match stutter).")
	clear := fs.Bool("clear", false, "delete the contents of the caches (preview unless --apply)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	rep := ShaderCacheReport{Dirs: KnownCacheDirs(steamLibsFunc(c))}
	for i := range rep.Dirs {
		measure(&rep.Dirs[i])
		rep.Total += rep.Dirs[i].Bytes
	}
	if !*clear {
		return c.Emit(rep, func() { renderCaches(c, rep) })
	}
	if len(core.FindProcess(processLister, "cs2.exe")) > 0 {
		return errors.New("CS2 is running — close it first (its shader cache files are in use)")
	}
	plan := cli.Plan{Title: "Clear shader caches", Warning: "Not reversible and not a performance tweak: shaders are rebuilt on the next game start, causing temporary stutter. Locked files are skipped."}
	var targets []string
	for _, d := range rep.Dirs {
		if d.Exists && d.Files > 0 {
			plan.Changes = append(plan.Changes, cli.Change{Target: d.Path, From: fmt.Sprintf("%s in %d files", human(d.Bytes), d.Files), To: "empty", Note: d.Owner})
			targets = append(targets, d.Path)
		}
	}
	if !c.Opts.JSON {
		renderCaches(c, rep)
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	err = ss.Do(c, KindShaderCache, "shader caches", map[string]any{"dirs": targets}, map[string]any{"cleared": true}, func() error {
		known := KnownCacheDirs(steamLibsFunc(c))
		for _, t := range targets {
			ok := false
			for _, k := range known {
				if strings.EqualFold(k.Path, t) {
					ok = true
				}
			}
			if !ok {
				continue // never delete outside the known list
			}
			rep.Cleared = append(rep.Cleared, clearDir(t))
		}
		return nil
	})
	if err != nil {
		return err
	}
	var freed int64
	skipped := 0
	for _, r := range rep.Cleared {
		freed += r.Freed
		skipped += r.Skipped
	}
	c.UI.OK("freed %s; %d locked file(s) skipped", human(freed), skipped)
	return c.Emit(rep, nil)
}

func renderCaches(c *cli.Ctx, rep ShaderCacheReport) {
	u := c.UI
	u.Header("Shader caches")
	var rows [][]string
	for _, d := range rep.Dirs {
		size := "-"
		if d.Exists {
			size = fmt.Sprintf("%s (%d files)", human(d.Bytes), d.Files)
		}
		rows = append(rows, []string{d.Owner, size, d.Path})
	}
	u.Table([]string{"CACHE", "SIZE", "PATH"}, rows)
	u.KV([][2]string{{"Total", human(rep.Total)}})
	u.Info("Shader cache size limit (NVCP › Shader Cache Size: 10 GB/Unlimited) is a driver-profile setting — change it in the NVIDIA Control Panel.")
}

func human(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(b)/(1<<10))
	}
	return fmt.Sprintf("%d B", b)
}
