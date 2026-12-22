package cs2

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/vdf"
)

// Impact distinguishes settings with measurable performance/latency effect
// from pure visual preference — the research policy requires this split.
type Impact string

const (
	ImpactLatency    Impact = "latency"     // measurable input-latency effect
	ImpactFPS        Impact = "performance" // measurable FPS/frametime effect
	ImpactPreference Impact = "preference"  // visibility/comfort, no reliable perf effect
)

// keyLowLatency is Reflex (NVIDIA) / Anti-Lag 2 (AMD).
const keyLowLatency = "setting.r_low_latency"

// VideoKey documents one cs2_video.txt key.
type VideoKey struct {
	Key    string       `json:"key"`
	Label  string       `json:"label"`
	Impact Impact       `json:"impact"`
	Class  advice.Class `json:"class"`
	Values string       `json:"values"`
	Note   string       `json:"note"`
}

// videoKeys: key names from Valve's video_defaults_*.txt (SteamTracking) and
// AveYo's CS2 launcher, never from Deadlock (r_citadel_*) configs. Values are
// those of CS2's own settings page (settings_video.xml, build 1.42.0.2).
//
// FPS costs are average FPS against the lowest value, from two tests at
// 1280x960: 9Erza, April 2026 (7800X3D, RX 9070 XT) and ThourCS2, August 2025
// (9800X3D, RTX 5070). They hold for those PCs only; 1% lows barely moved.
var videoKeys = []VideoKey{
	{"setting.mat_vsync", "V-Sync", ImpactLatency, advice.ClassProven, "0 off / 1 on", "V-Sync on its own adds latency. With G-SYNC, Valve and NVIDIA recommend V-Sync and Reflex together with it: smooth, slightly more latency than uncapped"},
	{"setting.r_low_latency", "Reflex / Anti-Lag 2", ImpactLatency, advice.ClassProven, "0 off / 1 on / 2 on+boost (NVIDIA only)", "shortens the render queue, so it helps most when GPU-bound; boost keeps GPU clocks up (more power). Some players measure better 1% lows without it: measure both"},
	{"setting.fullscreen", "Exclusive fullscreen", ImpactLatency, advice.ClassHardware, "1 exclusive / 0 windowed", "bypasses the desktop compositor. FPS is about the same as borderless (+0.9% in one test); check PresentMode with a benchmark"},
	{"setting.coop_fullscreen", "Fullscreen windowed", ImpactLatency, advice.ClassHardware, "0 / 1", "fine when PresentMode says Independent Flip; Composed adds latency"},
	{"setting.msaa_samples", "MSAA", ImpactFPS, advice.ClassHardware, "0/2/4/8", "2x costs 4-10%, 4x 6-12%, 8x 12-18% average FPS in two tests"},
	{"setting.r_csgo_cmaa_enable", "CMAA2", ImpactFPS, advice.ClassNeutral, "0/1", "cheap anti-aliasing: about 1% average FPS in one test"},
	{"setting.videocfg_shadow_quality", "Global shadow quality", ImpactFPS, advice.ClassHardware, "0 low … 3 very high", "Medium costs about 2%, High 5%, Very High 10-22% average FPS. Player shadows come from Dynamic Shadows, not from this setting"},
	{"setting.videocfg_dynamic_shadows", "Dynamic shadows", ImpactPreference, advice.ClassNeutral, "0 sun only / 1 all", "All lets players cast shadows from every light; Valve warns that Sun Only can be a competitive disadvantage. Costs under 1%"},
	{"setting.videocfg_texture_detail", "Model/texture detail", ImpactFPS, advice.ClassHardware, "0–2", "Medium costs about 3%, High 5-9% average FPS; also uses more VRAM"},
	{"setting.r_texturefilteringquality", "Texture filtering", ImpactPreference, advice.ClassNeutral, "0 bilinear … 5 AF16x", "AF16x costs about 1%; avoid Trilinear, it had 6.5% worse 1% lows in one test"},
	{"setting.shaderquality", "Shader detail", ImpactFPS, advice.ClassHardware, "0/1", "High costs about 1.5%"},
	{"setting.videocfg_particle_detail", "Particle detail", ImpactFPS, advice.ClassHardware, "0–3", "Medium and High cost about 4%, Very High about 10%; High and Very High also had worse 0.1% lows"},
	{"setting.videocfg_ao_detail", "Ambient occlusion", ImpactFPS, advice.ClassHardware, "0 off / 2 medium / 3 high", "about 1%, no competitive benefit"},
	{"setting.videocfg_parallax_detail", "Parallax occlusion", ImpactFPS, advice.ClassNeutral, "0/1", "no CS2 measurement found"},
	{"setting.videocfg_hdr_detail", "HDR", ImpactFPS, advice.ClassNeutral, "-1 quality / 3 performance", "Quality costs about 1%"},
	{"setting.videocfg_fsr_detail", "FSR upscaling", ImpactPreference, advice.ClassNeutral, "0 off / 1 ultra quality / 2 quality / 3 balanced / 4 performance", "lowers GPU load but blurs; can only help when the GPU is the limit"},
	{"setting.defaultres", "Resolution width", ImpactPreference, advice.ClassHardware, "px", "lower raises average FPS; in one test 1280x960 gave 22% more than 1080p but only 5% better 1% lows"},
	{"setting.defaultresheight", "Resolution height", ImpactPreference, advice.ClassHardware, "px", ""},
	{"setting.aspectratiomode", "Aspect ratio", ImpactPreference, advice.ClassNeutral, "0 4:3 / 1 16:9 / 2 16:10", "preference"},
	{"setting.refreshrate_numerator", "Refresh rate", ImpactLatency, advice.ClassProven, "Hz", "must equal the monitor's maximum"},
}

