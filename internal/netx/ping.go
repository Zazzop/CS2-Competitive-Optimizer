package netx

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// TargetResult is the outcome for one target.
type TargetResult struct {
	Target
	Stats   Stats    `json:"stats"`
	Samples []Sample `json:"samples,omitempty"`
}

// DNSTiming is the system resolver lookup time for a Steam host.
type DNSTiming struct {
	Host  string    `json:"host"`
	Times []float64 `json:"timesMs"`
	Error string    `json:"error,omitempty"`
	Note  string    `json:"note"`
}

// PingResult is the result of `network ping`.
type PingResult struct {
	Targets  []TargetResult `json:"targets"`
	DNS      *DNSTiming     `json:"dns,omitempty"`
	Interval string         `json:"interval"`
	Note     string         `json:"note"`
}

func (r PingResult) CSV() ([]string, [][]string) {
	h := []string{"target", "addr", "pop", "sent", "received", "loss_pct", "min_ms", "avg_ms", "max_ms", "p50_ms", "p95_ms", "jitter_ms", "jitter_rfc3550_ms", "stddev_ms"}
	var rows [][]string
	for _, t := range r.Targets {
		s := t.Stats.jsonSafe()
		rows = append(rows, []string{t.Label, t.Addr.String(), t.POP, strconv.Itoa(s.Sent), strconv.Itoa(s.Received),
			f2(s.LossPct), f2(s.Min), f2(s.Avg), f2(s.Max), f2(s.P50), f2(s.P95), f2(s.Jitter), f2(s.JitterRFC3550), f2(s.StdDev)})
	}
	return h, rows
}

