package netx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
)

// Hop is one TTL step of a route.
type Hop struct {
	TTL      int      `json:"ttl"`
	Addr     string   `json:"addr,omitempty"` // most frequent responder; "" = no answer
	Others   []string `json:"others,omitempty"`
	Sent     int      `json:"sent"`
	Received int      `json:"received"`
	LossPct  float64  `json:"lossPct"`
	MinMs    float64  `json:"minMs"`
	AvgMs    float64  `json:"avgMs"`
	MaxMs    float64  `json:"maxMs"`
	// Mode: "ttl" = answers to TTL-limited probes (traceroute);
	// "echo" = direct echo requests to the hop address (pathping style).
	Mode string `json:"mode"`
}

// RouteResult is the result of `network route`.
type RouteResult struct {
	Target   Target    `json:"target"`
	Time     time.Time `json:"time"`
	Pathping bool      `json:"pathping"`
	Reached  bool      `json:"reached"`
	Hops     []Hop     `json:"hops"`
	Note     string    `json:"note"`
}

func (r RouteResult) CSV() ([]string, [][]string) {
	h := []string{"ttl", "addr", "sent", "received", "loss_pct", "min_ms", "avg_ms", "max_ms", "mode"}
	var rows [][]string
	for _, x := range r.Hops {
		rows = append(rows, []string{strconv.Itoa(x.TTL), x.Addr, strconv.Itoa(x.Sent), strconv.Itoa(x.Received), f2(x.LossPct), f2(x.MinMs), f2(x.AvgMs), f2(x.MaxMs), x.Mode})
	}
	return h, rows
}

const routeNote = "Loss at an intermediate hop that does not continue to later hops is ICMP rate-limiting by that router, not real loss. " +
	"Only loss that persists to the destination matters. Many routers never answer TTL-expired probes (shown as *)."

// traceHops sends `probes` TTL-limited echoes per TTL until the destination
// answers or maxHops is reached.
func traceHops(ctx context.Context, dst netip.Addr, maxHops, probes int, timeout time.Duration, progress func(ttl int)) ([]Hop, bool) {
	var hops []Hop
	reached := false
	for ttl := 1; ttl <= maxHops && ctx.Err() == nil; ttl++ {
		h := Hop{TTL: ttl, Mode: "ttl"}
		counts := map[string]int{}
		var rtts []float64
		for i := 0; i < probes && ctx.Err() == nil; i++ {
			rep := sys.ICMP.Ping(ctx, dst, PingOpts{TTL: ttl, Timeout: timeout})
			h.Sent++
			if (rep.OK || rep.TTLExpired) && rep.From.IsValid() {
				h.Received++
				counts[rep.From.String()]++
				rtts = append(rtts, ms(rep.RTT))
				if rep.OK {
					reached = true
				}
			}
		}
		fillHop(&h, counts, rtts)
		hops = append(hops, h)
		if progress != nil {
			progress(ttl)
		}
		if reached {
			break
		}
	}
	return hops, reached
}

func fillHop(h *Hop, counts map[string]int, rtts []float64) {
	type kv struct {
		a string
		n int
	}
	var list []kv
	for a, n := range counts {
		list = append(list, kv{a, n})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].a < list[j].a
	})
	h.Others = nil
	for i, x := range list {
		if i == 0 {
			h.Addr = x.a
		} else {
			h.Others = append(h.Others, x.a)
		}
	}
	if h.Sent > 0 {
		h.LossPct = 100 * float64(h.Sent-h.Received) / float64(h.Sent)
	}
	if len(rtts) > 0 {
		sort.Float64s(rtts)
		var sum float64
		for _, v := range rtts {
			sum += v
		}
		h.MinMs, h.MaxMs, h.AvgMs = rtts[0], rtts[len(rtts)-1], sum/float64(len(rtts))
	}
}

