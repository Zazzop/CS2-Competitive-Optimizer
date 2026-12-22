package system

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const (
	kindPriority = "process-priority"
	kindAffinity = "process-affinity"
	ifeoCS2      = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Image File Execution Options\cs2.exe\PerfOptions`
)

// RawProc is one process snapshot.
type RawProc struct {
	PID        uint32
	Name, Path string
	CPU100ns   uint64
	WorkingSet uint64
	Private    uint64
	IOBytes    uint64
	Priority   uint32
	Affinity   uint64
	Access     bool
}

// Sampler takes process snapshots; ProcControl changes priority/affinity.
type Sampler interface {
	Snapshot() ([]RawProc, error)
}

// ProcControl changes live process scheduling.
type ProcControl interface {
	SetPriority(pid uint32, class uint32) error
	SetAffinity(pid uint32, mask uint64) error
}

// GPUCounter samples per-PID GPU utilisation.
type GPUCounter interface {
	Sample() (map[uint32]float64, error)
	Close()
}

// Swappable for tests.
var (
	sampler       Sampler     = winSampler{}
	control       ProcControl = winControl{}
	openGPU                   = newGPUCounter
	processLister             = core.ListProcesses
)

// GPUSample is one "\GPU Engine(*)\Utilization Percentage" instance value.
type GPUSample struct {
	Instance string
	Value    float64
}

var gpuInstRe = regexp.MustCompile(`pid_(\d+)_.*engtype_(.+)$`)

func parseGPUInstance(s string) (uint32, string, bool) {
	m := gpuInstRe.FindStringSubmatch(s)
	if m == nil {
		return 0, "", false
	}
	pid, err := strconv.ParseUint(m[1], 10, 32)
	if err != nil {
		return 0, "", false
	}
	return uint32(pid), m[2], true
}

// AggregateGPU sums per (pid, engine type) and takes the max over engine
// types per pid — the same aggregation Task Manager uses.
func AggregateGPU(samples []GPUSample) map[uint32]float64 {
	per := map[uint32]map[string]float64{}
	for _, s := range samples {
		pid, eng, ok := parseGPUInstance(s.Instance)
		if !ok {
			continue
		}
		if per[pid] == nil {
			per[pid] = map[string]float64{}
		}
		per[pid][eng] += s.Value
	}
	out := map[uint32]float64{}
	for pid, m := range per {
		for _, v := range m {
			if v > out[pid] {
				out[pid] = v
			}
		}
		if out[pid] > 100 {
			out[pid] = 100
		}
	}
	return out
}

var priorityNames = map[uint32]string{0x40: "idle", 0x4000: "belownormal", 0x20: "normal", 0x8000: "abovenormal", 0x80: "high", 0x100: "realtime"}

// PriorityClass parses a user-facing priority (realtime is never allowed).
func PriorityClass(s string) (uint32, bool) {
	switch strings.ToLower(strings.ReplaceAll(s, " ", "")) {
	case "belownormal":
		return 0x4000, true
	case "normal":
		return 0x20, true
	case "abovenormal":
		return 0x8000, true
	case "high":
		return 0x80, true
	}
	return 0, false
}

// ProcRow is one computed process line.
type ProcRow struct {
	PID        uint32  `json:"pid"`
	Name       string  `json:"name"`
	Path       string  `json:"path,omitempty"`
	CPU        float64 `json:"cpuPercent"`
	WorkingSet uint64  `json:"workingSetBytes"`
	Private    uint64  `json:"privateBytes"`
	IORate     float64 `json:"ioBytesPerSec"`
	GPU        float64 `json:"gpuPercent"` // -1 = not available
	Priority   string  `json:"priority"`
	Affinity   string  `json:"affinity,omitempty"`
	Access     bool    `json:"access"`
	CS2        bool    `json:"cs2,omitempty"`
}

// Compute derives CPU% and I/O rates from two snapshots.
func Compute(a, b []RawProc, wall time.Duration, ncpu int, gpu map[uint32]float64) []ProcRow {
	prev := map[uint32]RawProc{}
	for _, p := range a {
		prev[p.PID] = p
	}
	sec := wall.Seconds()
	var out []ProcRow
	for _, p := range b {
		r := ProcRow{PID: p.PID, Name: p.Name, Path: p.Path, WorkingSet: p.WorkingSet, Private: p.Private, Access: p.Access, GPU: -1,
			Priority: priorityNames[p.Priority], CS2: strings.EqualFold(p.Name, "cs2.exe")}
		if p.Affinity != 0 {
			r.Affinity = fmt.Sprintf("0x%X", p.Affinity)
		}
		if q, ok := prev[p.PID]; ok && q.Name == p.Name && sec > 0 && ncpu > 0 {
			if p.CPU100ns >= q.CPU100ns {
				r.CPU = float64(p.CPU100ns-q.CPU100ns) / (sec * 1e7 * float64(ncpu)) * 100
			}
			if p.IOBytes >= q.IOBytes {
				r.IORate = float64(p.IOBytes-q.IOBytes) / sec
			}
		}
		if gpu != nil {
			r.GPU = gpu[p.PID]
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CS2 != out[j].CS2 {
			return out[i].CS2
		}
		return out[i].CPU > out[j].CPU
	})
	return out
}

// ProcReport is the `system processes` result.
type ProcReport struct {
	Interval string    `json:"interval"`
	GPUNote  string    `json:"gpuNote,omitempty"`
	Rows     []ProcRow `json:"processes"`
}

func (r ProcReport) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, p := range r.Rows {
		rows = append(rows, []string{fmt.Sprint(p.PID), p.Name, fmt.Sprintf("%.1f", p.CPU), fmt.Sprintf("%.1f", p.GPU),
			fmt.Sprint(p.WorkingSet), fmt.Sprintf("%.0f", p.IORate), p.Priority, p.Affinity, p.Path})
	}
	return []string{"pid", "name", "cpu%", "gpu%", "workingSet", "ioBytesPerSec", "priority", "affinity", "path"}, rows
}

func sample(c *cli.Ctx, interval time.Duration) (ProcReport, error) {
	rep := ProcReport{Interval: interval.String()}
	g, gerr := openGPU()
	if gerr != nil {
		rep.GPUNote = "per-process GPU % unavailable: " + gerr.Error()
	} else {
		defer g.Close()
	}
	a, err := sampler.Snapshot()
	if err != nil {
		return rep, err
	}
	start := time.Now()
	select {
	case <-c.Done():
		return rep, c.Err()
	case <-time.After(interval):
	}
	b, err := sampler.Snapshot()
	if err != nil {
		return rep, err
	}
	var gpu map[uint32]float64
	if g != nil {
		if gpu, err = g.Sample(); err != nil {
			rep.GPUNote = "GPU sample failed: " + err.Error()
			gpu = nil
		}
	}
	rep.Rows = Compute(a, b, time.Since(start), runtime.NumCPU(), gpu)
	return rep, nil
}

type procState struct {
	PID   uint32 `json:"pid"`
	Name  string `json:"name"`
	Class uint32 `json:"class,omitempty"`
	Mask  uint64 `json:"mask,omitempty"`
}

type procHandler struct{ affinity bool }

func (h procHandler) Validate(e *journal.Entry) error {
	var s procState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	if s.PID <= 4 || s.Name == "" {
		return fmt.Errorf("invalid process target")
	}
	if !h.affinity {
		if _, ok := priorityNames[s.Class]; !ok || s.Class == 0x100 {
			return fmt.Errorf("invalid priority class 0x%X", s.Class)
		}
	} else if s.Mask == 0 {
		return fmt.Errorf("invalid affinity mask")
	}
	return nil
}

func (h procHandler) Revert(_ context.Context, _ journal.Env, e *journal.Entry) error {
	var s procState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	ps, err := processLister()
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.PID == s.PID && strings.EqualFold(p.Name, s.Name) {
			if h.affinity {
				return control.SetAffinity(s.PID, s.Mask)
			}
			return control.SetPriority(s.PID, s.Class)
		}
	}
	return nil // process ended: live setting is gone, nothing to revert
}

func runProcesses(c *cli.Ctx, args []string) error {
	fs := c.Flags("system processes", "CPU % (two GetProcessTimes samples), working set, I/O bytes/s, GPU % (PDH, English counter names), priority, affinity.\n"+
		"Change cs2.exe priority:  cs2opt system processes --priority cs2.exe --level high --apply\n"+
		"Processes are opened with PROCESS_QUERY_LIMITED_INFORMATION only (never memory access).")
	watch := fs.Bool("watch", false, "refresh every --interval until Ctrl+C")
	top := fs.Int("top", 15, "show the top N processes by CPU")
	name := fs.String("name", "", "only processes with this image name")
	interval := fs.Duration("interval", time.Second, "sample interval")
	prio := fs.String("priority", "", "process name to change priority of (live)")
	level := fs.String("level", "", "belownormal | normal | abovenormal | high (never realtime)")
	persist := fs.Bool("persist", false, "EXPERIMENTAL: persist cs2.exe priority via IFEO PerfOptions\\CpuPriorityClass")
	aff := fs.String("affinity", "", "process name to change CPU affinity of (live only; NOT recommended)")
	mask := fs.String("mask", "", "affinity mask in hex, e.g. 0xFF")
	if err := cli.Parse(fs, args, true); err != nil {
		return err
	}
	if *level == "" && fs.NArg() > 0 {
		*level = fs.Arg(0)
	}
	if *prio != "" {
		return setPriority(c, *prio, *level, *persist)
	}
	if *aff != "" {
		return setAffinity(c, *aff, *mask)
	}
	if *interval < 200*time.Millisecond {
		*interval = 200 * time.Millisecond
	}
	for {
		rep, err := sample(c, *interval)
		if err != nil {
			return err
		}
		var rows []ProcRow
		for _, r := range rep.Rows {
			if *name != "" && !strings.EqualFold(r.Name, *name) {
				continue
			}
			rows = append(rows, r)
		}
		if *top > 0 && len(rows) > *top {
			rows = rows[:*top]
		}
		rep.Rows = rows
		if err := c.Emit(rep, func() { renderProcs(c, rep) }); err != nil {
			return err
		}
		if !*watch || c.Opts.JSON || c.Err() != nil {
			return nil
		}
	}
}

func renderProcs(c *cli.Ctx, rep ProcReport) {
	u := c.UI
	u.Header("Processes (" + rep.Interval + " sample)")
	var rows [][]string
	for _, r := range rep.Rows {
		gpu := "n/a"
		if r.GPU >= 0 {
			gpu = fmt.Sprintf("%.1f", r.GPU)
		}
		name := r.Name
		if r.CS2 {
			name = u.Green(name + " ◄ CS2")
		}
		ws := "n/a"
		if r.Access {
			ws = fmt.Sprintf("%.0f MiB", float64(r.WorkingSet)/(1<<20))
		}
		rows = append(rows, []string{fmt.Sprint(r.PID), name, fmt.Sprintf("%.1f", r.CPU), gpu, ws,
			fmt.Sprintf("%.0f KiB/s", r.IORate/1024), r.Priority})
	}
	u.Table([]string{"PID", "NAME", "CPU%", "GPU%", "RAM (WS)", "I/O", "PRIORITY"}, rows)
	if rep.GPUNote != "" {
		u.Info("%s", rep.GPUNote)
	}
	u.Info("CPU%% is of all logical CPUs; I/O includes disk, network and device I/O. Per-process network bytes are not available without ETW.")
}

func findProcs(name string) ([]core.Proc, error) {
	ps, err := processLister()
	if err != nil {
		return nil, err
	}
	var out []core.Proc
	for _, p := range ps {
		if strings.EqualFold(p.Name, name) {
			out = append(out, p)
		}
	}
	return out, nil
}

func setPriority(c *cli.Ctx, name, level string, persist bool) error {
	class, ok := PriorityClass(level)
	if !ok {
		return fmt.Errorf("%w: --level must be belownormal, normal, abovenormal or high (realtime is never allowed)", cli.ErrUsage)
	}
	if persist {
		return persistPriority(c, name, level, class)
	}
	ps, err := findProcs(name)
	if err != nil {
		return err
	}
	if len(ps) == 0 {
		return fmt.Errorf("no running process named %s (start it first, or use --persist for cs2.exe)", name)
	}
	snap, _ := sampler.Snapshot()
	cur := map[uint32]uint32{}
	for _, r := range snap {
		cur[r.PID] = r.Priority
	}
	plan := cli.Plan{Title: "Process priority (live; resets when the process exits)",
		Warning: "High priority can starve audio, Discord and mouse software threads; Windows already boosts the foreground window. One 2026 test measured +0.2% average FPS in CS2, which is noise. Measure before/after."}
	for _, p := range ps {
		if cur[p.PID] == class {
			continue
		}
		plan.Changes = append(plan.Changes, cli.Change{Target: fmt.Sprintf("%s (pid %d)", p.Name, p.PID), From: priorityNames[cur[p.PID]], To: priorityNames[class]})
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for _, p := range ps {
		p := p
		old := cur[p.PID]
		if old == class {
			continue
		}
		if old == 0 {
			old = 0x20
		}
		if err := ss.Do(c, kindPriority, fmt.Sprintf("priority %s pid %d", p.Name, p.PID), procState{PID: p.PID, Name: p.Name, Class: old},
			procState{PID: p.PID, Name: p.Name, Class: class}, func() error { return control.SetPriority(p.PID, class) }); err != nil {
			return err
		}
	}
	return nil
}

func persistPriority(c *cli.Ctx, name, level string, class uint32) error {
	if !strings.EqualFold(name, "cs2.exe") {
		return fmt.Errorf("%w: --persist is only offered for cs2.exe", cli.ErrUsage)
	}
	var v core.RegValue
	switch class {
	case 0x80:
		v = core.Dword(3)
	case 0x8000:
		v = core.Dword(6)
	case 0x4000:
		v = core.Dword(5)
	case 0x20:
		v = core.Absent() // normal = Windows default: remove the override
	}
	cur, err := c.Reg.Get("HKLM", ifeoCS2, "CpuPriorityClass")
	if err != nil {
		return err
	}
	plan := cli.Plan{Title: "EXPERIMENTAL: persist cs2.exe priority (IFEO PerfOptions)",
		Warning: "Undocumented OS feature; no official Valve/FACEIT statement either way (anti-cheat compatibility UNVERIFIED). " +
			"Only PerfOptions\\CpuPriorityClass is written — never Debugger/GlobalFlag. Expected benefit is small; measure."}
	if !cur.Equal(v) {
		plan.Changes = []cli.Change{{Target: `HKLM\` + ifeoCS2 + `\CpuPriorityClass`, From: cur.String(), To: v.String(), Note: level + " at every cs2.exe start"}}
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	_, err = journal.SetRegistry(c, ss, c.Reg, "HKLM", ifeoCS2, "CpuPriorityClass", v)
	return err
}

func setAffinity(c *cli.Ctx, name, maskStr string) error {
	m, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(maskStr), "0x"), 16, 64)
	if err != nil || m == 0 {
		return fmt.Errorf("%w: --mask must be a non-zero hex mask, e.g. 0xFF", cli.ErrUsage)
	}
	ps, err := findProcs(name)
	if err != nil {
		return err
	}
	if len(ps) == 0 {
		return fmt.Errorf("no running process named %s", name)
	}
	snap, _ := sampler.Snapshot()
	cur := map[uint32]uint64{}
	for _, r := range snap {
		cur[r.PID] = r.Affinity
	}
	plan := cli.Plan{Title: "Process CPU affinity (live only)",
		Warning: "NOT recommended: restricting CPUs usually hurts frame times; on dual-CCD Ryzen X3D the AMD driver + Game Bar handle placement. Resets when the process exits."}
	for _, p := range ps {
		plan.Changes = append(plan.Changes, cli.Change{Target: fmt.Sprintf("%s (pid %d)", p.Name, p.PID), From: fmt.Sprintf("0x%X", cur[p.PID]), To: fmt.Sprintf("0x%X", m)})
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for _, p := range ps {
		p := p
		if cur[p.PID] == 0 {
			return fmt.Errorf("cannot read the current affinity of pid %d — not changing it", p.PID)
		}
		if err := ss.Do(c, kindAffinity, fmt.Sprintf("affinity %s pid %d", p.Name, p.PID), procState{PID: p.PID, Name: p.Name, Mask: cur[p.PID]},
			procState{PID: p.PID, Name: p.Name, Mask: m}, func() error { return control.SetAffinity(p.PID, m) }); err != nil {
			return err
		}
	}
	return nil
}
