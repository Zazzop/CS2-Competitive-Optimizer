package cs2

import (
	"encoding/json"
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

// Profile is a competitive settings profile.
type Profile struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Goal        string            `json:"goal"`
	Video       map[string]string `json:"video"`
	Autoexec    map[string]string `json:"autoexec,omitempty"`
	Notes       []string          `json:"notes,omitempty"`
	Custom      bool              `json:"custom,omitempty"`
	Description string            `json:"description,omitempty"`
}

// Latency-critical keys shared by every built-in profile (class A).
func latencyCore(reflex string) map[string]string {
	return map[string]string{
		"setting.mat_vsync":       "0",
		"setting.r_low_latency":   reflex,
		"setting.fullscreen":      "1",
		"setting.coop_fullscreen": "0",
	}
}

func merge(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// Built-in profiles. They only prescribe settings with a measurable effect;
// visibility settings (shadows, contrast, resolution) are preference and are
// only written with --preferences or explicit flags.
var builtinProfiles = []Profile{
	{
		ID: "low-latency", Name: "Low Input Latency",
		Goal: "Minimum end-to-end latency: keep the GPU un-saturated so Reflex can keep the render queue empty.",
		Video: merge(latencyCore("2"), map[string]string{
			"setting.msaa_samples": "0", "setting.r_csgo_cmaa_enable": "1",
			"setting.videocfg_ao_detail": "0", "setting.videocfg_particle_detail": "0",
			"setting.shaderquality": "0", "setting.videocfg_hdr_detail": "3",
			"setting.videocfg_shadow_quality": "1", "setting.videocfg_parallax_detail": "0",
			"setting.videocfg_dynamic_shadows": "1", "setting.videocfg_fsr_detail": "0",
		}),
		Notes: []string{"Reflex On+Boost keeps GPU clocks high (more power/heat); use On (1) on laptops.",
			"Verify with 'cs2opt benchmark' that PresentMode is Hardware: Legacy/Independent Flip."},
	},
	{
		ID: "max-fps", Name: "Maximum FPS",
		Goal: "Highest average FPS: every GPU-heavy option at its cheapest.",
		Video: merge(latencyCore("1"), map[string]string{
			"setting.msaa_samples": "0", "setting.r_csgo_cmaa_enable": "0",
			"setting.videocfg_ao_detail": "0", "setting.videocfg_particle_detail": "0",
			"setting.shaderquality": "0", "setting.videocfg_hdr_detail": "3",
			"setting.videocfg_shadow_quality": "0", "setting.videocfg_parallax_detail": "0",
			"setting.videocfg_texture_detail": "0", "setting.videocfg_fsr_detail": "0",
			"setting.r_texturefilteringquality": "0", "setting.videocfg_dynamic_shadows": "1",
		}),
		Notes: []string{"Lowest shadow quality hides some player shadows — a visibility trade-off.",
			"On a CPU-bound system (common at 4:3 low-res) these settings raise average FPS only slightly; benchmark before/after."},
	},
	{
		ID: "stable-frametime", Name: "Stable Frametime",
		Goal: "Consistent frame pacing and high P1/P0.1: moderate settings plus a frame cap below your 1% low.",
		Video: merge(latencyCore("1"), map[string]string{
			"setting.msaa_samples": "2", "setting.r_csgo_cmaa_enable": "0",
			"setting.videocfg_ao_detail": "0", "setting.videocfg_particle_detail": "1",
			"setting.shaderquality": "0", "setting.videocfg_hdr_detail": "3",
			"setting.videocfg_shadow_quality": "1", "setting.videocfg_parallax_detail": "0",
			"setting.videocfg_dynamic_shadows": "1", "setting.videocfg_fsr_detail": "0",
		}),
		Notes: []string{"Set the cap with --fps-cap N (writes fps_max to autoexec.cfg). A good starting point is just below the P1 FPS of your last benchmark; measure again."},
	},
	{
		ID: "balanced", Name: "Balanced Competitive",
		Goal: "Latency-critical settings fixed, clear image, still well above refresh rate on mid/high-end GPUs.",
		Video: merge(latencyCore("1"), map[string]string{
			"setting.msaa_samples": "4", "setting.r_csgo_cmaa_enable": "0",
			"setting.videocfg_ao_detail": "0", "setting.videocfg_particle_detail": "1",
			"setting.shaderquality": "1", "setting.videocfg_hdr_detail": "3",
			"setting.videocfg_shadow_quality": "2", "setting.videocfg_parallax_detail": "1",
			"setting.videocfg_texture_detail": "1", "setting.videocfg_dynamic_shadows": "1",
			"setting.videocfg_fsr_detail": "0", "setting.r_texturefilteringquality": "3",
		}),
		Notes: []string{"Default comparison profile for 'cs2opt scan'."},
	},
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// ProfileIDs lists built-in and custom profile ids.
func ProfileIDs(c *cli.Ctx) []string {
	var ids []string
	for _, p := range builtinProfiles {
		ids = append(ids, p.ID)
	}
	for _, p := range customProfiles(c) {
		ids = append(ids, p.ID)
	}
	return ids
}

func profileDir(c *cli.Ctx) string { return filepath.Join(c.Paths.Data, "profiles") }

func customProfiles(c *cli.Ctx) []Profile {
	files, _ := filepath.Glob(filepath.Join(profileDir(c), "*.json"))
	var out []Profile
	for _, f := range files {
		p, err := readProfile(f)
		if err == nil {
			out = append(out, p)
		}
	}
	return out
}

func readProfile(path string) (Profile, error) {
	var p Profile
	b, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if err := ValidateProfile(p); err != nil {
		return p, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	p.Custom = true
	return p, nil
}

// ValidateProfile rejects unknown keys and non-numeric values so a custom
// profile can never write arbitrary content into CS2's config.
func ValidateProfile(p Profile) error {
	if !idRe.MatchString(p.ID) {
		return fmt.Errorf("invalid profile id %q (lowercase letters, digits, '-')", p.ID)
	}
	for k, v := range p.Video {
		if _, ok := videoKey(k); !ok {
			return fmt.Errorf("unknown video key %q", k)
		}
		if _, err := strconv.Atoi(v); err != nil {
			return fmt.Errorf("video key %s: value %q must be an integer", k, v)
		}
	}
	for k, v := range p.Autoexec {
		if _, ok := autoexecAllowed[k]; !ok {
			return fmt.Errorf("autoexec convar %q is not on the allowlist", k)
		}
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return fmt.Errorf("autoexec %s: value %q must be numeric", k, v)
		}
	}
	return nil
}

// LoadProfile finds a built-in or custom profile by id.
func LoadProfile(c *cli.Ctx, id string) (Profile, error) {
	for _, p := range builtinProfiles {
		if strings.EqualFold(p.ID, id) {
			return p, nil
		}
	}
	for _, p := range customProfiles(c) {
		if strings.EqualFold(p.ID, id) {
			return p, nil
		}
	}
	return Profile{}, fmt.Errorf("%w: unknown profile %q (available: %s)", cli.ErrUsage, id, strings.Join(ProfileIDs(c), ", "))
}

// GPUVendorFunc is wired by the app to the hardware module. It returns the
// primary GPU's vendor ("NVIDIA", "AMD", …); nil or an error = unknown.
var GPUVendorFunc func(c *cli.Ctx) (string, error)

// forGPU adapts a profile to the installed GPU: r_low_latency 2 (on + boost)
// is NVIDIA-only, so other vendors get 1 (AMD Anti-Lag 2 on).
func forGPU(c *cli.Ctx, p Profile) Profile {
	if GPUVendorFunc == nil || p.Video["setting.r_low_latency"] != "2" {
		return p
	}
	vendor, err := GPUVendorFunc(c)
	if err != nil || vendor == "" || vendor == "NVIDIA" {
		return p
	}
	p.Video = merge(p.Video, map[string]string{"setting.r_low_latency": "1"})
	p.Notes = append([]string{"r_low_latency is set to 1: boost (2) works only on NVIDIA GPUs, this PC has " + vendor + "."}, p.Notes...)
	return p
}

// ProTrend is an aggregate statistic about professional players' settings.
type ProTrend struct {
	Setting string `json:"setting"`
	Trend   string `json:"trend"`
	Kind    Impact `json:"kind"`
	Source  string `json:"source"`
}

// proTrends are aggregate, dated observations — deliberately not copies of
// individual players' configs, which change weekly and are unverifiable.
var proTrends = []ProTrend{
	{"Resolution", "1280x960 4:3 stretched is the most common (~53–61% of tracked pros), 1024x768 ~15%, 1920x1080 ~13% (2026 snapshots)", ImpactPreference, "https://prosettings.net/blog/cs2-resolutions/"},
	{"Aspect ratio", "4:3 used by roughly 59–78% depending on snapshot; stretched far more common than black bars", ImpactPreference, "https://prosettings.net/blog/cs2-resolutions/"},
	{"V-Sync", "off — universal among pros (adds latency)", ImpactLatency, "https://www.nvidia.com/en-us/geforce/guides/system-latency-optimization-guide/"},
	{"NVIDIA Reflex", "enabled (On or On+Boost)", ImpactLatency, "https://www.nvidia.com/en-us/geforce/guides/system-latency-optimization-guide/"},
	{"Display mode", "fullscreen", ImpactLatency, "https://www.nvidia.com/en-us/geforce/guides/system-latency-optimization-guide/"},
	{"Boost player contrast", "mostly enabled (visibility)", ImpactPreference, "https://prosettings.net/games/cs2/"},
	{"Shadows", "medium/high is common so player shadows render (visibility)", ImpactPreference, "https://prosettings.net/games/cs2/"},
}

func proCommands() []*cli.Command {
	return []*cli.Command{
		{Path: "pro list", Summary: "List competitive profiles (built-in and custom)", Run: runProList},
		{Path: "pro show", Summary: "Show a profile's settings with impact classification", Run: runProShow},
		{Path: "pro apply", Summary: "Apply a profile to cs2_video.txt (+ optional fps cap); CS2 must be closed", Mutates: true, Run: runProApply},
		{Path: "pro trends", Summary: "Aggregate pro-player setting trends with sources", Run: func(c *cli.Ctx, args []string) error {
			if err := cli.Parse(c.Flags("pro trends", ""), args, false); err != nil {
				return err
			}
			return c.Emit(proTrends, func() {
				c.UI.Header("Professional player trends (aggregate, dated)")
				var rows [][]string
				for _, t := range proTrends {
					rows = append(rows, []string{t.Setting, string(t.Kind), t.Trend})
				}
				c.UI.Table([]string{"SETTING", "KIND", "TREND"}, rows)
				c.UI.Info("individual pro configs change constantly and are self-reported — cs2opt does not copy them; only 'latency'/'performance' rows have a measurable effect")
			})
		}},
		{Path: "pro new", Summary: "Create a custom profile file from a built-in profile", Run: runProNew},
	}
}

func runProList(c *cli.Ctx, args []string) error {
	if err := cli.Parse(c.Flags("pro list", ""), args, false); err != nil {
		return err
	}
	all := append(append([]Profile{}, builtinProfiles...), customProfiles(c)...)
	return c.Emit(all, func() {
		c.UI.Header("Profiles")
		var rows [][]string
		for _, p := range all {
			kind := "built-in"
			if p.Custom {
				kind = "custom"
			}
			rows = append(rows, []string{p.ID, p.Name, kind, p.Goal})
		}
		c.UI.Table([]string{"ID", "NAME", "TYPE", "GOAL"}, rows)
	})
}

func runProShow(c *cli.Ctx, args []string) error {
	fs := c.Flags("pro show", "Usage: cs2opt pro show <profile>")
	if err := cli.Parse(fs, args, true); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%w: give one profile id", cli.ErrUsage)
	}
	p, err := LoadProfile(c, fs.Arg(0))
	if err != nil {
		return err
	}
	return c.Emit(p, func() {
		c.UI.Header(p.Name + " (" + p.ID + ")")
		c.UI.Println("  " + p.Goal)
		keys := make([]string, 0, len(p.Video))
		for k := range p.Video {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return rankKey(keys[i]) < rankKey(keys[j]) })
		var rows [][]string
		for _, k := range keys {
			m, _ := videoKey(k)
			rows = append(rows, []string{m.Label, p.Video[k], string(m.Impact), string(m.Class), m.Note})
		}
		c.UI.Table([]string{"SETTING", "VALUE", "IMPACT", "CLASS", "NOTE"}, rows)
		for _, n := range p.Notes {
			c.UI.Info("%s", n)
		}
	})
}

