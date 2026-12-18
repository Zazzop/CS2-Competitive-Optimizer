package bench

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// Summary is the stored result of one benchmark session.
type Summary struct {
	ID         string            `json:"id"`
	Label      string            `json:"label,omitempty"`
	Note       string            `json:"note,omitempty"`
	Group      string            `json:"group,omitempty"` // runs of one 'benchmark run --runs N'
	Run        int               `json:"run,omitempty"`
	Source     string            `json:"source"` // presentmon-timed | presentmon-manual | import
	Process    string            `json:"process"`
	Started    time.Time         `json:"started"`
	Requested  int               `json:"requestedSeconds,omitempty"`
	PresentMon string            `json:"presentMon,omitempty"`
	Columns    map[string]string `json:"columns,omitempty"`
	Encoding   string            `json:"csvEncoding,omitempty"`
	SwapChain  string            `json:"swapChain,omitempty"`
	OtherApps  []string          `json:"otherApps,omitempty"`
	Metrics    Metrics           `json:"metrics"`
	Telemetry  *TelemetrySummary `json:"telemetry,omitempty"`
	Notes      []string          `json:"notes,omitempty"`
}

// ActiveSession is the state of a manual (start/stop) capture.
type ActiveSession struct {
	ID      string    `json:"id"`
	PID     int       `json:"pid"`
	Process string    `json:"process"`
	Label   string    `json:"label,omitempty"`
	Note    string    `json:"note,omitempty"`
	Started time.Time `json:"started"`
	CSV     string    `json:"csv"`
	Exe     string    `json:"exe"`
}

func benchRoot(c *cli.Ctx) string { return filepath.Join(c.Paths.Data, "benchmarks") }

var idRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}(-[a-z0-9-]{1,40})?(-r[0-9])?$`)

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func newID(label string, now time.Time) string {
	id := now.Format("20060102-150405")
	if s := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(label), "-"), "-"); s != "" {
		if len(s) > 40 {
			s = strings.Trim(s[:40], "-")
		}
		id += "-" + s
	}
	return id
}

func sessionDir(c *cli.Ctx, id string) (string, error) {
	if !idRe.MatchString(id) {
		return "", fmt.Errorf("%w: invalid benchmark id %q", cli.ErrUsage, id)
	}
	return filepath.Join(benchRoot(c), id), nil
}

func saveSummary(c *cli.Ctx, s *Summary) error {
	dir, err := sessionDir(c, s.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return core.WriteJSONFile(filepath.Join(dir, "summary.json"), s)
}

// LoadSummary reads one stored session.
func LoadSummary(c *cli.Ctx, id string) (*Summary, error) {
	dir, err := sessionDir(c, id)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("benchmark %s not found (see 'cs2opt benchmark list')", id)
	}
	if err != nil {
		return nil, err
	}
	var s Summary
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("benchmark %s summary is corrupt: %w", id, err)
	}
	return &s, nil
}

// ListSummaries returns stored sessions newest first.
func ListSummaries(c *cli.Ctx) ([]*Summary, error) {
	ents, err := os.ReadDir(benchRoot(c))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Summary
	for _, e := range ents {
		if !e.IsDir() || !idRe.MatchString(e.Name()) {
			continue
		}
		if s, err := LoadSummary(c, e.Name()); err == nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// analyzeFile parses a PresentMon CSV into a Summary.
func analyzeFile(path, process string, o Options) (*Summary, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cp, err := ParseCSV(f, process)
	if err != nil {
		return nil, err
	}
	s := &Summary{Process: cp.Application, Columns: cp.Columns, Encoding: cp.Encoding, SwapChain: cp.SwapChain, OtherApps: cp.OtherApps,
		Metrics: Compute(cp.Frames, o)}
	if s.Metrics.Frames < 1000 {
		s.Notes = append(s.Notes, fmt.Sprintf("only %d frames — P0.1 needs ≥1000 frames to be meaningful", s.Metrics.Frames))
	}
	if _, ok := cp.Columns["gpu"]; !ok {
		s.Notes = append(s.Notes, "no GPU-busy column: CPU/GPU-bound share unavailable")
	}
	return s, nil
}

// ---------------------------------------------------------------- compare

// Delta is one compared metric.
type Delta struct {
	Metric    string  `json:"metric"`
	A         float64 `json:"a"`
	B         float64 `json:"b"`
	DeltaPct  float64 `json:"deltaPct"`
	NoisePct  float64 `json:"noisePct"`
	Verdict   string  `json:"verdict"` // better, worse, noise
	HigherWin bool    `json:"higherIsBetter"`
}

// Comparison is the result of benchmark compare.
type Comparison struct {
	A      string   `json:"a"`
	B      string   `json:"b"`
	Deltas []Delta  `json:"deltas"`
	Notes  []string `json:"notes,omitempty"`
}

func (c Comparison) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, d := range c.Deltas {
		rows = append(rows, []string{d.Metric, strconvF(d.A, 2), strconvF(d.B, 2), strconvF(d.DeltaPct, 2), strconvF(d.NoisePct, 2), d.Verdict})
	}
	return []string{"metric", "a", "b", "delta_pct", "noise_pct", "verdict"}, rows
}

// halfSpread is the within-run noise estimate: the relative difference of a
// metric between the two halves of a capture.
func halfSpread(h [2]HalfMetrics, get func(HalfMetrics) float64) float64 {
	a, b := get(h[0]), get(h[1])
	if a <= 0 || b <= 0 || math.IsNaN(a) || math.IsNaN(b) {
		return 0
	}
	return 100 * math.Abs(a-b) / ((a + b) / 2)
}

// Compare computes deltas with a noise band of max(3%, within-run spread of
// either capture). Differences inside the band are reported as noise.
func Compare(a, b *Summary) Comparison {
	cmp := Comparison{A: a.ID, B: b.ID}
	type m struct {
		name   string
		get    func(Metrics) float64
		higher bool
		half   func(HalfMetrics) float64
	}
	ms := []m{
		{"avg_fps", func(x Metrics) float64 { return x.AvgFPS }, true, func(h HalfMetrics) float64 { return h.AvgFPS }},
		{"p1_fps", func(x Metrics) float64 { return x.P1FPS }, true, func(h HalfMetrics) float64 { return h.P1FPS }},
		{"p0.1_fps", func(x Metrics) float64 { return x.P01FPS }, true, func(h HalfMetrics) float64 { return h.P1FPS }},
		{"low1_avg_fps", func(x Metrics) float64 { return x.Low1AvgFPS }, true, func(h HalfMetrics) float64 { return h.P1FPS }},
		{"frametime_std_ms", func(x Metrics) float64 { return x.FrameTimeStd }, false, nil},
		{"spikes_per_min", func(x Metrics) float64 { return x.SpikesPerMin }, false, nil},
	}
	for _, x := range ms {
		va, vb := x.get(a.Metrics), x.get(b.Metrics)
		d := Delta{Metric: x.name, A: va, B: vb, HigherWin: x.higher, NoisePct: 3}
		if x.half != nil {
			d.NoisePct = math.Max(d.NoisePct, math.Max(halfSpread(a.Metrics.Halves, x.half), halfSpread(b.Metrics.Halves, x.half)))
		} else {
			d.NoisePct = 10 // dispersion metrics are inherently noisier
		}
		switch {
		case va == 0 || math.IsNaN(va) || math.IsNaN(vb):
			d.Verdict = "n/a"
		default:
			d.DeltaPct = 100 * (vb - va) / va
			switch {
			case math.Abs(d.DeltaPct) <= d.NoisePct:
				d.Verdict = "noise"
			case (d.DeltaPct > 0) == x.higher:
				d.Verdict = "better"
			default:
				d.Verdict = "worse"
			}
		}
		cmp.Deltas = append(cmp.Deltas, d)
	}
	if a.Process != b.Process {
		cmp.Notes = append(cmp.Notes, "different processes captured — comparison is meaningless")
	}
	if a.Metrics.Capped || b.Metrics.Capped {
		cmp.Notes = append(cmp.Notes, "at least one run is frame-capped; FPS deltas mostly reflect the cap, not the change")
	}
	if math.Abs(a.Metrics.DurationS-b.Metrics.DurationS) > 0.25*math.Max(a.Metrics.DurationS, b.Metrics.DurationS) {
		cmp.Notes = append(cmp.Notes, "capture durations differ by more than 25%")
	}
	cmp.Notes = append(cmp.Notes, "noise band = max(3%, half-to-half spread inside each capture). Repeat runs (--runs 3) and compare medians before trusting small gains.")
	return cmp
}