func videoKey(k string) (VideoKey, bool) {
	for _, v := range videoKeys {
		if strings.EqualFold(v.Key, k) {
			return v, true
		}
	}
	return VideoKey{}, false
}

// VideoFile wraps a parsed cs2_video.txt.
type VideoFile struct {
	Path string
	Root *vdf.Node
}

func (v *VideoFile) block() *vdf.Node {
	if b := v.Root.Get("video.cfg"); b != nil && b.IsObject {
		return b
	}
	return v.Root.Ensure("video.cfg")
}

// Get returns a setting value ("" if absent).
func (v *VideoFile) Get(key string) string {
	if n := v.block().Get(key); n != nil {
		return n.Value
	}
	return ""
}

// Set changes a setting in place, preserving everything else.
func (v *VideoFile) Set(key, val string) { v.block().Set(key, val) }

// Bytes serialises the file.
func (v *VideoFile) Bytes() []byte { return []byte(vdf.Marshal(v.Root)) }

// LoadVideo parses cs2_video.txt.
func LoadVideo(path string) (*VideoFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	root, err := vdf.ParseString(string(b))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if root.Get("video.cfg") == nil {
		return nil, fmt.Errorf("%s: no \"video.cfg\" block — not a CS2 video config", filepath.Base(path))
	}
	return &VideoFile{Path: path, Root: root}, nil
}

// MaxRefreshAtFunc is wired by the app to the display module (kept as a hook
// so this package does not depend on it). It returns the primary display's
// highest refresh rate AT the given resolution (0 = resolution not offered),
// so a profile never writes a rate the monitor cannot run at CS2's
// resolution. nil = unknown.
var MaxRefreshAtFunc func(c *cli.Ctx, w, h int) (int, error)

// refreshAt resolves the max refresh for w×h, or 0 when unknown.
func refreshAt(c *cli.Ctx, w, h string) int {
	if MaxRefreshAtFunc == nil {
		return 0
	}
	wi, _ := strconv.Atoi(w)
	hi, _ := strconv.Atoi(h)
	if wi <= 0 || hi <= 0 {
		return 0
	}
	mr, err := MaxRefreshAtFunc(c, wi, hi)
	if err != nil {
		return 0
	}
	return mr
}