var resRe = regexp.MustCompile(`^(\d{3,4})x(\d{3,4})$`)

func runProApply(c *cli.Ctx, args []string) error {
	fs := c.Flags("pro apply", "Usage: cs2opt pro apply <profile> [--preferences] [--res 1024x768 --aspect 4:3] [--fps-cap N] --apply")
	pref := fs.Bool("preferences", false, "also write preference-only settings from the profile")
	res := fs.String("res", "", "resolution WxH (preference), e.g. 1024x768")
	aspect := fs.String("aspect", "", "aspect ratio 4:3, 16:9 or 16:10 (preference)")
	fpsCap := fs.Int("fps-cap", -1, "write fps_max to autoexec.cfg (0 = unlimited)")
	account := fs.String("user", "", "Steam account id (default: most recent)")
	if err := cli.Parse(fs, args, true); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%w: give one profile id", cli.ErrUsage)
	}
	p, err := LoadProfile(c, fs.Arg(0))
	if err != nil {
		return err
	}
	p = forGPU(c, p)
	path, err := videoTarget(c, *account)
	if err != nil {
		return err
	}
	v, err := LoadVideo(path)
	if err != nil {
		return fmt.Errorf("%w — start CS2 once so it creates its video config", err)
	}
	want := map[string]string{}
	for _, d := range Compare(v, p, *pref) {
		want[d.Key] = d.Target
	}
	if *res != "" {
		m := resRe.FindStringSubmatch(*res)
		if m == nil {
			return fmt.Errorf("%w: --res must look like 1024x768", cli.ErrUsage)
		}
		want["setting.defaultres"], want["setting.defaultresheight"] = m[1], m[2]
	}
	if *aspect != "" {
		ar := map[string]string{"4:3": "0", "16:9": "1", "16:10": "2"}[*aspect]
		if ar == "" {
			return fmt.Errorf("%w: --aspect must be 4:3, 16:9 or 16:10", cli.ErrUsage)
		}
		want["setting.aspectratiomode"] = ar
	}
	resW, resH := v.Get("setting.defaultres"), v.Get("setting.defaultresheight")
	if w, ok := want["setting.defaultres"]; ok {
		resW, resH = w, want["setting.defaultresheight"]
	}
	if mr := refreshAt(c, resW, resH); mr > 0 {
		want["setting.refreshrate_numerator"] = strconv.Itoa(mr)
		want["setting.refreshrate_denominator"] = "1"
	} else if MaxRefreshAtFunc != nil {
		c.UI.Warn("the primary monitor does not list %sx%s as a mode (GPU-scaled stretched res?) — refresh rate left unchanged; check it in-game", resW, resH)
	}
	plan := cli.Plan{Title: "Profile " + p.Name, Warning: "CS2 must be closed. Steam Cloud may sync cs2_video.txt; re-check after first launch."}
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return rankKey(keys[i]) < rankKey(keys[j]) })
	for _, k := range keys {
		if cur := v.Get(k); cur != want[k] {
			m, _ := videoKey(k)
			label := m.Label
			if label == "" {
				label = k
			}
			plan.Changes = append(plan.Changes, cli.Change{Target: label, From: orNA(cur), To: want[k], Note: string(m.Impact)})
			v.Set(k, want[k])
		}
	}
	var autoexecData []byte
	var autoexecPath string
	if *fpsCap >= 0 {
		in, _ := detect(c)
		if in == nil || in.GameCfgDir == "" {
			return fmt.Errorf("cannot locate game\\csgo\\cfg for autoexec.cfg")
		}
		autoexecPath = filepath.Join(in.GameCfgDir, "autoexec.cfg")
		cur, _ := os.ReadFile(autoexecPath)
		newData, changed := setAutoexecConvars(string(cur), map[string]string{"fps_max": strconv.Itoa(*fpsCap)})
		if changed {
			autoexecData = []byte(newData)
			plan.Changes = append(plan.Changes, cli.Change{Target: "autoexec.cfg fps_max", From: autoexecValue(string(cur), "fps_max"), To: strconv.Itoa(*fpsCap), Note: "frame cap"})
		}
	}
	if c.Opts.Apply && len(plan.Changes) > 0 {
		if err := requireClosed(c, false); err != nil {
			return err
		}
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		for _, n := range p.Notes {
			c.UI.Info("%s", n)
		}
		return err
	}
	if err := journal.WriteFile(c, ss, path, v.Bytes()); err != nil {
		return err
	}
	if autoexecData != nil {
		if err := journal.WriteFile(c, ss, autoexecPath, autoexecData); err != nil {
			return err
		}
	}
	c.UI.OK("profile %s applied. Benchmark before/after: cs2opt benchmark run --label %s", p.ID, p.ID)
	return nil
}

