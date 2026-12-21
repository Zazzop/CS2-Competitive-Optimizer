package gpu

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/hw"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/steam"
)

// Registry locations (see docs/research/gpu-windows-performance.md §8).
const (
	hagsKey       = `SYSTEM\CurrentControlSet\Control\GraphicsDrivers`
	hagsValue     = "HwSchMode" // 2 = on, 1 = off, absent = OS default
	gameBarKey    = `Software\Microsoft\GameBar`
	gameModeValue = "AutoGameModeEnabled" // 1 = on, 0 = off, absent = OS default (on)
	gpuPrefKey    = `Software\Microsoft\DirectX\UserGpuPreferences`
	globalPrefVal = "DirectXUserGlobalSettings"
)

func init() {
	journal.AllowRegistry("HKLM", hagsKey)
	journal.AllowRegistry("HKCU", gameBarKey)
	journal.AllowRegistry("HKCU", gpuPrefKey)
}

// ---------------------------------------------------------------- pref strings

// Pref is one "key=value" pair of a DirectX preference string.
type Pref struct{ Key, Value string }

// ParsePrefs parses "SwapEffectUpgradeEnable=1;GpuPreference=2;".
func ParsePrefs(s string) []Pref {
	var out []Pref
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		out = append(out, Pref{strings.TrimSpace(k), strings.TrimSpace(v)})
	}
	return out
}

// GetPref returns the value of key (case-insensitive).
func GetPref(s, key string) (string, bool) {
	for _, p := range ParsePrefs(s) {
		if strings.EqualFold(p.Key, key) {
			return p.Value, true
		}
	}
	return "", false
}

// MergePref sets key=value while preserving every other pair and order.
func MergePref(s, key, value string) string {
	ps := ParsePrefs(s)
	found := false
	for i := range ps {
		if strings.EqualFold(ps[i].Key, key) {
			ps[i].Value, found = value, true
		}
	}
	if !found {
		ps = append(ps, Pref{key, value})
	}
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.Key + "=" + p.Value + ";")
	}
	return b.String()
}

// ---------------------------------------------------------------- state

// WinGPUState is the Windows-side graphics configuration.
type WinGPUState struct {
	HAGS          string `json:"hags"`     // on / off / os-default
	GameMode      string `json:"gameMode"` // on / off / os-default (on)
	WindowedOpt   string `json:"windowedGamesOptimization"`
	GlobalPrefs   string `json:"directxGlobalSettings,omitempty"`
	CS2Exe        string `json:"cs2Exe,omitempty"`
	CS2GPUPref    string `json:"cs2GpuPreference"` // high / power / default / not-set
	CS2PrefString string `json:"cs2PrefString,omitempty"`
	Hybrid        bool   `json:"hybrid"`
}

func regDword(reg core.Registry, hive, key, name string) (uint64, bool) {
	v, err := reg.Get(hive, key, name)
	if err != nil || !v.Exists || (v.Type != "DWORD" && v.Type != "QWORD") {
		return 0, false
	}
	return v.Num, true
}

func regString(reg core.Registry, hive, key, name string) (string, bool) {
	v, err := reg.Get(hive, key, name)
	if err != nil || !v.Exists {
		return "", false
	}
	return v.Str, true
}