func f2(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// targetFlags are shared by ping and plot.
type targetFlags struct {
	targets *string
	pops    *string
	best    *int
	china   *bool
}

func addTargetFlags(fs interface {
	String(string, string, string) *string
	Int(string, int, string) *int
	Bool(string, bool, string) *bool
}, defTargets string, defBest int) targetFlags {
	return targetFlags{
		targets: fs.String("targets", defTargets, "comma list: gateway, cloudflare, google, quad9, pop:<code>, IPv4 or host"),
		pops:    fs.String("pop", "", "comma list of SDR POP codes, e.g. fra,ams (see 'network servers')"),
		best:    fs.Int("best", defBest, "add the N lowest-latency SDR POPs (quick ICMP scan of all relay POPs)"),
		china:   fs.Bool("china", false, "include China-only (Perfect World) POPs in --best"),
	}
}

// buildTargets resolves the shared target flags (plus configured POPs).
func buildTargets(c *cli.Ctx, tf targetFlags) ([]Target, *targetResolver, error) {
	r := &targetResolver{c: c}
	var specs []string
	specs = append(specs, splitList(*tf.targets)...)
	pops := splitList(*tf.pops)
	if len(pops) == 0 && *tf.best == 0 {
		pops = c.Cfg.PreferredPOPs
	}
	for _, p := range pops {
		specs = append(specs, "pop:"+p)
	}
	var out []Target
	seen := map[string]bool{}
	for _, s := range specs {
		ts, err := r.resolve(s)
		if err != nil {
			if s == "gateway" || s == "gw" {
				c.UI.Warn("skipping gateway: %v", err)
				continue
			}
			return nil, r, err
		}
		for _, t := range ts {
			if !seen[t.Label] {
				seen[t.Label] = true
				out = append(out, t)
			}
		}
	}
	if *tf.best > 0 {
		cfg, err := r.config()
		if err != nil {
			return nil, r, err
		}
		sp := c.UI.Spin(fmt.Sprintf("finding the %d nearest SDR POPs (ICMP scan of %d relay POPs)", *tf.best, len(cfg.RelayCodes())))
		scan := scanPOPs(c, cfg, *tf.china, 1)
		sp.Stop()
		n := 0
		for _, p := range scan {
			if n >= *tf.best || !p.OK {
				break
			}
			lbl := "pop:" + p.Code
			if seen[lbl] {
				continue
			}
			seen[lbl] = true
			a, _ := parseAddr(p.Relay)
			out = append(out, Target{Label: lbl, Kind: "pop", Addr: a, POP: p.Code, Note: p.Desc})
			n++
		}
	}
	if len(out) == 0 {
		return nil, r, fmt.Errorf("%w: no targets", cli.ErrUsage)
	}
	return out, r, nil
}

func runPing(c *cli.Ctx, args []string) error {
	fs := c.Flags("network ping", "ICMP echo via IcmpSendEcho2 (no admin). Ctrl+C stops a continuous run and prints statistics.\n"+honestPingNote)
	tf := addTargetFlags(fs, "gateway,cloudflare", -1)
	count := fs.Int("count", max(c.Cfg.PingCount, 1), "probes per target (0 = continuous until Ctrl+C)")
	continuous := fs.Bool("continuous", false, "probe until Ctrl+C (same as --count 0)")
	interval := fs.Duration("interval", 250*time.Millisecond, "time between rounds (min 50ms)")
	timeout := fs.Duration("timeout", time.Second, "per-probe timeout")
	size := fs.Int("size", 32, "ICMP payload bytes (CS2 packets are small)")
	noDNS := fs.Bool("no-dns", false, "skip the DNS resolution timing")
	samples := fs.Bool("samples", false, "include every sample in --json/--out .json output")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if *tf.best < 0 {
		*tf.best = 0
		if *tf.pops == "" && len(c.Cfg.PreferredPOPs) == 0 {
			*tf.best = 3
		}
	}
	if *continuous {
		*count = 0
	}
	if *count < 0 || *interval < 50*time.Millisecond || *size < 0 || *size > 1472 {
		return fmt.Errorf("%w: need --count >= 0, --interval >= 50ms, 0 <= --size <= 1472", cli.ErrUsage)
	}
	targets, _, err := buildTargets(c, tf)
	if err != nil {
		return err
	}
	if *count == 0 {
		c.UI.Info("pinging %d target(s) every %s — press Ctrl+C to stop", len(targets), *interval)
	}
	pc := probeConfig{Count: *count, Interval: *interval, Opts: PingOpts{Timeout: *timeout, Size: *size}}
	pc.OnRound = func(round int, series [][]Sample) {
		if c.Opts.JSON || c.UI.Quiet {
			return
		}
		if *count > 0 {
			c.UI.Progress("pinging", round+1, *count)
		} else if errTerminal() {
			line := ""
			for i, t := range targets {
				s := ComputeStats(series[i])
				line += fmt.Sprintf("%s %sms/%.0f%%  ", t.Label, fmtMS(s.P50), s.LossPct)
			}
			fmt.Fprintf(c.UI.Err, "\r\x1b[2K[%d] %s", round+1, line)
		}
	}
	series := probeSeries(c, targets, pc)
	if *count == 0 && errTerminal() {
		fmt.Fprintln(c.UI.Err)
	}
	res := PingResult{Interval: interval.String(), Note: honestPingNote}
	for i, t := range targets {
		tr := TargetResult{Target: t, Stats: ComputeStats(series[i])}
		if *samples {
			tr.Samples = series[i]
		}
		res.Targets = append(res.Targets, tr)
	}
	if !*noDNS {
		res.DNS = measureSystemDNS(context.Background(), "api.steampowered.com", 3)
	}
	return c.Emit(res, func() { renderPing(c, res) })
}

func errTerminal() bool { return core.IsTerminal(os.Stderr) }

func renderPing(c *cli.Ctx, res PingResult) {
	c.UI.Header("Latency (ICMP, wall-clock timed around IcmpSendEcho2)")
	var rows [][]string
	for _, t := range res.Targets {
		s := t.Stats
		name := t.Label
		if t.Note != "" {
			name += " " + c.UI.Dim("("+t.Note+")")
		}
		rows = append(rows, []string{name, t.Addr.String(), fmt.Sprintf("%d/%d", s.Received, s.Sent), fmt.Sprintf("%.1f%%", s.LossPct),
			fmtMS(s.Min), fmtMS(s.P50), fmtMS(s.Avg), fmtMS(s.P95), fmtMS(s.Max), fmtMS(s.Jitter), fmtMS(s.JitterRFC3550)})
	}
	c.UI.Table([]string{"TARGET", "ADDRESS", "RECV", "LOSS", "MIN", "P50", "AVG", "P95", "MAX", "JITTER", "J-RFC3550"}, rows)
	c.UI.Printf("  %s\n", c.UI.Dim("JITTER = mean |RTT[i]-RTT[i-1]| (Cloudflare definition); J-RFC3550 = RFC 3550-style smoothed (gain 1/16). Times in ms."))
	if d := res.DNS; d != nil {
		if d.Error != "" {
			c.UI.Warn("DNS lookup of %s failed: %s", d.Host, d.Error)
		} else {
			var parts string
			for i, v := range d.Times {
				if i > 0 {
					parts += ", "
				}
				parts += fmtMS(v)
			}
			c.UI.KV([][2]string{{"DNS " + d.Host, parts + " ms"}, {"", d.Note}})
		}
	}
	hasPOP := false
	for _, t := range res.Targets {
		hasPOP = hasPOP || t.Kind == "pop"
	}
	if hasPOP {
		c.UI.Info("%s", res.Note)
	}
}

// measureSystemDNS times lookups through the Windows resolver.
func measureSystemDNS(ctx context.Context, host string, n int) *DNSTiming {
	d := &DNSTiming{Host: host, Note: "system resolver; the first lookup may be uncached, later ones are usually answered from the Windows DNS cache. DNS does not affect in-match ping."}
	for i := 0; i < n; i++ {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		start := sys.Now()
		_, err := sys.LookupIP(cctx, host)
		el := sys.Now().Sub(start)
		cancel()
		if err != nil {
			d.Error = err.Error()
			return d
		}
		d.Times = append(d.Times, ms(el))
	}
	return d
}
