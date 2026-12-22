package bench

import (
	"math"
	"sort"
)

// Frame is one presented frame from a PresentMon capture.
type Frame struct {
	FrameTimeMs   float64 // MsBetweenPresents (or FrameTime / msBetweenPresents)
	CPUBusyMs     float64 // NaN if absent
	GPUBusyMs     float64 // NaN if absent
	DisplayMs     float64 // MsBetweenDisplayChange, NaN if absent
	ClickToPhoton float64 // NaN if absent/NA
	InputMs       float64 // earliest key or mouse input of the frame to its display; NaN if absent/NA
	PresentMode   string
}

// Metrics are the frame statistics. Definitions follow CapFrameX
// (FrametimeStatisticProvider.cs): average = N*1000/Σft, P1/P0.1 are the
// R-8 quantiles of per-frame FPS, "x% low average" is 1000 / mean of the
// frametimes at or above the (1-x) R-8 quantile, "x% low integral" is the
// time-weighted variant.
type Metrics struct {
	Frames        int     `json:"frames"`
	DurationS     float64 `json:"durationS"`
	AvgFPS        float64 `json:"avgFps"`
	MinFPS        float64 `json:"minFps"`
	MaxFPS        float64 `json:"maxFps"`
	MedianFPS     float64 `json:"medianFps"`
	P1FPS         float64 `json:"p1Fps"`
	P01FPS        float64 `json:"p01Fps"`
	Low1AvgFPS    float64 `json:"low1AvgFps"`
	Low01AvgFPS   float64 `json:"low01AvgFps"`
	Low1IntFPS    float64 `json:"low1IntegralFps"`
	FrameTimeAvg  float64 `json:"frameTimeAvgMs"`
	FrameTimeStd  float64 `json:"frameTimeStdMs"`
	FrameTimeVar  float64 `json:"frameTimeVarMs2"`
	FrameTimeMed  float64 `json:"frameTimeMedianMs"`
	FrameTimeP99  float64 `json:"frameTimeP99Ms"`
	Spikes        int     `json:"spikes"`
	SpikeRule     string  `json:"spikeRule"`
	SpikesPerMin  float64 `json:"spikesPerMin"`
	GPUBoundPct   float64 `json:"gpuBoundPct"`
	CPUBoundPct   float64 `json:"cpuBoundPct"`
	MixedPct      float64 `json:"mixedPct"`
	BoundKnown    bool    `json:"boundKnown"`
	Bottleneck    string  `json:"bottleneck"`
	Capped        bool    `json:"capped"`
	CapFPS        float64 `json:"capFps,omitempty"`
	CapNote       string  `json:"capNote,omitempty"`
	PresentModes  []Share `json:"presentModes"`
	ClickToPhoton float64 `json:"clickToPhotonAvgMs,omitempty"`
	ClickSamples  int     `json:"clickSamples,omitempty"`
	// InputLatency is the median of MsAllInputToPhotonLatency over the frames
	// that had input. It starts when Windows sees the input and ends when the
	// frame is handed to the display: no mouse, USB or monitor delay.
	InputLatency float64 `json:"inputLatencyMedianMs,omitempty"`
	InputSamples int     `json:"inputSamples,omitempty"`
	// Halves holds Avg/P1 of the first and second half of the capture: a hint
	// that the scene or the clocks drifted inside one run. It says nothing
	// about how much separate runs differ.
	Halves [2]HalfMetrics `json:"halves"`
}

// HalfMetrics is Avg/P1 of one half of a capture.
type HalfMetrics struct {
	AvgFPS float64 `json:"avgFps"`
	P1FPS  float64 `json:"p1Fps"`
}

// Share is a categorical distribution entry.
type Share struct {
	Name string  `json:"name"`
	Pct  float64 `json:"pct"`
}

// QuantileR8 is the R-8 sample quantile (Hyndman & Fan; MathNet.Numerics'
// default, used by CapFrameX) of data sorted ascending.
//
//	h = (N + 1/3)·p + 1/3 ; x[⌊h⌋] + (h-⌊h⌋)(x[⌊h⌋+1]-x[⌊h⌋]) (1-indexed)
func QuantileR8(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return math.NaN()
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[n-1]
	}
	h := (float64(n)+1.0/3.0)*p + 1.0/3.0
	if h <= 1 {
		return sorted[0]
	}
	if h >= float64(n) {
		return sorted[n-1]
	}
	lo := math.Floor(h)
	i := int(lo) - 1 // 0-indexed x[⌊h⌋]
	return sorted[i] + (h-lo)*(sorted[i+1]-sorted[i])
}