// ReadWinGPUState reads the state (registry only; cs2Exe may be "").
func ReadWinGPUState(reg core.Registry, cs2Exe string, hybrid bool) WinGPUState {
	st := WinGPUState{CS2Exe: cs2Exe, Hybrid: hybrid, HAGS: "os-default", GameMode: "os-default (on)", CS2GPUPref: "not-set"}
	if n, ok := regDword(reg, "HKLM", hagsKey, hagsValue); ok {
		switch n {
		case 2:
			st.HAGS = "on"
		case 1:
			st.HAGS = "off"
		default:
			st.HAGS = fmt.Sprintf("unknown (%d)", n)
		}
	}
	if n, ok := regDword(reg, "HKCU", gameBarKey, gameModeValue); ok {
		st.GameMode = map[bool]string{true: "on", false: "off"}[n == 1]
	}
	st.GlobalPrefs, _ = regString(reg, "HKCU", gpuPrefKey, globalPrefVal)
	st.WindowedOpt = "os-default"
	if v, ok := GetPref(st.GlobalPrefs, "SwapEffectUpgradeEnable"); ok {
		st.WindowedOpt = map[bool]string{true: "on", false: "off"}[v == "1"]
	}
	if cs2Exe != "" {
		if s, ok := regString(reg, "HKCU", gpuPrefKey, cs2Exe); ok {
			st.CS2PrefString = s
			if v, ok := GetPref(s, "GpuPreference"); ok {
				st.CS2GPUPref = map[string]string{"0": "default", "1": "power", "2": "high"}[v]
				if st.CS2GPUPref == "" {
					st.CS2GPUPref = "unknown (" + v + ")"
				}
			}
		}
	}
	return st
}

func cs2ExePath(c *cli.Ctx) string {
	in, err := steam.Detect(c.Reg, c.Cfg.SteamPath)
	if err != nil || in == nil {
		return ""
	}
	return in.CS2Exe
}

func hybridSystem(c *cli.Ctx) bool {
	in, err := hw.Detect(c)
	return err == nil && in.Hybrid
}

// ---------------------------------------------------------------- commands

func toggleFlags(c *cli.Ctx, path, usage string, args []string) (on, off bool, err error) {
	fs := c.Flags(path, usage)
	e := fs.Bool("enable", false, "turn on (preview unless --apply)")
	d := fs.Bool("disable", false, "turn off (preview unless --apply)")
	if err := cli.Parse(fs, args, false); err != nil {
		return false, false, err
	}
	if *e && *d {
		return false, false, fmt.Errorf("%w: --enable and --disable are exclusive", cli.ErrUsage)
	}
	return *e, *d, nil
}

