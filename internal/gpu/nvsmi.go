package gpu

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// SMIExe is the NVIDIA System Management Interface installed with the
// driver (C:\Windows\System32\nvidia-smi.exe).
const SMIExe = "nvidia-smi.exe"

// ErrNoNVSMI means nvidia-smi is not installed (no NVIDIA driver).
var ErrNoNVSMI = errors.New("nvidia-smi not found — no NVIDIA driver installed (AMD/Intel GPUs have no documented CLI telemetry)")

// logical field -> candidate nvidia-smi names (newest first). nvidia-smi
// rejects the WHOLE query if one field is unknown, so fields are probed via
// --help-query-gpu and the first supported candidate is used.
var fieldCandidates = map[string][]string{
	"timestamp":         {"timestamp"},
	"index":             {"index"},
	"bus":               {"pci.bus_id"},
	"name":              {"name"},
	"driver":            {"kmd_version", "driver_version"},
	"pstate":            {"pstate"},
	"util":              {"utilization.gpu"},
	"memutil":           {"utilization.memory"},
	"temp":              {"temperature.gpu"},
	"clock":             {"clocks.gr"},
	"clocksm":           {"clocks.sm"},
	"clockmem":          {"clocks.mem"},
	"maxclock":          {"clocks.max.gr"},
	"maxmem":            {"clocks.max.mem"},
	"power":             {"power.draw"},
	"powerinst":         {"power.draw.instant"},
	"limit":             {"enforced.power.limit"},
	"deflimit":          {"power.default_limit"},
	"minlimit":          {"power.min_limit"},
	"maxlimit":          {"power.max_limit"},
	"memused":           {"memory.used"},
	"memtotal":          {"memory.total"},
	"fan":               {"fan.speed"},
	"reasons":           {"clocks_event_reasons.active", "clocks_throttle_reasons.active"},
	"r.idle":            {"clocks_event_reasons.gpu_idle", "clocks_throttle_reasons.gpu_idle"},
	"r.swpower":         {"clocks_event_reasons.sw_power_cap", "clocks_throttle_reasons.sw_power_cap"},
	"r.hwslow":          {"clocks_event_reasons.hw_slowdown", "clocks_throttle_reasons.hw_slowdown"},
	"r.hwthermal":       {"clocks_event_reasons.hw_thermal_slowdown", "clocks_throttle_reasons.hw_thermal_slowdown"},
	"r.swthermal":       {"clocks_event_reasons.sw_thermal_slowdown", "clocks_throttle_reasons.sw_thermal_slowdown"},
	"r.powerbrake":      {"clocks_event_reasons.hw_power_brake_slowdown", "clocks_throttle_reasons.hw_power_brake_slowdown"},
	"r.applications":    {"clocks_event_reasons.applications_clocks_setting", "clocks_throttle_reasons.applications_clocks_setting"},
	"r.boardlimit":      {"clocks_event_reasons.board_limit"},
	"r.reliability":     {"clocks_event_reasons.reliability"},
	"r.syncboost":       {"clocks_event_reasons.sync_boost", "clocks_throttle_reasons.sync_boost"},
	"r.displayclocks":   {"clocks_event_reasons.display_clock_setting", "clocks_throttle_reasons.display_clock_setting"},
	"supportedreasons":  {"clocks_event_reasons.supported", "clocks_throttle_reasons.supported"},
	"power.management":  {"power.management"},
	"temperature.limit": {"temperature.gpu.tlimit"},
}

// sampleOrder is the fixed list of logical fields every sample requests.
var sampleOrder = []string{"timestamp", "index", "bus", "name", "driver", "pstate", "util", "memutil", "temp",
	"clock", "clocksm", "clockmem", "maxclock", "maxmem", "power", "powerinst", "limit", "deflimit", "minlimit",
	"maxlimit", "memused", "memtotal", "fan", "reasons", "r.idle", "r.swpower", "r.hwslow", "r.hwthermal",
	"r.swthermal", "r.powerbrake", "r.applications", "r.boardlimit", "r.reliability"}

// ReasonNames are the human names for the boolean event-reason fields.
var ReasonNames = map[string]string{
	"r.idle": "gpu_idle", "r.swpower": "sw_power_cap", "r.hwslow": "hw_slowdown", "r.hwthermal": "hw_thermal_slowdown",
	"r.swthermal": "sw_thermal_slowdown", "r.powerbrake": "hw_power_brake_slowdown", "r.applications": "applications_clocks",
	"r.boardlimit": "board_limit", "r.reliability": "reliability",
}