// AvgFPS is frames / time.
func AvgFPS(ft []float64) float64 {
	s := sum(ft)
	if s <= 0 {
		return math.NaN()
	}
	return float64(len(ft)) * 1000 / s
}

// PercentileFPS returns the R-8 quantile p of per-frame FPS (P1: p=0.01).
func PercentileFPS(ft []float64, p float64) float64 {
	fps := make([]float64, 0, len(ft))
	for _, f := range ft {
		if f > 0 {
			fps = append(fps, 1000/f)
		}
	}
	sort.Float64s(fps)
	return QuantileR8(fps, p)
}

// LowAverageFPS is CapFrameX "x% low average": 1000 / mean of frametimes
// at or above the (1-x) R-8 quantile of frametimes. x is 0.01 for 1%.
func LowAverageFPS(ft []float64, x float64) float64 {
	s := append([]float64(nil), ft...)
	sort.Float64s(s)
	q := QuantileR8(s, 1-x)
	var tot float64
	n := 0
	for _, f := range s {
		if f >= q {
			tot += f
			n++
		}
	}
	if n == 0 || tot <= 0 {
		return math.NaN()
	}
	return 1000 / (tot / float64(n))
}

// LowIntegralFPS is CapFrameX "x% low integral": sort frametimes descending,
// accumulate until x of the total time is reached; 1000 / that frametime.
func LowIntegralFPS(ft []float64, x float64) float64 {
	if len(ft) == 0 {
		return math.NaN()
	}
	s := append([]float64(nil), ft...)
	sort.Sort(sort.Reverse(sort.Float64Slice(s)))
	limit := sum(s) * x
	acc := 0.0
	for _, f := range s {
		acc += f
		if acc >= limit {
			return 1000 / f
		}
	}
	return 1000 / s[len(s)-1]
}

func sum(v []float64) float64 {
	t := 0.0
	for _, x := range v {
		t += x
	}
	return t
}

func meanStd(v []float64) (float64, float64) {
	if len(v) == 0 {
		return math.NaN(), math.NaN()
	}
	m := sum(v) / float64(len(v))
	ss := 0.0
	for _, x := range v {
		ss += (x - m) * (x - m)
	}
	return m, math.Sqrt(ss / float64(len(v)))
}

// Options tune derived metrics.
type Options struct {
	SpikeMs float64 // absolute spike threshold (default 8 ms)
}

