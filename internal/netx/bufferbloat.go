package netx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
)

// Cloudflare's public speed-test endpoints (verified 2026-12-16:
// __down caps at bytes < 100,000,000; __up accepts POST).
const (
	cfSpeedBase      = "https://speed.cloudflare.com"
	cfMaxDownRequest = 99_999_999
)

// Waveform bufferbloat grade thresholds (added latency in ms, "less than"),
// taken from Waveform's production bundle: A+ <5, A <30, B <60, C <200,
// D <400, F otherwise. docs/research/network.md §4.1
var gradeThresholds = []struct {
	Until float64
	Grade string
}{{5, "A+"}, {30, "A"}, {60, "B"}, {200, "C"}, {400, "D"}, {math.Inf(1), "F"}}

// Grade maps the added latency under load to a letter grade.
func Grade(addedMs float64) string {
	if math.IsNaN(addedMs) {
		return "?"
	}
	for _, t := range gradeThresholds {
		if addedMs < t.Until {
			return t.Grade
		}
	}
	return "F"
}

// PhaseResult is one bufferbloat phase.
type PhaseResult struct {
	Name       string  `json:"name"` // idle | download | upload
	Target     Stats   `json:"target"`
	Gateway    *Stats  `json:"gateway,omitempty"`
	Bytes      int64   `json:"bytes"`
	Seconds    float64 `json:"seconds"`
	Mbps       float64 `json:"mbps"`
	BudgetHit  bool    `json:"budgetExhausted,omitempty"`
	MeanTarget float64 `json:"meanMs"`
}

// BloatResult is the result of `network bufferbloat`.
type BloatResult struct {
	ProbeTarget  string        `json:"probeTarget"`
	Gateway      string        `json:"gateway,omitempty"`
	Streams      int           `json:"streams"`
	Phases       []PhaseResult `json:"phases"`
	DownIncrease float64       `json:"downloadIncreaseMs"`
	UpIncrease   float64       `json:"uploadIncreaseMs"`
	Grade        string        `json:"grade"`
	DataUsedMB   float64       `json:"dataUsedMB"`
	Colo         string        `json:"cloudflareColo,omitempty"`
	Attribution  string        `json:"attribution,omitempty"`
	Note         string        `json:"note"`
}

func (r BloatResult) CSV() ([]string, [][]string) {
	h := []string{"phase", "mean_ms", "p50_ms", "p95_ms", "jitter_ms", "loss_pct", "mbps", "bytes", "gateway_p50_ms"}
	var rows [][]string
	for _, p := range r.Phases {
		t := p.Target.jsonSafe()
		gw := ""
		if p.Gateway != nil {
			gw = f2(p.Gateway.jsonSafe().P50)
		}
		rows = append(rows, []string{p.Name, f2(num(p.MeanTarget)), f2(t.P50), f2(t.P95), f2(t.Jitter), f2(t.LossPct), f2(p.Mbps), strconv.FormatInt(p.Bytes, 10), gw})
	}
	rows = append(rows, []string{"grade:" + r.Grade, f2(r.DownIncrease), f2(r.UpIncrease), "", "", "", "", "", ""})
	return h, rows
}

const bloatNote = "Waveform-compatible thresholds (A+ <5, A <30, B <60, C <200, D <400 ms added latency, worst of download/upload, means), " +
	"measured with ICMP probes while loading Cloudflare's speed endpoints. This approximates, but is not, the Waveform test. " +
	"A bad grade is fixed on the router (SQM: fq_codel/CAKE), not by Windows tweaks."

// analyzeBloat derives increases and the grade from phase means.
func analyzeBloat(idle, down, up []Sample) (dInc, uInc float64, grade string) {
	mi, md, mu := meanRTT(idle), meanRTT(down), meanRTT(up)
	dInc, uInc = md-mi, mu-mi
	worst := math.Max(nanTo(dInc, math.Inf(-1)), nanTo(uInc, math.Inf(-1)))
	if math.IsInf(worst, -1) {
		return num(dInc), num(uInc), "?"
	}
	return num(dInc), num(uInc), Grade(worst)
}

func nanTo(v, alt float64) float64 {
	if math.IsNaN(v) {
		return alt
	}
	return v
}

// attribute explains where the bloat lives from gateway vs Internet probes.
func attribute(idleGW, loadGW *Stats, idleT, loadT Stats) string {
	if idleGW == nil || loadGW == nil || !idleGW.Valid() || !loadGW.Valid() || !idleT.Valid() || !loadT.Valid() {
		return ""
	}
	gwInc := loadGW.Avg - idleGW.Avg
	tInc := loadT.Avg - idleT.Avg
	switch {
	case tInc < 30:
		return ""
	case gwInc >= tInc*0.5:
		return "latency to your own router also rose under load: the queue is on the LAN/Wi-Fi side (or the router is overloaded). Heuristic: some routers deprioritise ICMP to themselves."
	default:
		return "latency to your router stayed low while Internet latency rose: the queue is at the modem/ISP uplink — enable SQM on the router with limits slightly below your line speed."
	}
}

