package netx

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
)

// Target is one probe destination.
type Target struct {
	Label string     `json:"label"`
	Kind  string     `json:"kind"` // gateway | host | pop
	Addr  netip.Addr `json:"addr"`
	POP   string     `json:"pop,omitempty"`
	Note  string     `json:"note,omitempty"`
}

var wellKnown = map[string]string{
	"cloudflare": "1.1.1.1",
	"google":     "8.8.8.8",
	"quad9":      "9.9.9.9",
}

// targetResolver turns user specs into probe targets, loading the SDR
// config lazily (only when a POP is requested).
type targetResolver struct {
	c   *cli.Ctx
	cfg *SDRConfig
	src SDRSource
}

func (r *targetResolver) config() (*SDRConfig, error) {
	if r.cfg != nil {
		return r.cfg, nil
	}
	cfg, src, err := loadSDR(r.c, true)
	if err != nil {
		return nil, err
	}
	if src.Note != "" {
		r.c.UI.Warn("%s", src.Note)
	}
	r.cfg, r.src = cfg, src
	return cfg, nil
}

func (r *targetResolver) resolve(spec string) ([]Target, error) {
	spec = strings.TrimSpace(spec)
	low := strings.ToLower(spec)
	switch {
	case low == "gateway" || low == "gw":
		rt, err := defaultRoute()
		if err != nil {
			return nil, fmt.Errorf("cannot determine default gateway: %w", err)
		}
		if !rt.NextHop.IsValid() || !rt.NextHop.Is4() {
			return nil, fmt.Errorf("default route has no IPv4 gateway (on-link or IPv6-only)")
		}
		return []Target{{Label: "gateway", Kind: "gateway", Addr: rt.NextHop}}, nil
	case wellKnown[low] != "":
		return []Target{{Label: low, Kind: "host", Addr: netip.MustParseAddr(wellKnown[low])}}, nil
	case strings.HasPrefix(low, "pop:"):
		return r.pop(spec[4:])
	}
	if a, err := netip.ParseAddr(spec); err == nil {
		if !a.Is4() {
			return nil, fmt.Errorf("%w: %s: only IPv4 targets are supported", cli.ErrUsage, spec)
		}
		return []Target{{Label: spec, Kind: "host", Addr: a}}, nil
	}
	ctx, cancel := context.WithTimeout(r.c, 5*time.Second)
	defer cancel()
	addrs, err := sys.LookupIP(ctx, spec)
	if err != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("cannot resolve %q: %v", spec, err)
	}
	return []Target{{Label: spec, Kind: "host", Addr: addrs[0], Note: "resolved " + addrs[0].String()}}, nil
}

func (r *targetResolver) pop(code string) ([]Target, error) {
	cfg, err := r.config()
	if err != nil {
		return nil, err
	}
	k, ok := cfg.Resolve(code)
	if !ok {
		return nil, fmt.Errorf("%w: unknown POP %q (see: cs2opt network servers)", cli.ErrUsage, code)
	}
	p := cfg.Pops[k]
	relays := p.RelayAddrs()
	if len(relays) == 0 {
		return nil, fmt.Errorf("POP %s (%s) lists no relays: it is reached through other POPs and cannot be probed directly", k, p.Desc)
	}
	a := pickRelay(r.c, relays)
	return []Target{{Label: "pop:" + k, Kind: "pop", Addr: a, POP: k, Note: p.Desc}}, nil
}

// pickRelay probes up to 4 relays once and returns the fastest responder
// (or the first relay when none answer).
func pickRelay(ctx context.Context, relays []netip.Addr) netip.Addr {
	if len(relays) == 1 {
		return relays[0]
	}
	cand := relays[:min(4, len(relays))]
	rtts := make([]float64, len(cand))
	var wg sync.WaitGroup
	for i, a := range cand {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep := sys.ICMP.Ping(ctx, a, PingOpts{Timeout: time.Second})
			rtts[i] = math.Inf(1)
			if rep.OK {
				rtts[i] = ms(rep.RTT)
			}
		}()
	}
	wg.Wait()
	best := 0
	for i := range rtts {
		if rtts[i] < rtts[best] {
			best = i
		}
	}
	return cand[best]
}

