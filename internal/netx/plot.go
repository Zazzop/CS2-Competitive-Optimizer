package netx

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
)

var sparkLevels = []rune("▁▂▃▄▅▆▇█")

// lossMark is drawn for a lost probe.
const lossMark = '×'

// Sparkline renders samples (NaN = lost) scaled between lo and hi into at
// most width runes (the most recent samples are kept).
func Sparkline(values []float64, lo, hi float64, width int) string {
	if width <= 0 || len(values) == 0 {
		return ""
	}
	if len(values) > width {
		values = values[len(values)-width:]
	}
	if hi <= lo {
		hi = lo + 1
	}
	var b strings.Builder
	for _, v := range values {
		if math.IsNaN(v) {
			b.WriteRune(lossMark)
			continue
		}
		f := (v - lo) / (hi - lo)
		i := int(math.Round(f * float64(len(sparkLevels)-1)))
		i = max(0, min(i, len(sparkLevels)-1))
		b.WriteRune(sparkLevels[i])
	}
	return b.String()
}

// sampleValues converts samples to sparkline values (NaN for loss).
func sampleValues(s []Sample) []float64 {
	out := make([]float64, len(s))
	for i, x := range s {
		if x.OK {
			out[i] = x.RTT
		} else {
			out[i] = math.NaN()
		}
	}
	return out
}

// PlotResult holds every sample of a plot session.
type PlotResult struct {
	Interval string         `json:"interval"`
	Targets  []TargetResult `json:"targets"`
	Note     string         `json:"note"`
}

func (r PlotResult) CSV() ([]string, [][]string) {
	h := []string{"target", "addr", "seq", "time", "ok", "rtt_ms"}
	var rows [][]string
	for _, t := range r.Targets {
		for _, s := range t.Samples {
			rtt := ""
			if s.OK {
				rtt = f2(s.RTT)
			}
			rows = append(rows, []string{t.Label, t.Addr.String(), strconv.Itoa(s.Seq), s.Time.Format(time.RFC3339Nano), strconv.FormatBool(s.OK), rtt})
		}
	}
	return h, rows
}

// renderPlotFrame draws one frame: one line per target. Each target is
// scaled to its own min..max so jitter is visible; the scale is printed.
func renderPlotFrame(targets []Target, series [][]Sample, width int) []string {
	var lines []string
	labelW := 6
	for _, t := range targets {
		labelW = max(labelW, len([]rune(t.Label)))
	}
	for i, t := range targets {
		st := ComputeStats(series[i])
		vals := sampleValues(series[i])
		lo, hi := st.Min, st.Max
		if !st.Valid() {
			lo, hi = 0, 1
		}
		cur := "-"
		if n := len(series[i]); n > 0 {
			if last := series[i][n-1]; last.OK {
				cur = fmtMS(last.RTT)
			} else {
				cur = "lost"
			}
		}
		lines = append(lines, fmt.Sprintf("%-*s %-*s now %5s  min %5s avg %5s max %5s  jit %4s loss %4.1f%%  [%s..%s ms]",
			labelW, t.Label, width, Sparkline(vals, lo, hi, width), cur, fmtMS(st.Min), fmtMS(st.Avg), fmtMS(st.Max), fmtMS(st.Jitter), st.LossPct, fmtMS(lo), fmtMS(hi)))
	}
	return lines
}

func runPlot(c *cli.Ctx, args []string) error {
	fs := c.Flags("network plot", "Live per-target latency sparklines (▁..█ scaled per target, × = lost probe).\n"+
		"Use --out samples.csv to export every sample. Ctrl+C stops early.")
	tf := addTargetFlags(fs, "gateway,cloudflare", 0)
	duration := fs.Duration("duration", 30*time.Second, "how long to plot (0 = until Ctrl+C)")
	interval := fs.Duration("interval", 500*time.Millisecond, "time between probes (min 50ms)")
	width := fs.Int("width", 60, "sparkline width in characters")
	timeout := fs.Duration("timeout", time.Second, "per-probe timeout")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if *interval < 50*time.Millisecond || *duration < 0 || *width < 10 || *width > 400 {
		return fmt.Errorf("%w: need --interval >= 50ms, --duration >= 0, 10 <= --width <= 400", cli.ErrUsage)
	}
	if *tf.pops == "" && *tf.best == 0 && len(c.Cfg.PreferredPOPs) == 0 {
		*tf.best = 1
	}
	targets, _, err := buildTargets(c, tf)
	if err != nil {
		return err
	}
	count := 0
	if *duration > 0 {
		count = max(1, int(*duration / *interval))
	}
	live := sys.Terminal(c)
	drawn := 0
	pc := probeConfig{Count: count, Interval: *interval, Opts: PingOpts{Timeout: *timeout}}
	pc.OnRound = func(round int, series [][]Sample) {
		if !live {
			if !c.Opts.JSON && !c.UI.Quiet && count > 0 {
				c.UI.Progress("sampling", round+1, count)
			}
			return
		}
		lines := renderPlotFrame(targets, series, *width)
		if drawn > 0 {
			fmt.Fprintf(c.UI.Out, "\x1b[%dA", drawn)
		}
		for _, l := range lines {
			fmt.Fprintf(c.UI.Out, "\r\x1b[2K%s\n", l)
		}
		drawn = len(lines)
	}
	if live {
		c.UI.Header("Live latency (Ctrl+C to stop)")
	}
	series := probeSeries(c, targets, pc)
	res := PlotResult{Interval: interval.String(), Note: honestPingNote}
	for i, t := range targets {
		res.Targets = append(res.Targets, TargetResult{Target: t, Stats: ComputeStats(series[i]), Samples: series[i]})
	}
	return c.Emit(res, func() {
		if !live {
			c.UI.Header("Latency plot")
			for _, l := range renderPlotFrame(targets, series, *width) {
				c.UI.Println(l)
			}
		}
		for _, t := range targets {
			if t.Kind == "pop" {
				c.UI.Info("%s", honestPingNote)
				break
			}
		}
	})
}