// Sample is one nvidia-smi reading for one GPU. NaN = not available.
type Sample struct {
	Time        time.Time       `json:"time"`
	Index       int             `json:"index"`
	Bus         string          `json:"bus"`
	Name        string          `json:"name"`
	Driver      string          `json:"driver"`
	PState      string          `json:"pstate"`
	Util        float64         `json:"utilPct"`
	MemUtil     float64         `json:"memUtilPct"`
	TempC       float64         `json:"tempC"`
	ClockMHz    float64         `json:"clockMhz"`
	SMClockMHz  float64         `json:"smClockMhz"`
	MemClockMHz float64         `json:"memClockMhz"`
	MaxClockMHz float64         `json:"maxClockMhz"`
	MaxMemMHz   float64         `json:"maxMemClockMhz"`
	PowerW      float64         `json:"powerW"`
	PowerInstW  float64         `json:"powerInstantW"`
	LimitW      float64         `json:"enforcedLimitW"`
	DefLimitW   float64         `json:"defaultLimitW"`
	MinLimitW   float64         `json:"minLimitW"`
	MaxLimitW   float64         `json:"maxLimitW"`
	MemUsedMiB  float64         `json:"memUsedMib"`
	MemTotalMiB float64         `json:"memTotalMib"`
	FanPct      float64         `json:"fanPct"`
	ReasonsMask string          `json:"reasonsMask,omitempty"`
	Reasons     map[string]bool `json:"reasons,omitempty"` // name -> active
}

// ActiveReasons lists active event reasons except gpu_idle, sorted.
func (s Sample) ActiveReasons() []string {
	var out []string
	for k, v := range s.Reasons {
		if v && k != "gpu_idle" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// SMI wraps nvidia-smi with field probing.
type SMI struct {
	c         *cli.Ctx
	supported map[string]bool
	resolved  map[string]string // logical -> nvidia-smi name
}

var (
	probeMu    sync.Mutex
	probeCache map[string]bool
)

// ResetProbe clears the cached --help-query-gpu result (tests).
func ResetProbe() {
	probeMu.Lock()
	probeCache = nil
	probeMu.Unlock()
}

var helpFieldRe = regexp.MustCompile(`"([a-z0-9_.]+)"`)

// ParseHelpQuery extracts supported field names from --help-query-gpu.
func ParseHelpQuery(out string) map[string]bool {
	m := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, `"`) {
			continue
		}
		for _, sm := range helpFieldRe.FindAllStringSubmatch(line, -1) {
			m[sm[1]] = true
		}
	}
	return m
}

// NewSMI probes nvidia-smi (once per process).
func NewSMI(c *cli.Ctx) (*SMI, error) {
	probeMu.Lock()
	defer probeMu.Unlock()
	if probeCache == nil {
		out, err := c.Run.Run(c, SMIExe, "--help-query-gpu")
		if err != nil {
			if errors.Is(err, core.ErrNotFound) {
				return nil, ErrNoNVSMI
			}
			return nil, fmt.Errorf("nvidia-smi --help-query-gpu: %w", err)
		}
		probeCache = ParseHelpQuery(string(out))
		if len(probeCache) == 0 {
			return nil, errors.New("nvidia-smi returned no queryable fields (unexpected output)")
		}
	}
	s := &SMI{c: c, supported: probeCache, resolved: map[string]string{}}
	for logical, cands := range fieldCandidates {
		for _, cand := range cands {
			if probeCache[cand] {
				s.resolved[logical] = cand
				break
			}
		}
	}
	return s, nil
}

// Has reports whether a logical field is supported by this driver.
func (s *SMI) Has(logical string) bool { _, ok := s.resolved[logical]; return ok }

// QueryArgs builds the --query-gpu argument for logical fields and returns
// the logical fields actually requested (in order).
func (s *SMI) QueryArgs(logical []string) (string, []string) {
	var names, used []string
	for _, l := range logical {
		if n, ok := s.resolved[l]; ok {
			names = append(names, n)
			used = append(used, l)
		}
	}
	return "--query-gpu=" + strings.Join(names, ","), used
}

// Samples returns one reading per GPU.
func (s *SMI) Samples() ([]Sample, error) {
	arg, used := s.QueryArgs(sampleOrder)
	out, err := s.c.Run.Run(s.c, SMIExe, arg, "--format=csv,noheader,nounits")
	if err != nil {
		return nil, fmt.Errorf("nvidia-smi query: %w", err)
	}
	return ParseSamples(string(out), used, time.Now())
}