// probeConfig drives a probe series.
type probeConfig struct {
	Count    int // 0 = until cancelled
	Interval time.Duration
	Opts     PingOpts
	// OnRound is called after every round with all samples so far.
	OnRound func(round int, series [][]Sample)
}

// probeSeries pings every target once per round, all targets in parallel.
func probeSeries(ctx context.Context, targets []Target, pc probeConfig) [][]Sample {
	series := make([][]Sample, len(targets))
	for round := 0; pc.Count == 0 || round < pc.Count; round++ {
		if ctx.Err() != nil {
			break
		}
		start := sys.Now()
		var wg sync.WaitGroup
		var mu sync.Mutex
		for i, t := range targets {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rep := sys.ICMP.Ping(ctx, t.Addr, pc.Opts)
				s := Sample{Seq: round, Time: start, OK: rep.OK}
				if rep.OK {
					s.RTT = ms(rep.RTT)
				}
				mu.Lock()
				series[i] = append(series[i], s)
				mu.Unlock()
			}()
		}
		wg.Wait()
		if ctx.Err() != nil {
			// A probe cut short by Ctrl+C is not a lost packet.
			for i := range series {
				if n := len(series[i]); n > 0 && series[i][n-1].Seq == round && !series[i][n-1].OK {
					series[i] = series[i][:n-1]
				}
			}
			break
		}
		if pc.OnRound != nil {
			pc.OnRound(round, series)
		}
		if pc.Count != 0 && round == pc.Count-1 {
			break
		}
		if err := sys.Sleep(ctx, pc.Interval-sys.Now().Sub(start)); err != nil {
			break
		}
	}
	return series
}

// POPLatency is a quick latency estimate for one POP.
type POPLatency struct {
	Code   string  `json:"code"`
	Desc   string  `json:"desc"`
	Relays int     `json:"relays"`
	Relay  string  `json:"relay,omitempty"`
	MinMs  float64 `json:"minMs"`
	OK     bool    `json:"ok"`
}

// scanPOPs pings up to two relays of every relay-bearing POP `perRelay`
// times (bounded concurrency) and returns them sorted by best RTT.
func scanPOPs(ctx context.Context, cfg *SDRConfig, includeChina bool, perRelay int) []POPLatency {
	type job struct {
		i    int
		code string
	}
	codes := cfg.RelayCodes()
	var sel []string
	for _, k := range codes {
		if !includeChina && cfg.Pops[k].ChinaOnly() {
			continue
		}
		sel = append(sel, k)
	}
	out := make([]POPLatency, len(sel))
	jobs := make(chan job)
	var wg sync.WaitGroup
	for w := 0; w < 12; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				p := cfg.Pops[j.code]
				relays := p.RelayAddrs()
				res := POPLatency{Code: j.code, Desc: p.Desc, Relays: len(relays), MinMs: math.Inf(1)}
				for _, a := range relays[:min(2, len(relays))] {
					for n := 0; n < max(1, perRelay); n++ {
						rep := sys.ICMP.Ping(ctx, a, PingOpts{Timeout: 1200 * time.Millisecond})
						if rep.OK && ms(rep.RTT) < res.MinMs {
							res.MinMs, res.OK, res.Relay = ms(rep.RTT), true, a.String()
						}
					}
				}
				if !res.OK {
					res.MinMs = 0 // JSON-safe; OK=false means "no reply"
				}
				out[j.i] = res
			}
		}()
	}
	for i, k := range sel {
		if ctx.Err() != nil {
			break
		}
		jobs <- job{i, k}
	}
	close(jobs)
	wg.Wait()
	sortPOPLatency(out)
	return out
}

func sortPOPLatency(out []POPLatency) {
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].OK != out[j].OK {
			return out[i].OK
		}
		if out[i].MinMs != out[j].MinMs {
			return out[i].MinMs < out[j].MinMs
		}
		return out[i].Code < out[j].Code
	})
}
