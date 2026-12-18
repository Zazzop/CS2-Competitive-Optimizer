package netx

import (
	"encoding/json"
	"math"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestParseSDRConfigFixture(t *testing.T) {
	cfg := fixtureCfg(t)
	if cfg.Revision != 1797368902 {
		t.Errorf("revision = %d", cfg.Revision)
	}
	if len(cfg.Pops) != 54 {
		t.Errorf("pops = %d, want 54", len(cfg.Pops))
	}
	relayPOPs := cfg.RelayCodes()
	if len(relayPOPs) != 45 {
		t.Errorf("relay POPs = %d, want 45", len(relayPOPs))
	}
	n := 0
	for _, k := range relayPOPs {
		n += len(cfg.Pops[k].RelayAddrs())
	}
	if n != 220 {
		t.Errorf("relays = %d, want 220", n)
	}
	ams := cfg.Pops["ams"]
	if math.Abs(ams.Lon()-4.9) > 0.01 || math.Abs(ams.Lat()-52.37) > 0.01 {
		t.Errorf("geo must be [lon, lat]: lon=%v lat=%v", ams.Lon(), ams.Lat())
	}
	for alias, want := range map[string]string{"tyo1": "tyo", "FRA": "fra", "bom": "bom2", "mwh": "eat"} {
		if got, ok := cfg.Resolve(alias); !ok || got != want {
			t.Errorf("Resolve(%q) = %q,%v want %q", alias, got, ok, want)
		}
	}
	if _, ok := cfg.Resolve("xxx"); ok {
		t.Error("unknown code resolved")
	}
	if !cfg.Pops["pvgm"].ChinaOnly() || cfg.Pops["hkg"].ChinaOnly() || cfg.Pops["fra"].ChinaOnly() {
		t.Error("ChinaOnly classification wrong (partners bitmask)")
	}
	if len(cfg.Pops["fsn"].RelayAddrs()) != 0 {
		t.Error("fsn has no relays in the fixture")
	}
	if got := len(cfg.Typical()); got != 203 {
		t.Errorf("typical pings = %d, want 203", got)
	}
	if portsLabel(cfg.Pops["sto"]) != "27015-27060 / 27015-27140" {
		t.Errorf("sto ports = %q", portsLabel(cfg.Pops["sto"]))
	}
}

func TestParseSDRConfigErrors(t *testing.T) {
	cases := map[string]string{
		"malformed":  `{"pops":`,
		"empty":      ``,
		"no success": `{"success":false,"pops":{"a":{"desc":"x"}}}`,
		"no pops":    `{"success":true,"pops":{}}`,
		"bad relay":  `{"success":true,"pops":{"ams":{"desc":"x","relays":[{"ipv4":"155.133.248.0/24","port_range":[1,2]}]}}}`,
		"ipv6 relay": `{"success":true,"pops":{"ams":{"desc":"x","relays":[{"ipv4":"::1","port_range":[1,2]}]}}}`,
	}
	for name, in := range cases {
		if _, err := ParseSDRConfig([]byte(in)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestParseCMList(t *testing.T) {
	in := `{"response":{"serverlist":[{"endpoint":"cmp1-ams1.steamserver.net:27019","type":"websockets","dc":"ams1"},` +
		`{"endpoint":"155.133.248.38:27017","type":"netfilter","dc":"ams1"}],"success":true}}`
	l, err := ParseCMList([]byte(in))
	if err != nil || len(l) != 2 {
		t.Fatalf("ParseCMList: %v %v", l, err)
	}
	if cmHost(l[0].Endpoint) != "cmp1-ams1.steamserver.net" || cmHost(l[1].Endpoint) != "155.133.248.38" {
		t.Errorf("cmHost wrong: %q %q", cmHost(l[0].Endpoint), cmHost(l[1].Endpoint))
	}
	if _, err := ParseCMList([]byte(`{"response":{"serverlist":[]}}`)); err == nil {
		t.Error("empty CM list must be an error")
	}
	if _, err := ParseCMList([]byte(`nope`)); err == nil {
		t.Error("malformed CM list must be an error")
	}
}

func samples(vals ...float64) []Sample {
	var out []Sample
	for i, v := range vals {
		s := Sample{Seq: i}
		if !math.IsNaN(v) {
			s.OK, s.RTT = true, v
		}
		out = append(out, s)
	}
	return out
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestComputeStats(t *testing.T) {
	nan := math.NaN()
	s := ComputeStats(samples(10, 20, nan, 10, 30))
	if s.Sent != 5 || s.Received != 4 || !near(s.LossPct, 20) {
		t.Fatalf("counts/loss wrong: %+v", s)
	}
	if !near(s.Min, 10) || !near(s.Max, 30) || !near(s.Avg, 17.5) {
		t.Errorf("min/avg/max wrong: %+v", s)
	}
	// sorted 10,10,20,30: p50 = 15, p95 rank 2.85 => 20 + 0.85*10 = 28.5
	if !near(s.P50, 15) || !near(s.P95, 28.5) {
		t.Errorf("percentiles wrong: p50=%v p95=%v", s.P50, s.P95)
	}
	// consecutive received diffs: |20-10|=10, |10-20|=10, |30-10|=20 => mean 13.333
	if !near(s.Jitter, 40.0/3) {
		t.Errorf("MASD jitter = %v", s.Jitter)
	}
	// RFC3550-style: J=10/16=0.625; J+=(10-0.625)/16 => 1.2109375; J+=(20-1.2109375)/16 => 2.38525390625
	if !near(s.JitterRFC3550, 2.38525390625) {
		t.Errorf("RFC3550 jitter = %v", s.JitterRFC3550)
	}
	if !near(s.StdDev, math.Sqrt((56.25+6.25+56.25+156.25)/4)) {
		t.Errorf("stddev = %v", s.StdDev)
	}
}

func TestComputeStatsAllLostIsJSONSafe(t *testing.T) {
	s := ComputeStats(samples(math.NaN(), math.NaN()))
	if s.Valid() || s.LossPct != 100 || !math.IsNaN(s.P50) {
		t.Fatalf("all-lost stats wrong: %+v", s)
	}
	b, err := json.Marshal(s)
	if err != nil || !strings.Contains(string(b), `"lossPct":100`) {
		t.Fatalf("marshal: %s %v", b, err)
	}
	if z := ComputeStats(nil); z.Sent != 0 || z.LossPct != 0 {
		t.Errorf("empty stats: %+v", z)
	}
}

func TestPercentile(t *testing.T) {
	if !math.IsNaN(Percentile(nil, 50)) || Percentile([]float64{7}, 95) != 7 {
		t.Error("edge cases wrong")
	}
	if Percentile([]float64{1, 2, 3, 4, 5}, 100) != 5 || Percentile([]float64{1, 2, 3, 4, 5}, 0) != 1 {
		t.Error("bounds wrong")
	}
}

func TestSparkline(t *testing.T) {
	got := Sparkline([]float64{1, 2, math.NaN(), 3}, 1, 3, 10)
	if got != "▁▅×█" {
		t.Errorf("Sparkline = %q", got)
	}
	if got := Sparkline([]float64{1, 2, 3, 4, 5}, 1, 5, 3); got != "▅▆█" {
		t.Errorf("width truncation keeps newest: %q", got)
	}
	if Sparkline(nil, 0, 1, 5) != "" || Sparkline([]float64{1}, 0, 1, 0) != "" {
		t.Error("empty cases")
	}
	if got := Sparkline([]float64{5, 5}, 5, 5, 4); got != "▁▁" {
		t.Errorf("flat series = %q", got)
	}
	tg := []Target{{Label: "gw", Addr: netip.MustParseAddr("192.168.1.1")}}
	lines := renderPlotFrame(tg, [][]Sample{samples(1, 2, math.NaN())}, 20)
	if len(lines) != 1 || !strings.Contains(lines[0], "lost") || !strings.Contains(lines[0], "×") {
		t.Errorf("frame = %q", lines)
	}
}

func TestHaversine(t *testing.T) {
	// Frankfurt -> Amsterdam is about 360 km.
	d := haversineKm(50.12, 8.68, 52.37, 4.90)
	if d < 340 || d > 380 {
		t.Errorf("distance = %.0f", d)
	}
}

func TestProbeSeriesCountsLossAndStops(t *testing.T) {
	withSys(t, func(e *sysEnv) {
		e.ICMP = &fakePinger{fn: func(dst netip.Addr, _ PingOpts, n int) Reply {
			if dst.String() == "10.0.0.2" {
				return Reply{Err: "timed out"}
			}
			return Reply{OK: true, RTT: time.Duration(n) * time.Millisecond}
		}}
	})
	tg := []Target{{Addr: netip.MustParseAddr("10.0.0.1")}, {Addr: netip.MustParseAddr("10.0.0.2")}}
	rounds := 0
	series := probeSeries(t.Context(), tg, probeConfig{Count: 5, Interval: time.Millisecond, OnRound: func(int, [][]Sample) { rounds++ }})
	if len(series[0]) != 5 || len(series[1]) != 5 || rounds != 5 {
		t.Fatalf("series lens %d %d rounds %d", len(series[0]), len(series[1]), rounds)
	}
	if s := ComputeStats(series[1]); s.LossPct != 100 {
		t.Errorf("unreachable target loss = %v", s.LossPct)
	}
	if s := ComputeStats(series[0]); s.LossPct != 0 {
		t.Errorf("reachable target loss = %v", s.LossPct)
	}
}