// pathpingHops re-measures every discovered hop with direct echo requests
// (what pathping does), interleaving hops so each sees the same conditions.
func pathpingHops(ctx context.Context, hops []Hop, queries int, period, timeout time.Duration, progress func(done, total int)) []Hop {
	out := make([]Hop, len(hops))
	counts := make([]map[string]int, len(hops))
	rtts := make([][]float64, len(hops))
	for i, h := range hops {
		out[i] = Hop{TTL: h.TTL, Mode: "echo", Addr: h.Addr}
		counts[i] = map[string]int{}
	}
	for q := 0; q < queries && ctx.Err() == nil; q++ {
		start := sys.Now()
		for i := range hops {
			a, err := netip.ParseAddr(hops[i].Addr)
			if err != nil {
				continue // hop never answered: nothing to ping
			}
			rep := sys.ICMP.Ping(ctx, a, PingOpts{Timeout: timeout})
			out[i].Sent++
			if rep.OK {
				out[i].Received++
				counts[i][a.String()]++
				rtts[i] = append(rtts[i], ms(rep.RTT))
			}
		}
		if progress != nil {
			progress(q+1, queries)
		}
		if sys.Sleep(ctx, period-sys.Now().Sub(start)) != nil {
			break
		}
	}
	for i := range out {
		addr := out[i].Addr
		fillHop(&out[i], counts[i], rtts[i])
		out[i].Addr = addr
		if out[i].Sent == 0 {
			out[i].Mode = "ttl" // unanswered hop: keep traceroute data
			out[i] = hops[i]
		}
	}
	return out
}

// RouteDiff compares two runs hop by hop.
type RouteDiff struct {
	TTL     int     `json:"ttl"`
	OldAddr string  `json:"oldAddr"`
	NewAddr string  `json:"newAddr"`
	OldAvg  float64 `json:"oldAvgMs"`
	NewAvg  float64 `json:"newAvgMs"`
	DeltaMs float64 `json:"deltaMs"`
	OldLoss float64 `json:"oldLossPct"`
	NewLoss float64 `json:"newLossPct"`
	Changed bool    `json:"pathChanged"`
}

// CompareRoutes aligns hops by TTL.
func CompareRoutes(old, cur RouteResult) []RouteDiff {
	n := max(len(old.Hops), len(cur.Hops))
	var out []RouteDiff
	for i := 0; i < n; i++ {
		d := RouteDiff{TTL: i + 1}
		var o, c Hop
		if i < len(old.Hops) {
			o = old.Hops[i]
		}
		if i < len(cur.Hops) {
			c = cur.Hops[i]
		}
		d.OldAddr, d.NewAddr = o.Addr, c.Addr
		d.OldAvg, d.NewAvg = o.AvgMs, c.AvgMs
		d.OldLoss, d.NewLoss = o.LossPct, c.LossPct
		if o.Received > 0 && c.Received > 0 {
			d.DeltaMs = c.AvgMs - o.AvgMs
		}
		d.Changed = o.Addr != c.Addr
		out = append(out, d)
	}
	return out
}