// VideoDiff is one setting compared against a profile.
type VideoDiff struct {
	Key     string       `json:"key"`
	Label   string       `json:"label"`
	Current string       `json:"current"`
	Target  string       `json:"target"`
	Impact  Impact       `json:"impact"`
	Class   advice.Class `json:"class"`
	Note    string       `json:"note"`
	Differs bool         `json:"differs"`
}

// Compare lists profile settings vs the file. Preference settings are only
// included when includePref is true.
func Compare(v *VideoFile, p Profile, includePref bool) []VideoDiff {
	var out []VideoDiff
	keys := make([]string, 0, len(p.Video))
	for k := range p.Video {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return rankKey(keys[i]) < rankKey(keys[j]) })
	for _, k := range keys {
		meta, _ := videoKey(k)
		if meta.Impact == ImpactPreference && !includePref {
			continue
		}
		cur := v.Get(k)
		out = append(out, VideoDiff{Key: k, Label: meta.Label, Current: cur, Target: p.Video[k],
			Impact: meta.Impact, Class: meta.Class, Note: meta.Note, Differs: cur != p.Video[k]})
	}
	return out
}

func rankKey(k string) int {
	for i, v := range videoKeys {
		if strings.EqualFold(v.Key, k) {
			return i
		}
	}
	return len(videoKeys)
}

type videoAnalysis struct {
	File       string      `json:"file"`
	Profile    string      `json:"profile"`
	Diffs      []VideoDiff `json:"diffs"`
	MaxRefresh int         `json:"monitorMaxRefresh,omitempty"`
	Refresh    string      `json:"configuredRefresh"`
	ReadOnly   bool        `json:"fileReadOnly"`
	FPSMax     string      `json:"fpsMax,omitempty"`
	Notes      []string    `json:"notes"`
}

func (a videoAnalysis) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, d := range a.Diffs {
		rows = append(rows, []string{d.Key, d.Label, d.Current, d.Target, string(d.Impact), string(d.Class), strconv.FormatBool(d.Differs)})
	}
	return []string{"key", "label", "current", "target", "impact", "class", "differs"}, rows
}

func videoCommands() []*cli.Command {
	return []*cli.Command{
		{Path: "cs2 video analyze", Summary: "Compare cs2_video.txt with a competitive profile (performance vs preference)", Run: runVideoAnalyze},
		{Path: "cs2 integrity", Summary: "Check CS2 config files for corruption, foreign keys, read-only flags and commands CS2 no longer has", Run: runIntegrity},
	}
}

func videoTarget(c *cli.Ctx, account string) (string, error) {
	in, err := detect(c)
	if in == nil {
		return "", err
	}
	u, err := in.PrimaryUser(account)
	if err != nil {
		return "", err
	}
	return filepath.Join(u.CfgDir, "cs2_video.txt"), nil
}

func machineConvars(videoPath string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(videoPath), "cs2_machine_convars.vcfg"))
	if err != nil {
		return out
	}
	root, err := vdf.ParseString(string(b))
	if err != nil {
		return out
	}
	if cv := root.Path("config", "convars"); cv != nil {
		for _, ch := range cv.Children {
			if !ch.IsObject {
				out[strings.ToLower(ch.Key)] = ch.Value
			}
		}
	}
	return out
}

