package netx

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
)

// ServerRow is one POP in the server plotter.
type ServerRow struct {
	Code    string   `json:"code"`
	Desc    string   `json:"desc"`
	Lat     float64  `json:"lat"`
	Lon     float64  `json:"lon"`
	Relays  int      `json:"relays"`
	Ports   string   `json:"ports,omitempty"`
	China   bool     `json:"chinaOnly"`
	Aliases []string `json:"aliases,omitempty"`
	Relay   string   `json:"probedRelay,omitempty"`
	Stats   *Stats   `json:"stats,omitempty"`
	KM      *float64 `json:"distanceKm,omitempty"`
	Probed  bool     `json:"probed"`
	Note    string   `json:"note,omitempty"`
}

// ServersResult is the result of `network servers`.
type ServersResult struct {
	Revision uint64      `json:"revision"`
	Source   SDRSource   `json:"source"`
	Location *GeoPoint   `json:"approxLocation,omitempty"`
	Rows     []ServerRow `json:"pops"`
	Note     string      `json:"note"`
}

// GeoPoint is an approximate client location.
type GeoPoint struct {
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
	Source string  `json:"source"`
}

func (r ServersResult) CSV() ([]string, [][]string) {
	h := []string{"code", "desc", "lat", "lon", "relays", "ports", "china_only", "probed_relay", "sent", "received", "loss_pct", "min_ms", "p50_ms", "avg_ms", "p95_ms", "jitter_ms", "distance_km"}
	var rows [][]string
	for _, s := range r.Rows {
		row := []string{s.Code, s.Desc, f2(s.Lat), f2(s.Lon), strconv.Itoa(s.Relays), s.Ports, strconv.FormatBool(s.China), s.Relay}
		if s.Stats != nil {
			st := s.Stats.jsonSafe()
			row = append(row, strconv.Itoa(st.Sent), strconv.Itoa(st.Received), f2(st.LossPct), f2(st.Min), f2(st.P50), f2(st.Avg), f2(st.P95), f2(st.Jitter))
		} else {
			row = append(row, "", "", "", "", "", "", "", "")
		}
		km := ""
		if s.KM != nil {
			km = f2(*s.KM)
		}
		rows = append(rows, append(row, km))
	}
	return h, rows
}