func runProNew(c *cli.Ctx, args []string) error {
	fs := c.Flags("pro new", "Usage: cs2opt pro new <new-id> [--from balanced]  — then edit the JSON file it prints")
	from := fs.String("from", "balanced", "profile to copy")
	if err := cli.Parse(fs, args, true); err != nil {
		return err
	}
	if fs.NArg() != 1 || !idRe.MatchString(fs.Arg(0)) {
		return fmt.Errorf("%w: give a new id (lowercase letters, digits, '-')", cli.ErrUsage)
	}
	base, err := LoadProfile(c, *from)
	if err != nil {
		return err
	}
	if _, err := LoadProfile(c, fs.Arg(0)); err == nil {
		return fmt.Errorf("%w: profile %q already exists", cli.ErrUsage, fs.Arg(0))
	}
	base.ID, base.Name, base.Custom = fs.Arg(0), "Custom: "+fs.Arg(0), false
	base.Notes = []string{"custom profile — values must be integers, keys must be known cs2_video.txt keys"}
	if err := os.MkdirAll(profileDir(c), 0o755); err != nil {
		return err
	}
	path := filepath.Join(profileDir(c), base.ID+".json")
	b, _ := json.MarshalIndent(base, "", "  ")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return err
	}
	c.UI.OK("created %s — edit it, then: cs2opt pro apply %s", path, base.ID)
	return nil
}