func analyzeVideo(c *cli.Ctx, path, profile string, includePref bool) (videoAnalysis, error) {
	p, err := LoadProfile(c, profile)
	if err != nil {
		return videoAnalysis{}, err
	}
	p = forGPU(c, p)
	v, err := LoadVideo(path)
	if err != nil {
		return videoAnalysis{}, err
	}
	a := videoAnalysis{File: path, Profile: p.ID, Diffs: Compare(v, p, includePref), Refresh: v.Get("setting.refreshrate_numerator")}
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o200 == 0 {
		a.ReadOnly = true
		a.Notes = append(a.Notes, "cs2_video.txt is read-only: CS2 cannot save settings changes (some guides recommend this; it breaks in-game changes)")
	}
	if opt := lowLatencyOffFor(c, path); opt != "" {
		a.Diffs = slices.DeleteFunc(a.Diffs, func(d VideoDiff) bool { return d.Key == keyLowLatency })
		a.Notes = append(a.Notes, lowLatencyOffNote(opt))
	}
	if mr := refreshAt(c, v.Get("setting.defaultres"), v.Get("setting.defaultresheight")); mr > 0 {
		a.MaxRefresh = mr
		if cur, _ := strconv.Atoi(a.Refresh); cur > 0 && cur < mr-1 {
			a.Notes = append(a.Notes, fmt.Sprintf("CS2 is set to %d Hz but the monitor supports %d Hz at %sx%s — set it in-game or apply a profile", cur, mr, v.Get("setting.defaultres"), v.Get("setting.defaultresheight")))
		}
	}
	cv := machineConvars(path)
	if fm, ok := cv["fps_max"]; ok {
		a.FPSMax = fm
	} else {
		a.FPSMax = "400 (game default)"
	}
	a.Notes = append(a.Notes, "fps_max default is 400: if benchmarks show frames pinned at 2.5 ms you are capped, not GPU/CPU-limited (see 'cs2opt benchmark show')")
	return a, nil
}

func runVideoAnalyze(c *cli.Ctx, args []string) error {
	fs := c.Flags("cs2 video analyze", "")
	profile := fs.String("profile", "balanced", "profile to compare with: "+strings.Join(ProfileIDs(c), ", "))
	pref := fs.Bool("preferences", false, "include preference-only settings")
	account := fs.String("user", "", "Steam account id (default: most recent)")
	file := fs.String("file", "", "analyse this cs2_video.txt instead of the detected one")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	path := *file
	if path == "" {
		var err error
		if path, err = videoTarget(c, *account); err != nil {
			return err
		}
	}
	a, err := analyzeVideo(c, path, *profile, *pref)
	if err != nil {
		return err
	}
	return c.Emit(a, func() {
		u := c.UI
		u.Header("CS2 video settings vs profile '" + a.Profile + "'")
		var rows [][]string
		for _, d := range a.Diffs {
			mark := u.Green("ok")
			if d.Differs {
				mark = u.Yellow("differs")
			}
			rows = append(rows, []string{d.Label, orNA(d.Current), d.Target, string(d.Impact), string(d.Class), mark})
		}
		u.Table([]string{"SETTING", "CURRENT", "PROFILE", "IMPACT", "CLASS", ""}, rows)
		u.KV([][2]string{{"fps_max", a.FPSMax}, {"Refresh (cfg)", orNA(a.Refresh)}, {"Monitor max", strconvOr(a.MaxRefresh)}})
		for _, n := range a.Notes {
			u.Info("%s", n)
		}
		u.Info("apply with: cs2opt pro apply %s --apply   (CS2 must be closed)", a.Profile)
	})
}

func strconvOr(n int) string {
	if n <= 0 {
		return "unknown"
	}
	return strconv.Itoa(n) + " Hz"
}

// IntegrityIssue is one problem found by `cs2 integrity`.
type IntegrityIssue struct {
	File     string          `json:"file"`
	Severity advice.Severity `json:"severity"`
	Problem  string          `json:"problem"`
	Fix      string          `json:"fix"`
}