func portsLabel(p SDRPop) string {
	set := map[string]bool{}
	var out []string
	for _, r := range p.Relays {
		if len(r.PortRange) == 2 {
			s := fmt.Sprintf("%d-%d", r.PortRange[0], r.PortRange[1])
			if !set[s] {
				set[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return strings.Join(out, " / ")
}

func runServers(c *cli.Ctx, args []string) error {
	fs := c.Flags("network servers", "Lists every Valve SDR point of presence from GetSDRConfig (cached in Data\\net\\sdrconfig.json)\n"+
		"and measures ICMP latency to one relay per POP.\n"+honestPingNote)
	count := fs.Int("count", 5, "ICMP probes per POP (0 = list only, no probing)")
	offline := fs.Bool("offline", false, "use the cached config, do not fetch")
	china := fs.Bool("china", false, "include China-only (Perfect World) POPs")
	all := fs.Bool("all", false, "also list POPs without relays")
	sortBy := fs.String("sort", "latency", "latency | code | distance")
	geo := fs.Bool("geo", true, "show distance when Cloudflare returns approximate IP geolocation headers (one HTTPS request; often not provided)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if *count < 0 || *count > 100 {
		return fmt.Errorf("%w: --count must be 0..100", cli.ErrUsage)
	}
	var cfg *SDRConfig
	var src SDRSource
	var err error
	if *offline {
		cfg, src, err = loadSDRCache(c)
		if err != nil {
			return fmt.Errorf("no cached SDR config (run without --offline once): %w", err)
		}
		src.Note = "offline: cached config from " + src.Fetched.Format("2006-01-02 15:04")
	} else {
		sp := c.UI.Spin("fetching Valve SDR config")
		cfg, src, err = loadSDR(c, true)
		sp.Stop()
		if err != nil {
			return err
		}
	}
	if src.Note != "" {
		c.UI.Warn("%s", src.Note)
	}
	res := ServersResult{Revision: cfg.Revision, Source: src, Note: honestPingNote}
	if *geo && !*offline {
		res.Location = cloudflareGeo(c)
	}
	for _, k := range cfg.Codes() {
		p := cfg.Pops[k]
		n := len(p.RelayAddrs())
		if (n == 0 && !*all) || (p.ChinaOnly() && !*china) {
			continue
		}
		row := ServerRow{Code: k, Desc: p.Desc, Lat: num(p.Lat()), Lon: num(p.Lon()), Relays: n, Ports: portsLabel(p), China: p.ChinaOnly(), Aliases: p.Aliases}
		if n == 0 {
			row.Note = "no relays listed: reached through other POPs, cannot be probed or blocked"
		}
		if res.Location != nil && len(p.Geo) >= 2 {
			km := haversineKm(res.Location.Lat, res.Location.Lon, p.Lat(), p.Lon())
			row.KM = &km
		}
		res.Rows = append(res.Rows, row)
	}
	if *count > 0 {
		probeServerRows(c, cfg, res.Rows, *count)
	}
	sortServerRows(res.Rows, *sortBy)
	return c.Emit(res, func() { renderServers(c, res) })
}

func num(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// probeServerRows measures every row with relays (bounded concurrency).
func probeServerRows(c *cli.Ctx, cfg *SDRConfig, rows []ServerRow, count int) {
	idx := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	total := 0
	for _, r := range rows {
		if r.Relays > 0 {
			total++
		}
	}
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idx {
				relays := cfg.Pops[rows[i].Code].RelayAddrs()
				a := pickRelay(c, relays)
				series := probeSeries(c, []Target{{Addr: a}}, probeConfig{Count: count, Interval: 200 * time.Millisecond, Opts: PingOpts{Timeout: 1200 * time.Millisecond}})
				st := ComputeStats(series[0])
				mu.Lock()
				rows[i].Relay, rows[i].Stats, rows[i].Probed = a.String(), &st, true
				done++
				c.UI.Progress("probing POPs", done, total)
				mu.Unlock()
			}
		}()
	}
	for i := range rows {
		if rows[i].Relays == 0 {
			continue
		}
		if c.Err() != nil {
			break
		}
		idx <- i
	}
	close(idx)
	wg.Wait()
}

func sortServerRows(rows []ServerRow, by string) {
	key := func(r ServerRow) float64 {
		switch by {
		case "distance":
			if r.KM != nil {
				return *r.KM
			}
		case "latency":
			if r.Stats != nil && r.Stats.Valid() {
				return r.Stats.P50
			}
		}
		return math.Inf(1)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if by == "code" {
			return rows[i].Code < rows[j].Code
		}
		a, b := key(rows[i]), key(rows[j])
		if a != b {
			return a < b
		}
		return rows[i].Code < rows[j].Code
	})
}

func renderServers(c *cli.Ctx, res ServersResult) {
	c.UI.Header(fmt.Sprintf("CS2 SDR points of presence (config revision %d)", res.Revision))
	var rows [][]string
	for _, r := range res.Rows {
		lat, loss, jit, p95 := "-", "-", "-", "-"
		if r.Stats != nil && r.Stats.Sent > 0 {
			loss = fmt.Sprintf("%.0f%%", r.Stats.LossPct)
			if r.Stats.Valid() {
				lat, jit, p95 = fmtMS(r.Stats.P50), fmtMS(r.Stats.Jitter), fmtMS(r.Stats.P95)
			} else {
				lat = c.UI.Dim("no reply")
			}
		}
		km := "-"
		if r.KM != nil {
			km = fmt.Sprintf("%.0f", *r.KM)
		}
		desc := r.Desc
		if r.China {
			desc += c.UI.Dim(" [China]")
		}
		if r.Relays == 0 {
			desc += c.UI.Dim(" (no relays)")
		}
		row := []string{r.Code, desc, strconv.Itoa(r.Relays), lat, p95, jit, loss}
		if res.Location != nil {
			row = append(row, km)
		}
		rows = append(rows, row)
	}
	hdr := []string{"POP", "LOCATION", "RELAYS", "P50 MS", "P95", "JITTER", "LOSS"}
	if res.Location != nil {
		hdr = append(hdr, "KM")
	}
	c.UI.Table(hdr, rows)
	if res.Location != nil {
		c.UI.Printf("  %s\n", c.UI.Dim(fmt.Sprintf("distance from %s (approximate)", res.Location.Source)))
	}
	c.UI.Info("%s", res.Note)
}

// cloudflareGeo reads Cloudflare's approximate IP geolocation headers from a
// zero-byte speed-test request. Returns nil when unavailable.
func cloudflareGeo(c *cli.Ctx) *GeoPoint {
	ctx, cancel := context.WithTimeout(c, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfSpeedBase+"/__down?bytes=0", nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := sys.HTTP.Do(req)
	if err != nil {
		return nil
	}
	resp.Body.Close()
	lat, e1 := strconv.ParseFloat(resp.Header.Get("cf-meta-latitude"), 64)
	lon, e2 := strconv.ParseFloat(resp.Header.Get("cf-meta-longitude"), 64)
	if e1 != nil || e2 != nil {
		return nil
	}
	src := "Cloudflare IP geolocation"
	if city := resp.Header.Get("cf-meta-city"); city != "" {
		src += " (" + city + ")"
	}
	return &GeoPoint{Lat: lat, Lon: lon, Source: src}
}
