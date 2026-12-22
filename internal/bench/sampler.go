package bench

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/gpu"
	"github.com/Zazzop/cs2opt/internal/hw"
)

// English PDH counter paths (work on any display language).
const (
	ctrCPUUtil  = `\Processor Information(_Total)\% Processor Utility`
	ctrCPUPerf  = `\Processor Information(_Total)\% Processor Performance`
	ctrCPUFreq  = `\Processor Information(_Total)\Processor Frequency`
	ctrMemAvail = `\Memory\Available MBytes`
)

// TelemetryPoint is one system sample taken during a capture.
type TelemetryPoint struct {
	Time       time.Time `json:"time"`
	CPUUtil    float64   `json:"cpuUtilPct"`
	CPUPerfPct float64   `json:"cpuPerfPct"`
	CPUBaseMHz float64   `json:"cpuFreqMhz"`
	CPUEffMHz  float64   `json:"cpuEffectiveMhz"` // Frequency × %Performance / 100 (derived)
	MemAvailMB float64   `json:"memAvailMb"`
	GPUUtil    float64   `json:"gpuUtilPct"`
	GPUTempC   float64   `json:"gpuTempC"`
	GPUClock   float64   `json:"gpuClockMhz"`
	GPUPowerW  float64   `json:"gpuPowerW"`
	VRAMUsed   float64   `json:"vramUsedMib"`
	GPULimits  string    `json:"gpuLimiters,omitempty"`
}

// TelemetrySummary aggregates the points.
type TelemetrySummary struct {
	Points       int     `json:"points"`
	CPUUtilAvg   float64 `json:"cpuUtilAvgPct"`
	CPUEffMHzAvg float64 `json:"cpuEffectiveMhzAvg"`
	MemAvailMin  float64 `json:"memAvailMinMb"`
	GPUUtilAvg   float64 `json:"gpuUtilAvgPct"`
	GPUTempMax   float64 `json:"gpuTempMaxC"`
	GPUClockAvg  float64 `json:"gpuClockAvgMhz"`
	CPUTemp      string  `json:"cpuTemp"`
	Sources      string  `json:"sources"`
}

// sampler collects telemetry until stopped. CPU/RAM come from in-process
// PDH queries (no process spawn); the GPU is sampled by ONE long-running
// "nvidia-smi -lms" process for the whole capture, so the measurement does
// not inject a process start + NVML init into the frames being measured.
type sampler struct {
	mu        sync.Mutex
	points    []TelemetryPoint
	stop      chan struct{}
	done      chan struct{}
	gpuDone   chan struct{}
	gpuCancel context.CancelFunc
	gpuOut    []byte
	gpuUsed   []string
	notes     []string
}

func startSampler(c *cli.Ctx, every time.Duration) *sampler {
	s := &sampler{stop: make(chan struct{}), done: make(chan struct{}), gpuDone: make(chan struct{})}
	q, err := hw.OpenCounters([]string{ctrCPUUtil, ctrCPUPerf, ctrCPUFreq, ctrMemAvail})
	if err != nil {
		s.notes = append(s.notes, "CPU/RAM counters unavailable: "+err.Error())
	}
	if smi, gerr := gpu.NewSMI(c); gerr != nil {
		s.notes = append(s.notes, "GPU telemetry: "+gerr.Error())
		close(s.gpuDone)
	} else {
		args, used := smi.StreamArgs(every)
		s.gpuUsed = used
		ctx, cancel := context.WithCancel(core.WithTimeout(c, 0)) // runs as long as the capture
		s.gpuCancel = cancel
		go func() {
			defer close(s.gpuDone)
			out, _ := c.Run.Run(ctx, gpu.SMIExe, args...) // killed by cancel; buffered stdout is kept
			s.mu.Lock()
			s.gpuOut = out
			s.mu.Unlock()
		}()
	}
	go func() {
		defer close(s.done)
		if q != nil {
			defer q.Close()
		}
		if q == nil {
			return
		}
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			p := nanPoint(time.Now())
			if v, err := q.Sample(); err == nil {
				p.CPUUtil, p.CPUPerfPct, p.CPUBaseMHz, p.MemAvailMB = get(v, ctrCPUUtil), get(v, ctrCPUPerf), get(v, ctrCPUFreq), get(v, ctrMemAvail)
				if !math.IsNaN(p.CPUBaseMHz) && !math.IsNaN(p.CPUPerfPct) {
					p.CPUEffMHz = p.CPUBaseMHz * p.CPUPerfPct / 100
				}
				s.mu.Lock()
				s.points = append(s.points, p)
				s.mu.Unlock()
			}
			select {
			case <-s.stop:
				return
			case <-c.Done():
				return
			case <-t.C:
			}
		}
	}()
	return s
}