// loadGen drives parallel HTTP transfers until ctx ends or the byte budget
// is exhausted.
type loadGen struct {
	base     string
	streams  int
	budget   int64        // bytes for this phase
	used     atomic.Int64 // bytes actually transferred
	reserved atomic.Int64 // bytes requested so far
	exhaust  atomic.Bool
	colo     atomic.Value
}

type countingReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// reserve claims up to chunk bytes of the phase budget (CAS loop), so the
// total requested never exceeds the budget even with parallel streams.
func (g *loadGen) reserve(chunk int64) int64 {
	for {
		cur := g.reserved.Load()
		left := g.budget - cur
		if left <= 0 {
			g.exhaust.Store(true)
			return 0
		}
		n := min(chunk, left)
		if g.reserved.CompareAndSwap(cur, cur+n) {
			return n
		}
	}
}

func (g *loadGen) run(ctx context.Context, upload bool) {
	var wg sync.WaitGroup
	var payload []byte
	if upload {
		payload = make([]byte, 8<<20)
	}
	for i := 0; i < g.streams; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				var err error
				if upload {
					n := g.reserve(int64(len(payload)))
					if n == 0 {
						return
					}
					err = g.post(ctx, payload[:n])
				} else {
					n := g.reserve(25_000_000)
					if n == 0 {
						return
					}
					err = g.get(ctx, min(n, cfMaxDownRequest))
				}
				if err != nil && ctx.Err() == nil {
					if sys.Sleep(ctx, 500*time.Millisecond) != nil {
						return
					}
				}
			}
		}()
	}
	wg.Wait()
}

func (g *loadGen) get(ctx context.Context, n int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+"/__down?bytes="+strconv.FormatInt(n, 10), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := sys.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if ray := resp.Header.Get("CF-RAY"); ray != "" && g.colo.Load() == nil {
		g.colo.Store(rayColo(ray))
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	_, err = io.Copy(io.Discard, countingReader{resp.Body, &g.used})
	return err
}

func (g *loadGen) post(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+"/__up", countingReader{bytes.NewReader(body), &g.used})
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(body))
	req.Header.Set("User-Agent", userAgent())
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := sys.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func rayColo(ray string) string {
	for i := len(ray) - 1; i >= 0; i-- {
		if ray[i] == '-' {
			return ray[i+1:]
		}
	}
	return ""
}