// ParseSamples parses --format=csv,noheader,nounits output for the given
// logical field order.
func ParseSamples(out string, used []string, now time.Time) ([]Sample, error) {
	var res []Sample
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "is not a valid field") || strings.HasPrefix(line, "NVIDIA-SMI has failed") {
			return nil, errors.New("nvidia-smi: " + line)
		}
		cols := strings.Split(line, ",")
		if len(cols) != len(used) {
			return nil, fmt.Errorf("nvidia-smi: expected %d columns, got %d in %q", len(used), len(cols), line)
		}
		sm := Sample{Time: now, Reasons: map[string]bool{}}
		for i, l := range used {
			v := strings.TrimSpace(cols[i])
			f := num(v)
			switch l {
			case "timestamp":
				if t, err := time.ParseInLocation("2006/01/02 15:04:05.000", v, time.Local); err == nil {
					sm.Time = t
				}
			case "index":
				sm.Index = int(f)
			case "bus":
				sm.Bus = v
			case "name":
				sm.Name = v
			case "driver":
				sm.Driver = v
			case "pstate":
				sm.PState = v
			case "util":
				sm.Util = f
			case "memutil":
				sm.MemUtil = f
			case "temp":
				sm.TempC = f
			case "clock":
				sm.ClockMHz = f
			case "clocksm":
				sm.SMClockMHz = f
			case "clockmem":
				sm.MemClockMHz = f
			case "maxclock":
				sm.MaxClockMHz = f
			case "maxmem":
				sm.MaxMemMHz = f
			case "power":
				sm.PowerW = f
			case "powerinst":
				sm.PowerInstW = f
			case "limit":
				sm.LimitW = f
			case "deflimit":
				sm.DefLimitW = f
			case "minlimit":
				sm.MinLimitW = f
			case "maxlimit":
				sm.MaxLimitW = f
			case "memused":
				sm.MemUsedMiB = f
			case "memtotal":
				sm.MemTotalMiB = f
			case "fan":
				sm.FanPct = f
			case "reasons":
				sm.ReasonsMask = v
			default:
				if name, ok := ReasonNames[l]; ok {
					if strings.EqualFold(v, "Active") {
						sm.Reasons[name] = true
					} else if strings.EqualFold(v, "Not Active") {
						sm.Reasons[name] = false
					}
				}
			}
		}
		res = append(res, sm)
	}
	if len(res) == 0 {
		return nil, errors.New("nvidia-smi returned no GPU rows")
	}
	return res, nil
}

// num parses a numeric nvidia-smi value; "[N/A]", "[Not Supported]" -> NaN.
func num(v string) float64 {
	v = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(v), "W"), "MHz"))
	v = strings.TrimSuffix(strings.TrimSuffix(v, " %"), "%")
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

// SupportedGraphicsClocks returns sorted unique graphics clocks (MHz).
func (s *SMI) SupportedGraphicsClocks(bus string) ([]int, error) {
	args := []string{"--query-supported-clocks=gr", "--format=csv,noheader,nounits"}
	if bus != "" {
		args = append([]string{"-i", bus}, args...)
	}
	out, err := s.c.Run.Run(s.c, SMIExe, args...)
	if err != nil {
		return nil, err
	}
	return ParseClockList(string(out)), nil
}

// ParseClockList parses one-number-per-line output.
func ParseClockList(out string) []int {
	seen := map[int]bool{}
	var res []int
	for _, l := range strings.Split(out, "\n") {
		n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(l), "MHz")))
		if err == nil && n > 0 && !seen[n] {
			seen[n] = true
			res = append(res, n)
		}
	}
	sort.Ints(res)
	return res
}

// fmtF renders a float or "n/a".
func fmtF(f float64, prec int, unit string) string {
	if math.IsNaN(f) {
		return "n/a"
	}
	return strconv.FormatFloat(f, 'f', prec, 64) + unit
}

// ParseSamplesLenient parses a streamed (-lms) capture, skipping rows that
// do not parse (e.g. the line truncated when the process is stopped).
func ParseSamplesLenient(out string, used []string) []Sample {
	var res []Sample
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if ss, err := ParseSamples(line, used, time.Now()); err == nil {
			res = append(res, ss...)
		}
	}
	return res
}

// StreamArgs returns the arguments for one long-running nvidia-smi process
// sampling every interval (one NVML init instead of one per sample).
func (s *SMI) StreamArgs(interval time.Duration) ([]string, []string) {
	arg, used := s.QueryArgs(sampleOrder)
	ms := max(int(interval/time.Millisecond), 100)
	return []string{arg, "--format=csv,noheader,nounits", "-lms", strconv.Itoa(ms)}, used
}