func runHAGS(c *cli.Ctx, args []string) error {
	on, off, err := toggleFlags(c, "gpu hags", "Hardware-accelerated GPU scheduling (HKLM\\...\\GraphicsDrivers HwSchMode: 2=on, 1=off). Requires a reboot.\n"+
		"Evidence class C/E: Microsoft expects no significant change; no CS2-specific proof. Measure with 'cs2opt benchmark run' before and after.", args)
	if err != nil {
		return err
	}
	st := ReadWinGPUState(c.Reg, "", false)
	if !on && !off {
		return c.Emit(st, func() {
			c.UI.Header("Hardware-accelerated GPU scheduling")
			c.UI.KV([][2]string{{"HAGS", st.HAGS}, {"Class", "C/E — measure, don't assume"}})
			c.UI.Info("The Settings toggle only exists when GPU + driver (WDDM 2.7+) support HAGS. Change: cs2opt gpu hags --enable|--disable --apply (reboot required)")
		})
	}
	want := uint32(1)
	if on {
		want = 2
	}
	cur, _ := c.Reg.Get("HKLM", hagsKey, hagsValue)
	plan := cli.Plan{Title: "Hardware-accelerated GPU scheduling", Warning: "Takes effect after a reboot. Benchmark before and after; revert if P1/1% lows get worse."}
	if !cur.Equal(core.Dword(want)) {
		plan.Changes = []cli.Change{{Target: `HKLM\` + hagsKey + `\` + hagsValue, From: cur.String(), To: core.Dword(want).String(), Note: map[bool]string{true: "on", false: "off"}[on]}}
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	if _, err := journal.SetRegistry(c, ss, c.Reg, "HKLM", hagsKey, hagsValue, core.Dword(want)); err != nil {
		return err
	}
	c.UI.OK("HAGS set — reboot to apply")
	return nil
}

func runGameMode(c *cli.Ctx, args []string) error {
	on, off, err := toggleFlags(c, "gpu gamemode", "Windows Game Mode (HKCU\\Software\\Microsoft\\GameBar AutoGameModeEnabled). Default on in Windows 11.\n"+
		"Required for AMD dual-CCD X3D V-Cache scheduling; otherwise class C (neutral).", args)
	if err != nil {
		return err
	}
	st := ReadWinGPUState(c.Reg, "", false)
	if !on && !off {
		return c.Emit(st, func() {
			c.UI.Header("Game Mode")
			c.UI.KV([][2]string{{"Game Mode", st.GameMode}})
		})
	}
	want := uint32(0)
	if on {
		want = 1
	}
	cur, _ := c.Reg.Get("HKCU", gameBarKey, gameModeValue)
	plan := cli.Plan{Title: "Windows Game Mode", Warning: "Applies to the user whose HKCU this elevated process sees (run elevation from your own account)."}
	if !cur.Equal(core.Dword(want)) {
		plan.Changes = []cli.Change{{Target: `HKCU\` + gameBarKey + `\` + gameModeValue, From: cur.String(), To: core.Dword(want).String()}}
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	_, err = journal.SetRegistry(c, ss, c.Reg, "HKCU", gameBarKey, gameModeValue, core.Dword(want))
	return err
}

// ProcGPU is one process's GPU engine utilisation.
type ProcGPU struct {
	PID  int     `json:"pid"`
	Name string  `json:"name"`
	Pct  float64 `json:"pct"`
}

// PerProcessGPU aggregates "\GPU Engine(*)\Utilization Percentage" samples
// by pid (instance names look like pid_1234_luid_..._engtype_3D).
func PerProcessGPU(sample map[string]float64, procs []core.Proc) []ProcGPU {
	by := map[int]float64{}
	for k, v := range sample {
		_, inst, ok := strings.Cut(k, "|")
		if !ok || !strings.HasPrefix(inst, "pid_") {
			continue
		}
		rest := strings.TrimPrefix(inst, "pid_")
		pidStr, _, _ := strings.Cut(rest, "_")
		pid, err := strconv.Atoi(pidStr)
		if err != nil {
			continue
		}
		by[pid] += v
	}
	names := map[int]string{}
	for _, p := range procs {
		names[int(p.PID)] = p.Name
	}
	var out []ProcGPU
	for pid, pct := range by {
		if pct < 0.5 {
			continue
		}
		n := names[pid]
		if n == "" {
			n = "(exited)"
		}
		out = append(out, ProcGPU{pid, n, pct})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pct > out[j].Pct })
	return out
}

// HWAccelResult is the result of gpu hwaccel.
type HWAccelResult struct {
	State     WinGPUState `json:"state"`
	Processes []ProcGPU   `json:"processes,omitempty"`
	Notes     []string    `json:"notes,omitempty"`
}

func runHWAccel(c *cli.Ctx, args []string) error {
	fs := c.Flags("gpu hwaccel", "Shows HAGS, Game Mode, 'Optimizations for windowed games' (DirectXUserGlobalSettings, merged — other keys are preserved),\n"+
		"cs2.exe GPU preference (matters on hybrid iGPU+dGPU systems) and per-process GPU usage.")
	win := fs.String("windowed-opt", "", "on|off: optimizations for windowed games (DX10/11 borderless/windowed only)")
	pref := fs.String("gpu-pref", "", "high|power|default: GPU preference for cs2.exe")
	force := fs.Bool("force", false, "allow --gpu-pref on non-hybrid systems")
	procs := fs.Bool("processes", true, "sample per-process GPU utilisation (PDH)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	exe := cs2ExeFunc(c)
	hybrid := hybridSystem(c)
	st := ReadWinGPUState(c.Reg, exe, hybrid)
	if *win == "" && *pref == "" {
		res := HWAccelResult{State: st}
		if *procs {
			if q, err := hw.OpenCounters([]string{`\GPU Engine(*)\Utilization Percentage`}); err == nil {
				if s, err := q.Sample(); err == nil {
					pl, _ := processLister()
					res.Processes = PerProcessGPU(s, pl)
				}
				q.Close()
			} else {
				res.Notes = append(res.Notes, "GPU engine counters unavailable: "+err.Error())
			}
		}
		return c.Emit(res, func() { renderHWAccel(c, res) })
	}
	plan := cli.Plan{Title: "Graphics settings", Warning: "HKCU changes apply to the account whose registry this elevated process sees. Restart CS2 afterwards."}
	type write struct {
		name string
		val  core.RegValue
	}
	var writes []write
	if *win != "" {
		v := map[string]string{"on": "1", "off": "0"}[strings.ToLower(*win)]
		if v == "" {
			return fmt.Errorf("%w: --windowed-opt must be on or off", cli.ErrUsage)
		}
		nv := MergePref(st.GlobalPrefs, "SwapEffectUpgradeEnable", v)
		if nv != st.GlobalPrefs {
			plan.Changes = append(plan.Changes, cli.Change{Target: `HKCU\` + gpuPrefKey + `\` + globalPrefVal, From: quoteOr(st.GlobalPrefs), To: nv, Note: "other keys preserved"})
			writes = append(writes, write{globalPrefVal, core.String(nv)})
		}
	}
	if *pref != "" {
		v := map[string]string{"high": "2", "power": "1", "default": "0"}[strings.ToLower(*pref)]
		if v == "" {
			return fmt.Errorf("%w: --gpu-pref must be high, power or default", cli.ErrUsage)
		}
		if exe == "" {
			return errors.New("cs2.exe not found (install CS2 or set steamPath in config.json)")
		}
		if !hybrid && !*force {
			return errors.New("not a hybrid (iGPU + dGPU) system — the GPU preference has no effect here (use --force to set it anyway)")
		}
		nv := MergePref(st.CS2PrefString, "GpuPreference", v)
		if nv != st.CS2PrefString {
			plan.Changes = append(plan.Changes, cli.Change{Target: `HKCU\` + gpuPrefKey + `\` + exe, From: quoteOr(st.CS2PrefString), To: nv})
			writes = append(writes, write{exe, core.String(nv)})
		}
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for _, w := range writes {
		if _, err := journal.SetRegistry(c, ss, c.Reg, "HKCU", gpuPrefKey, w.name, w.val); err != nil {
			return err
		}
	}
	return nil
}

func quoteOr(s string) string {
	if s == "" {
		return "(absent)"
	}
	return s
}

func renderHWAccel(c *cli.Ctx, r HWAccelResult) {
	u := c.UI
	st := r.State
	u.Header("Windows graphics settings")
	pref := st.CS2GPUPref
	if !st.Hybrid {
		pref += " (single-GPU system: no effect)"
	}
	u.KV([][2]string{
		{"HAGS", st.HAGS + "  [no measured CS2 effect]"},
		{"Game Mode", st.GameMode},
		{"Windowed games optimization", st.WindowedOpt + "  [for old windowed DX10/11 games; CS2 already uses the flip model]"},
		{"DirectXUserGlobalSettings", quoteOr(st.GlobalPrefs)},
		{"cs2.exe", quoteOr(st.CS2Exe)},
		{"cs2.exe GPU preference", pref},
	})
	if len(r.Processes) > 0 {
		u.Header("GPU usage by process (PDH, 1 sample)")
		var rows [][]string
		for i, p := range r.Processes {
			if i >= 12 {
				break
			}
			rows = append(rows, []string{strconv.Itoa(p.PID), p.Name, fmt.Sprintf("%.1f%%", p.Pct)})
		}
		u.Table([]string{"PID", "PROCESS", "GPU ENGINE %"}, rows)
		u.Info("background GPU users (browsers, overlays, wallpaper engines, recorders) compete with CS2 — close them while playing.")
	}
	for _, n := range r.Notes {
		u.Warn("%s", n)
	}
	u.Info("Verify the real presentation mode with 'cs2opt benchmark run' (PresentMode column: Hardware: Independent Flip / Legacy Flip = good).")
}

// ---------------------------------------------------------------- NVIDIA App guidance

// ProfileSetting is one NVIDIA driver-profile recommendation (read-only).
type ProfileSetting struct {
	Setting        string `json:"setting"`
	Recommendation string `json:"recommendation"`
	Class          string `json:"class"`
	Why            string `json:"why"`
}

// NVIDIAProfileGuide is the evidence-ranked table for the NVIDIA App (Graphics
// › Program Settings), or the classic Control Panel where it is still
// installed: NVIDIA retired it for new drivers with 610.47 in May 2026.
var NVIDIAProfileGuide = []ProfileSetting{
	{"In-game NVIDIA Reflex (setting.r_low_latency)", "Enabled (1); Enabled+Boost (2) only if GPU clocks dip while CPU-bound", "A", "NVIDIA measures lower latency with it. Some players measure better 1% lows without it (-noreflex): compare both"},
	{"Low Latency Mode", "default with Reflex on; On or Ultra if you use -noreflex", "C/E", "Reflex takes precedence over it; NVIDIA calls it the next best option when Reflex is not available. No CS2 latency test of -noreflex + Ultra was found"},
	{"Vertical sync", "Off; with G-SYNC: V-Sync on + Reflex or Low Latency Mode Ultra (caps itself below the refresh rate)", "A", "smooth without tearing, slightly more latency than uncapped with Reflex (NVIDIA latency guide)"},
	{"Power management mode (CS2 profile only)", "optional 'Prefer maximum performance' — never global", "C/B", "no CS2 measurement found; more heat and power, on laptops above all"},
	{"Shader Cache Size", "driver default; larger only if the cache keeps filling up", "C", "a larger cache only helps when shaders are thrown out and compiled again; no CS2 data"},
	{"Texture filtering - Quality", "default, or as you like it", "C", "no measured CS2 effect"},
	{"Threaded optimization", "Auto (default)", "C/E", "mixed anecdotes, no rigorous CS2 data"},
	{"G-SYNC / VRR", "hardware-dependent; competitive players often run uncapped with tearing", "B", "NVIDIA latency guide"},
	{"Resizable BAR for CS2", "leave it as the driver sets it", "C", "no proven effect in CS2"},
	{"NVIDIA App filters and recording", "off while playing", "B", "filters cost 2-10% and recording 2-3% in other games, the overlay itself nothing measurable (TechSpot, June 2026)"},
	{"MSI mode / write-combining / other registry hacks", "do not use", "D", "NVIDIA: situational, can make latency worse"},
}

func runNVProfile(c *cli.Ctx, args []string) error {
	if err := cli.Parse(c.Flags("gpu nvidia-profile", "Read-only guidance. cs2opt does not write NVIDIA driver profiles (DRS); set these in the NVIDIA App › Graphics › Program Settings › Counter-Strike 2 (older installs: NVIDIA Control Panel › Manage 3D settings)."), args, false); err != nil {
		return err
	}
	res := struct {
		Settings []ProfileSetting `json:"settings"`
		Source   string           `json:"source"`
	}{NVIDIAProfileGuide, "https://www.nvidia.com/en-us/geforce/guides/system-latency-optimization-guide"}
	return c.Emit(res, func() {
		c.UI.Header("NVIDIA driver profile for CS2 (guidance only)")
		var rows [][]string
		for _, s := range NVIDIAProfileGuide {
			rows = append(rows, []string{s.Class, s.Setting, s.Recommendation, s.Why})
		}
		c.UI.Table([]string{"CLASS", "SETTING", "RECOMMENDATION", "WHY"}, rows)
		c.UI.Info("source: %s", res.Source)
	})
}