// Compute derives all metrics from frames.
func Compute(frames []Frame, o Options) Metrics {
	if o.SpikeMs <= 0 {
		o.SpikeMs = 8
	}
	var ft []float64
	for _, f := range frames {
		if f.FrameTimeMs > 0 && !math.IsNaN(f.FrameTimeMs) {
			ft = append(ft, f.FrameTimeMs)
		}
	}
	m := Metrics{Frames: len(ft)}
	if len(ft) == 0 {
		return m
	}
	sorted := append([]float64(nil), ft...)
	sort.Float64s(sorted)
	m.DurationS = sum(ft) / 1000
	m.AvgFPS = AvgFPS(ft)
	m.MinFPS = 1000 / sorted[len(sorted)-1]
	m.MaxFPS = 1000 / sorted[0]
	m.FrameTimeMed = QuantileR8(sorted, 0.5)
	m.MedianFPS = 1000 / m.FrameTimeMed
	m.FrameTimeP99 = QuantileR8(sorted, 0.99)
	m.P1FPS = PercentileFPS(ft, 0.01)
	m.P01FPS = PercentileFPS(ft, 0.001)
	m.Low1AvgFPS = LowAverageFPS(ft, 0.01)
	m.Low01AvgFPS = LowAverageFPS(ft, 0.001)
	m.Low1IntFPS = LowIntegralFPS(ft, 0.01)
	m.FrameTimeAvg, m.FrameTimeStd = meanStd(ft)
	m.FrameTimeVar = m.FrameTimeStd * m.FrameTimeStd
	thr := math.Max(2*m.FrameTimeMed, o.SpikeMs)
	m.SpikeRule = "frametime > 2× median and > " + trimF(o.SpikeMs) + " ms"
	for _, f := range ft {
		if f > thr {
			m.Spikes++
		}
	}
	if m.DurationS > 0 {
		m.SpikesPerMin = float64(m.Spikes) / (m.DurationS / 60)
	}
	// CPU/GPU bound share (per frame, from GPU busy vs frame time).
	var gpu, cpu, mixed, known int
	var gb []float64
	for _, f := range frames {
		if f.FrameTimeMs <= 0 || math.IsNaN(f.GPUBusyMs) {
			continue
		}
		known++
		gb = append(gb, f.GPUBusyMs)
		switch r := f.GPUBusyMs / f.FrameTimeMs; {
		case r >= 0.90:
			gpu++
		case r < 0.75:
			cpu++
		default:
			mixed++
		}
	}
	if known > 0 {
		m.BoundKnown = true
		m.GPUBoundPct = 100 * float64(gpu) / float64(known)
		m.CPUBoundPct = 100 * float64(cpu) / float64(known)
		m.MixedPct = 100 * float64(mixed) / float64(known)
	}
	// Frame cap: most frames within ±3% of the median while the GPU idles.
	near := 0
	for _, f := range ft {
		if math.Abs(f-m.FrameTimeMed) <= 0.03*m.FrameTimeMed {
			near++
		}
	}
	gbMed := math.NaN()
	if len(gb) > 0 {
		sort.Float64s(gb)
		gbMed = QuantileR8(gb, 0.5)
	}
	if float64(near) >= 0.8*float64(len(ft)) && (math.IsNaN(gbMed) || gbMed < 0.75*m.FrameTimeMed) {
		m.Capped = true
		m.CapFPS = math.Round(1000 / m.FrameTimeMed)
		m.CapNote = "frame times cluster tightly around " + trimF(m.FrameTimeMed) + " ms while the GPU is not saturated: a frame cap (fps_max — CS2 default 400 — V-Sync, Reflex/G-SYNC auto-cap or an external limiter) is probably limiting FPS"
	}
	switch {
	case m.Capped:
		m.Bottleneck = "frame-capped"
	case !m.BoundKnown:
		m.Bottleneck = "unknown (no GPU busy data)"
	case m.GPUBoundPct >= 70:
		m.Bottleneck = "GPU-bound"
	case m.CPUBoundPct >= 70:
		m.Bottleneck = "CPU-bound"
	default:
		m.Bottleneck = "mixed"
	}
	// Present modes.
	modes := map[string]int{}
	for _, f := range frames {
		if f.PresentMode != "" {
			modes[f.PresentMode]++
		}
	}
	m.PresentModes = shares(modes, len(frames))
	var ctp []float64
	for _, f := range frames {
		if !math.IsNaN(f.ClickToPhoton) && f.ClickToPhoton > 0 {
			ctp = append(ctp, f.ClickToPhoton)
		}
	}
	if len(ctp) > 0 {
		m.ClickToPhoton, _ = meanStd(ctp)
		m.ClickSamples = len(ctp)
	}
	var in []float64
	for _, f := range frames {
		if f.InputMs > 0 { // false for NaN
			in = append(in, f.InputMs)
		}
	}
	if len(in) > 0 {
		sort.Float64s(in)
		m.InputLatency, m.InputSamples = QuantileR8(in, 0.5), len(in)
	}
	if len(ft) >= 20 {
		h := len(ft) / 2
		for i, part := range [][]float64{ft[:h], ft[h:]} {
			m.Halves[i] = HalfMetrics{AvgFPS: AvgFPS(part), P1FPS: PercentileFPS(part, 0.01)}
		}
	}
	return m
}

func shares(m map[string]int, n int) []Share {
	var out []Share
	for k, v := range m {
		out = append(out, Share{k, 100 * float64(v) / float64(max(n, 1))})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Pct > out[j].Pct || (out[i].Pct == out[j].Pct && out[i].Name < out[j].Name)
	})
	return out
}

func trimF(f float64) string {
	s := strconvF(f, 2)
	for len(s) > 1 && s[len(s)-1] == '0' {
		s = s[:len(s)-1]
	}
	if s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}
	return s
}