func runBufferbloat(c *cli.Ctx, args []string) error {
	fs := c.Flags("network bufferbloat", "Measures latency idle, while downloading and while uploading (Waveform-style).\n"+
		"Uses Cloudflare's public speed-test endpoints; transfers real data up to --max-mb.\n"+
		"Asks for confirmation first; in scripts pass --yes. On very fast lines raise --max-mb so the load lasts the whole phase.")
	maxMB := fs.Int("max-mb", 300, "hard cap on data transferred (MB, download+upload)")
	streams := fs.Int("streams", 8, "parallel HTTP streams (Waveform uses 12)")
	idleDur := fs.Duration("idle", 8*time.Second, "idle measurement duration")
	loadDur := fs.Duration("load", 15*time.Second, "duration of each loaded phase")
	target := fs.String("target", "1.1.1.1", "IPv4 address probed for latency during the test")
	interval := fs.Duration("interval", 100*time.Millisecond, "probe interval (Waveform: 100ms)")
	warmup := fs.Duration("warmup", 3*time.Second, "ignore probes in the first part of each loaded phase")
	endpoint := fs.String("endpoint", cfSpeedBase, "speed-test base URL serving /__down?bytes=N and POST /__up")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if *maxMB < 20 || *maxMB > 2000 || *streams < 1 || *streams > 32 || *interval < 20*time.Millisecond ||
		*idleDur < 2*time.Second || *loadDur < 5*time.Second || *warmup < 0 || *warmup >= *loadDur {
		return fmt.Errorf("%w: need 20<=--max-mb<=2000, 1<=--streams<=32, --interval>=20ms, --idle>=2s, --load>=5s, 0<=--warmup<--load", cli.ErrUsage)
	}
	dst, err := netip.ParseAddr(*target)
	if err != nil || !dst.Is4() {
		return fmt.Errorf("%w: --target must be an IPv4 address", cli.ErrUsage)
	}
	q := fmt.Sprintf("The bufferbloat test transfers up to %d MB through %s for about %s. Continue?", *maxMB, *endpoint, *idleDur+2**loadDur)
	if !c.UI.Confirm(q, c.Opts.Yes) {
		return cli.ErrCancelled
	}
	var gw *Target
	if rt, err := defaultRoute(); err == nil && rt.NextHop.Is4() {
		gw = &Target{Label: "gateway", Kind: "gateway", Addr: rt.NextHop}
	}
	targets := []Target{{Label: *target, Kind: "host", Addr: dst}}
	if gw != nil {
		targets = append(targets, *gw)
	}
	budget := int64(*maxMB) * 1_000_000
	res := BloatResult{ProbeTarget: *target, Streams: *streams, Note: bloatNote}
	if gw != nil {
		res.Gateway = gw.Addr.String()
	}
	type phase struct {
		name   string
		dur    time.Duration
		load   int // 0 none, 1 down, 2 up
		budget int64
	}
	phases := []phase{{"idle", *idleDur, 0, 0}, {"download", *loadDur, 1, budget * 6 / 10}, {"upload", *loadDur, 2, budget * 4 / 10}}
	var samples [3][][]Sample
	var used int64
	colo := ""
	for i, ph := range phases {
		if c.Err() != nil {
			return c.Err()
		}
		sp := c.UI.Spin(fmt.Sprintf("phase %d/3: %s (%s)", i+1, ph.name, ph.dur))
		pctx, cancel := context.WithTimeout(c, ph.dur)
		g := &loadGen{base: *endpoint, streams: *streams, budget: ph.budget}
		start := sys.Now()
		var wg sync.WaitGroup
		if ph.load > 0 {
			wg.Add(1)
			go func() { defer wg.Done(); g.run(pctx, ph.load == 2) }()
		}
		count := max(1, int(ph.dur / *interval))
		series := probeSeries(pctx, targets, probeConfig{Count: count, Interval: *interval, Opts: PingOpts{Timeout: time.Second}})
		cancel()
		wg.Wait()
		sp.Stop()
		el := sys.Now().Sub(start).Seconds()
		if ph.load > 0 {
			for k := range series {
				series[k] = dropBefore(series[k], start.Add(*warmup))
			}
		}
		samples[i] = series
		pr := PhaseResult{Name: ph.name, Target: ComputeStats(series[0]), MeanTarget: num(meanRTT(series[0])), Bytes: g.used.Load(), Seconds: el, BudgetHit: g.exhaust.Load()}
		if len(series) > 1 {
			st := ComputeStats(series[1])
			pr.Gateway = &st
		}
		if el > 0 {
			pr.Mbps = float64(pr.Bytes) * 8 / el / 1e6
		}
		if v, ok := g.colo.Load().(string); ok && v != "" {
			colo = v
		}
		used += pr.Bytes
		res.Phases = append(res.Phases, pr)
		if ph.load > 0 && pr.Bytes == 0 {
			c.UI.Warn("%s phase transferred no data (endpoint unreachable?) — its latency is not a loaded measurement", ph.name)
		}
		if pr.BudgetHit {
			c.UI.Warn("%s phase hit the --max-mb budget before the end: load stopped early, the grade may understate bufferbloat", ph.name)
		}
	}
	res.Colo = colo
	res.DataUsedMB = float64(used) / 1e6
	res.DownIncrease, res.UpIncrease, res.Grade = analyzeBloat(samples[0][0], samples[1][0], samples[2][0])
	if len(targets) > 1 {
		worst := res.Phases[1]
		if res.UpIncrease > res.DownIncrease {
			worst = res.Phases[2]
		}
		res.Attribution = attribute(res.Phases[0].Gateway, worst.Gateway, res.Phases[0].Target, worst.Target)
	}
	if res.Phases[1].Bytes == 0 && res.Phases[2].Bytes == 0 {
		return errors.New("no data could be transferred to the speed-test endpoint; bufferbloat cannot be measured")
	}
	return c.Emit(res, func() { renderBloat(c, res) })
}

func dropBefore(s []Sample, t time.Time) []Sample {
	var out []Sample
	for _, x := range s {
		if !x.Time.Before(t) {
			out = append(out, x)
		}
	}
	return out
}

func renderBloat(c *cli.Ctx, r BloatResult) {
	c.UI.Header("Bufferbloat (latency under load)")
	var rows [][]string
	for _, p := range r.Phases {
		gw := "-"
		if p.Gateway != nil && p.Gateway.Valid() {
			gw = fmtMS(p.Gateway.P50)
		}
		thr := "-"
		if p.Name != "idle" {
			thr = fmt.Sprintf("%.1f Mbps", p.Mbps)
		}
		rows = append(rows, []string{p.Name, fmtMS(p.MeanTarget), fmtMS(p.Target.P50), fmtMS(p.Target.P95), fmtMS(p.Target.Jitter), fmt.Sprintf("%.1f%%", p.Target.LossPct), gw, thr})
	}
	c.UI.Table([]string{"PHASE", "MEAN MS", "P50", "P95", "JITTER", "LOSS", "GATEWAY P50", "THROUGHPUT"}, rows)
	grade := r.Grade
	switch grade {
	case "A+", "A":
		grade = c.UI.Green(grade)
	case "B", "C":
		grade = c.UI.Yellow(grade)
	default:
		grade = c.UI.Red(grade)
	}
	kv := [][2]string{
		{"Added latency (download)", fmt.Sprintf("%+.1f ms", r.DownIncrease)},
		{"Added latency (upload)", fmt.Sprintf("%+.1f ms", r.UpIncrease)},
		{"Grade", grade},
		{"Data used", fmt.Sprintf("%.1f MB", r.DataUsedMB)},
	}
	if r.Colo != "" {
		kv = append(kv, [2]string{"Cloudflare location", r.Colo})
	}
	c.UI.KV(kv)
	if r.Attribution != "" {
		c.UI.Info("%s", r.Attribution)
	}
	c.UI.Info("%s Fix guidance: %s", r.Note, srcBloat)
}