// CheckIntegrity inspects the user's CS2 config directory.
func CheckIntegrity(cfgDir, gameCfgDir string) []IntegrityIssue {
	var out []IntegrityIssue
	add := func(f string, s advice.Severity, p, fix string) {
		out = append(out, IntegrityIssue{File: f, Severity: s, Problem: p, Fix: fix})
	}
	entries, err := os.ReadDir(cfgDir)
	if err != nil {
		add(cfgDir, advice.Info, "config folder not found (CS2 never started with this account?)", "start CS2 once")
		return out
	}
	for _, e := range entries {
		name := e.Name()
		lower := strings.ToLower(name)
		if e.IsDir() || !(strings.HasSuffix(lower, ".txt") || strings.HasSuffix(lower, ".vcfg")) {
			continue
		}
		p := filepath.Join(cfgDir, name)
		b, err := os.ReadFile(p)
		if err != nil {
			add(name, advice.Warning, "unreadable: "+err.Error(), "check permissions")
			continue
		}
		if len(b) == 0 {
			add(name, advice.Warning, "empty file", "delete it; CS2 recreates defaults")
			continue
		}
		if _, err := vdf.ParseString(string(b)); err != nil {
			add(name, advice.Critical, "corrupt: "+err.Error(), "restore with 'cs2opt rollback' or delete it so CS2 regenerates it")
		}
		if strings.Contains(strings.ToLower(string(b)), "r_citadel_") {
			add(name, advice.Warning, "contains Deadlock (r_citadel_*) keys — copied from a non-CS2 config", "re-apply settings in-game or with 'cs2opt pro apply'")
		}
		if st, err := os.Stat(p); err == nil && st.Mode().Perm()&0o200 == 0 {
			add(name, advice.Warning, "read-only: CS2 cannot save changes", "clear the read-only attribute in file Properties")
		}
	}
	if gameCfgDir != "" {
		out = append(out, checkConfigFile(gameCfgDir, "autoexec.cfg", 0, map[string]bool{})...)
	}
	return out
}

type integrityResult struct {
	Issues []IntegrityIssue `json:"issues"`
}

func (r integrityResult) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, i := range r.Issues {
		rows = append(rows, []string{i.File, string(i.Severity), i.Problem, i.Fix})
	}
	return []string{"file", "severity", "problem", "fix"}, rows
}

func runIntegrity(c *cli.Ctx, args []string) error {
	fs := c.Flags("cs2 integrity", "Game binaries are verified by Steam: Library › CS2 › Properties › Installed Files › Verify integrity.")
	account := fs.String("user", "", "Steam account id (default: most recent)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	in, err := detect(c)
	if in == nil {
		return err
	}
	u, err := in.PrimaryUser(*account)
	if err != nil {
		return err
	}
	res := integrityResult{Issues: CheckIntegrity(u.CfgDir, in.GameCfgDir)}
	return c.Emit(res, func() {
		c.UI.Header("CS2 config integrity")
		if len(res.Issues) == 0 {
			c.UI.OK("all config files parse cleanly; no foreign keys, no read-only files")
		}
		var rows [][]string
		for _, i := range res.Issues {
			rows = append(rows, []string{i.File, string(i.Severity), i.Problem, i.Fix})
		}
		c.UI.Table([]string{"FILE", "SEVERITY", "PROBLEM", "FIX"}, rows)
		c.UI.Info("game files: use Steam's 'Verify integrity of game files' (cs2opt never modifies game files)")
	})
}

func init() {
	advice.Register(advice.Check{Name: "cs2-video", Module: "cs2", Run: func(c *cli.Ctx) ([]advice.Finding, error) {
		path, err := videoTarget(c, "")
		if err != nil {
			return nil, nil
		}
		in, _ := detect(c)
		var out []advice.Finding
		if in != nil {
			if u, err := in.PrimaryUser(""); err == nil {
				for _, i := range CheckIntegrity(u.CfgDir, in.GameCfgDir) {
					if i.Severity == advice.Info {
						continue
					}
					out = append(out, advice.Finding{ID: "cs2-integrity", Title: i.File + ": " + i.Problem, Severity: i.Severity, Fix: "cs2opt cs2 integrity"})
				}
			}
		}
		a, err := analyzeVideo(c, path, "balanced", false)
		if err != nil {
			return out, nil
		}
		for _, d := range a.Diffs {
			if d.Differs && d.Impact == ImpactLatency {
				out = append(out, advice.Finding{ID: "cs2-" + d.Key, Title: d.Label, Severity: advice.Suggest, Class: d.Class,
					Current: orNA(d.Current), Expected: d.Target, Detail: d.Note, Fix: "cs2opt pro apply balanced --apply"})
			}
		}
		for _, n := range a.Notes {
			if strings.Contains(n, "monitor supports") || strings.Contains(n, "read-only") {
				out = append(out, advice.Finding{ID: "cs2-video-note", Title: n, Severity: advice.Warning, Class: advice.ClassProven, Fix: "cs2opt cs2 video analyze"})
			}
		}
		return out, nil
	}})
}