func nanPoint(t time.Time) TelemetryPoint {
	n := math.NaN()
	return TelemetryPoint{Time: t, CPUUtil: n, CPUPerfPct: n, CPUBaseMHz: n, CPUEffMHz: n, MemAvailMB: n,
		GPUUtil: n, GPUTempC: n, GPUClock: n, GPUPowerW: n, VRAMUsed: n}
}

func get(m map[string]float64, k string) float64 {
	if v, ok := m[k]; ok {
		return v
	}
	return math.NaN()
}

func (s *sampler) Stop() []TelemetryPoint {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	<-s.done
	if s.gpuCancel != nil {
		s.gpuCancel()
	}
	<-s.gpuDone
	s.mu.Lock()
	defer s.mu.Unlock()
	pts := append([]TelemetryPoint(nil), s.points...)
	for _, g := range gpu.ParseSamplesLenient(string(s.gpuOut), s.gpuUsed) {
		if g.Index != 0 {
			continue // primary GPU only
		}
		p := nanPoint(g.Time)
		p.GPUUtil, p.GPUTempC, p.GPUClock, p.GPUPowerW, p.VRAMUsed = g.Util, g.TempC, g.ClockMHz, g.PowerW, g.MemUsedMiB
		p.GPULimits = strings.Join(g.ActiveReasons(), "|")
		pts = append(pts, p)
	}
	sort.SliceStable(pts, func(i, j int) bool { return pts[i].Time.Before(pts[j].Time) })
	return pts
}

// SummarizeTelemetry aggregates points (NaN skipped).
func SummarizeTelemetry(ps []TelemetryPoint) TelemetrySummary {
	avg := func(get func(TelemetryPoint) float64) float64 {
		n, t := 0, 0.0
		for _, p := range ps {
			if v := get(p); !math.IsNaN(v) {
				n++
				t += v
			}
		}
		if n == 0 {
			return math.NaN()
		}
		return t / float64(n)
	}
	ext := func(get func(TelemetryPoint) float64, maxv bool) float64 {
		r := math.NaN()
		for _, p := range ps {
			v := get(p)
			if math.IsNaN(v) {
				continue
			}
			if math.IsNaN(r) || (maxv && v > r) || (!maxv && v < r) {
				r = v
			}
		}
		return r
	}
	return TelemetrySummary{
		Points:       len(ps),
		CPUUtilAvg:   avg(func(p TelemetryPoint) float64 { return p.CPUUtil }),
		CPUEffMHzAvg: avg(func(p TelemetryPoint) float64 { return p.CPUEffMHz }),
		MemAvailMin:  ext(func(p TelemetryPoint) float64 { return p.MemAvailMB }, false),
		GPUUtilAvg:   avg(func(p TelemetryPoint) float64 { return p.GPUUtil }),
		GPUTempMax:   ext(func(p TelemetryPoint) float64 { return p.GPUTempC }, true),
		GPUClockAvg:  avg(func(p TelemetryPoint) float64 { return p.GPUClock }),
		CPUTemp:      "unavailable — real CPU die temperature needs a kernel driver, which cs2opt deliberately does not ship",
		Sources:      "PDH (CPU utility/performance/frequency, memory) + nvidia-smi (GPU)",
	}
}

func telemetryCSV(ps []TelemetryPoint) ([]string, [][]string) {
	f := func(v float64) string {
		if math.IsNaN(v) {
			return ""
		}
		return strconv.FormatFloat(v, 'f', 2, 64)
	}
	h := []string{"time", "cpu_util_pct", "cpu_perf_pct", "cpu_freq_mhz", "cpu_effective_mhz", "mem_avail_mb", "gpu_util_pct", "gpu_temp_c", "gpu_clock_mhz", "gpu_power_w", "vram_used_mib", "gpu_limiters"}
	var rows [][]string
	for _, p := range ps {
		rows = append(rows, []string{p.Time.Format(time.RFC3339Nano), f(p.CPUUtil), f(p.CPUPerfPct), f(p.CPUBaseMHz), f(p.CPUEffMHz),
			f(p.MemAvailMB), f(p.GPUUtil), f(p.GPUTempC), f(p.GPUClock), f(p.GPUPowerW), f(p.VRAMUsed), p.GPULimits})
	}
	return h, rows
}