func runRoute(c *cli.Ctx, args []string) error {
	fs := c.Flags("network route", "Usage: cs2opt network route <pop:code | POP code | IPv4 | host> [flags]\n"+
		"Native traceroute via IcmpSendEcho2 with a TTL (no tracert text parsing, any display language).\n"+
		"--pathping then pings every hop directly N times for per-hop loss, like pathping.\n"+
		"Save a run with --out run.json and compare later (e.g. WARP off/on) with --compare run.json.")
	maxHops := fs.Int("max-hops", 30, "maximum TTL")
	probes := fs.Int("probes", 3, "probes per TTL in traceroute mode")
	timeout := fs.Duration("timeout", time.Second, "per-probe timeout")
	pathping := fs.Bool("pathping", false, "after discovery, ping each hop --queries times for per-hop loss")
	queries := fs.Int("queries", 20, "pathping: echo requests per hop")
	period := fs.Duration("period", 250*time.Millisecond, "pathping: time between query rounds")
	compare := fs.String("compare", "", "a previous run saved with --out x.json to compare against")
	if err := cli.Parse(fs, args, true); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%w: give exactly one target (e.g. pop:fra or 1.1.1.1)", cli.ErrUsage)
	}
	if *maxHops < 1 || *maxHops > 64 || *probes < 1 || *probes > 10 || *queries < 1 || *queries > 500 {
		return fmt.Errorf("%w: --max-hops 1..64, --probes 1..10, --queries 1..500", cli.ErrUsage)
	}
	var old *RouteResult
	if *compare != "" {
		b, err := os.ReadFile(*compare)
		if err != nil {
			return err
		}
		var r RouteResult
		if err := json.Unmarshal(b, &r); err != nil || len(r.Hops) == 0 {
			return fmt.Errorf("%w: %s is not a saved 'network route' result", cli.ErrUsage, *compare)
		}
		old = &r
	}
	spec := fs.Arg(0)
	tr := &targetResolver{c: c}
	if _, err := netip.ParseAddr(spec); err != nil && !containsColon(spec) && len(spec) <= 5 {
		// Bare POP codes ("fra") are accepted when they match the config.
		if cfg, err := tr.config(); err == nil {
			if _, ok := cfg.Resolve(spec); ok {
				spec = "pop:" + spec
			}
		}
	}
	ts, err := tr.resolve(spec)
	if err != nil {
		return err
	}
	t := ts[0]
	res := RouteResult{Target: t, Time: sys.Now(), Pathping: *pathping, Note: routeNote}
	hops, reached := traceHops(c, t.Addr, *maxHops, *probes, *timeout, func(ttl int) {
		if !c.Opts.JSON {
			c.UI.Progress("tracing", ttl, *maxHops)
		}
	})
	if !c.Opts.JSON && len(hops) < *maxHops {
		c.UI.Progress("tracing", *maxHops, *maxHops)
	}
	res.Hops, res.Reached = hops, reached
	if *pathping && c.Err() == nil {
		c.UI.Info("pathping: %d queries per hop, %s apart (≈%s)", *queries, *period, time.Duration(*queries)*(*period))
		res.Hops = pathpingHops(c, hops, *queries, *period, *timeout, func(d, n int) {
			if !c.Opts.JSON {
				c.UI.Progress("pathping", d, n)
			}
		})
	}
	var diff []RouteDiff
	if old != nil {
		diff = CompareRoutes(*old, res)
	}
	out := any(res)
	if old != nil {
		out = struct {
			RouteResult
			Compare []RouteDiff `json:"compare"`
		}{res, diff}
	}
	return c.Emit(out, func() { renderRoute(c, res, old, diff) })
}

func containsColon(s string) bool {
	for _, r := range s {
		if r == ':' {
			return true
		}
	}
	return false
}

func renderRoute(c *cli.Ctx, res RouteResult, old *RouteResult, diff []RouteDiff) {
	mode := "traceroute"
	if res.Pathping {
		mode = "pathping"
	}
	c.UI.Header(fmt.Sprintf("Route to %s (%s) — %s", res.Target.Label, res.Target.Addr, mode))
	var rows [][]string
	for _, h := range res.Hops {
		addr := h.Addr
		if addr == "" {
			addr = "*"
		}
		if len(h.Others) > 0 {
			addr += c.UI.Dim(fmt.Sprintf(" (+%d other)", len(h.Others)))
		}
		lat := "-"
		if h.Received > 0 {
			lat = fmt.Sprintf("%s / %s / %s", fmtMS(h.MinMs), fmtMS(h.AvgMs), fmtMS(h.MaxMs))
		}
		rows = append(rows, []string{strconv.Itoa(h.TTL), addr, lat, fmt.Sprintf("%d/%d", h.Received, h.Sent), fmt.Sprintf("%.0f%%", h.LossPct)})
	}
	c.UI.Table([]string{"HOP", "ADDRESS", "MIN/AVG/MAX MS", "RECV", "LOSS"}, rows)
	if !res.Reached {
		c.UI.Warn("destination did not answer within %d hops", len(res.Hops))
	}
	c.UI.Info("%s", res.Note)
	if old != nil {
		c.UI.Header("Comparison with " + old.Time.Format("2006-01-02 15:04"))
		var dr [][]string
		for _, d := range diff {
			delta := "-"
			if d.OldAvg > 0 && d.NewAvg > 0 {
				delta = fmt.Sprintf("%+.1f", d.DeltaMs)
			}
			ch := ""
			if d.Changed {
				ch = c.UI.Yellow("path changed")
			}
			dr = append(dr, []string{strconv.Itoa(d.TTL), orStar(d.OldAddr), orStar(d.NewAddr), fmtMS(d.OldAvg), fmtMS(d.NewAvg), delta, ch})
		}
		c.UI.Table([]string{"HOP", "BEFORE", "NOW", "BEFORE MS", "NOW MS", "Δ MS", ""}, dr)
	}
}

func orStar(s string) string {
	if s == "" {
		return "*"
	}
	return s
}
