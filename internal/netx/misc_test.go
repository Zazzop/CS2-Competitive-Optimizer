package netx

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

func TestGradeThresholds(t *testing.T) {
	cases := map[float64]string{-3: "A+", 0: "A+", 4.99: "A+", 5: "A", 29.9: "A", 30: "B", 59.99: "B", 60: "C", 199: "C", 200: "D", 399.9: "D", 400: "F", 5000: "F"}
	for in, want := range cases {
		if got := Grade(in); got != want {
			t.Errorf("Grade(%v) = %s want %s", in, got, want)
		}
	}
	if Grade(math.NaN()) != "?" {
		t.Error("NaN grade")
	}
}

func TestAnalyzeBloatUsesWorstPhaseMeans(t *testing.T) {
	idle := samples(20, 22, 24) // mean 22
	down := samples(40, 60, 50) // mean 50 => +28
	up := samples(100, 90, 110) // mean 100 => +78
	d, u, g := analyzeBloat(idle, down, up)
	if !near(d, 28) || !near(u, 78) || g != "C" {
		t.Errorf("got %v %v %s", d, u, g)
	}
	_, _, g = analyzeBloat(idle, samples(math.NaN()), samples(math.NaN()))
	if g != "?" {
		t.Errorf("no loaded samples must give '?', got %s", g)
	}
}

func TestBufferbloatRefusesWithoutConfirmation(t *testing.T) {
	h := &fakeHTTP{bodies: map[string]string{cfSpeedBase: "x"}}
	withSys(t, func(e *sysEnv) { e.HTTP = h })
	tc := testCtx(t, false) // non-interactive, no --yes
	err := runBufferbloat(tc.Ctx, nil)
	if !errors.Is(err, cli.ErrCancelled) {
		t.Fatalf("want ErrCancelled, got %v", err)
	}
	if len(h.reqs) != 0 {
		t.Errorf("no data may be transferred before confirmation: %v", h.reqs)
	}
}

func TestLoadGenBudgetIsHardCap(t *testing.T) {
	big := strings.Repeat("x", 30_000_000)
	h := &fakeHTTP{bodies: map[string]string{"https://speed.test/__down": big}, hdr: http.Header{"Cf-Ray": {"abc-FRA"}}}
	withSys(t, func(e *sysEnv) { e.HTTP = h; e.Sleep = sleepCtx })
	g := &loadGen{base: "https://speed.test", streams: 8, budget: 60_000_000}
	g.run(t.Context(), false)
	if g.reserved.Load() > g.budget {
		t.Errorf("reserved %d > budget %d", g.reserved.Load(), g.budget)
	}
	if !g.exhaust.Load() || len(h.reqs) != 3 { // 25 MB + 25 MB + 10 MB
		t.Errorf("exhaust=%v requests=%d (%v)", g.exhaust.Load(), len(h.reqs), h.reqs)
	}
	if c, _ := g.colo.Load().(string); c != "FRA" {
		t.Errorf("colo = %q", c)
	}
}

func TestWarpTraceAndVerdict(t *testing.T) {
	tr := ParseTrace([]byte("fl=1\nip=1.2.3.4\ncolo=FRA\nwarp=plus\n"))
	if !warpOn(tr) || tr["colo"] != "FRA" {
		t.Errorf("trace %v", tr)
	}
	if warpOn(ParseTrace([]byte("warp=off"))) {
		t.Error("warp=off parsed as on")
	}
	off := ComputeStats(samples(40, 41, 42, 40))
	better := ComputeStats(samples(30, 31, 32, 30))
	worse := ComputeStats(samples(60, 61, math.NaN(), 60))
	same := ComputeStats(samples(41, 40, 42, 41))
	if v := warpVerdict(off, better); !strings.Contains(v, "better") {
		t.Errorf("better: %s", v)
	}
	if v := warpVerdict(off, worse); !strings.Contains(v, "worse") {
		t.Errorf("worse: %s", v)
	}
	if v := warpVerdict(off, same); !strings.Contains(v, "no meaningful") {
		t.Errorf("same: %s", v)
	}
	if v := warpVerdict(off, ComputeStats(samples(math.NaN()))); !strings.Contains(v, "inconclusive") {
		t.Errorf("inconclusive: %s", v)
	}
}

func TestWarpStoreAndCompare(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	withSys(t, func(e *sysEnv) { e.Now = func() time.Time { return now } })
	tc := testCtx(t, false)
	m1 := &WarpMeasurement{Time: now, POP: "fra", WARP: false, Stats: ComputeStats(samples(40, 40))}
	if c := storeAndCompare(tc.Ctx, m1); c.On != nil || !strings.Contains(c.Verdict, "turn WARP on") {
		t.Errorf("first: %+v", c)
	}
	m2 := &WarpMeasurement{Time: now.Add(time.Minute), POP: "fra", WARP: true, Stats: ComputeStats(samples(30, 30))}
	c := storeAndCompare(tc.Ctx, m2)
	if c.Off == nil || c.On == nil || !strings.Contains(c.Verdict, "better") {
		t.Errorf("second: %+v", c)
	}
}

func TestWarpHandlerValidation(t *testing.T) {
	h := warpHandler{}
	ok := &journal.Entry{Before: []byte(`{"connected":false,"cli":"C:\\Program Files\\Cloudflare\\Cloudflare WARP\\warp-cli.exe"}`)}
	if h.Validate(ok) != nil {
		t.Error("valid entry rejected")
	}
	bad := &journal.Entry{Before: []byte(`{"connected":false,"cli":"C:\\Windows\\System32\\cmd.exe"}`)}
	if h.Validate(bad) == nil {
		t.Error("arbitrary executable accepted")
	}
}

func TestTraceHopsAndCompare(t *testing.T) {
	dst := netip.MustParseAddr("155.133.226.68")
	withSys(t, func(e *sysEnv) {
		e.ICMP = &fakePinger{fn: func(d netip.Addr, o PingOpts, _ int) Reply {
			switch o.TTL {
			case 1:
				return Reply{TTLExpired: true, From: netip.MustParseAddr("192.168.1.1"), RTT: time.Millisecond}
			case 2:
				return Reply{Err: "timed out"}
			case 3:
				return Reply{OK: true, From: d, RTT: 40 * time.Millisecond}
			}
			if o.TTL == 0 && d.String() == "192.168.1.1" {
				return Reply{OK: true, From: d, RTT: 2 * time.Millisecond}
			}
			return Reply{OK: true, From: d, RTT: 41 * time.Millisecond}
		}}
	})
	hops, reached := traceHops(t.Context(), dst, 30, 3, time.Second, nil)
	if !reached || len(hops) != 3 {
		t.Fatalf("reached=%v hops=%d", reached, len(hops))
	}
	if hops[0].Addr != "192.168.1.1" || hops[1].Addr != "" || hops[1].LossPct != 100 || hops[2].Addr != dst.String() || hops[2].AvgMs != 40 {
		t.Errorf("hops %+v", hops)
	}
	pp := pathpingHops(t.Context(), hops, 4, 0, time.Second, nil)
	if pp[0].Mode != "echo" || pp[0].Sent != 4 || pp[0].AvgMs != 2 || pp[1].Mode != "ttl" || pp[2].AvgMs != 41 {
		t.Errorf("pathping %+v", pp)
	}
	old := RouteResult{Hops: hops}
	cur := RouteResult{Hops: pp}
	d := CompareRoutes(old, cur)
	if len(d) != 3 || !near(d[2].DeltaMs, 1) || d[0].Changed {
		t.Errorf("diff %+v", d)
	}
}

func TestResetPreviewAndNonReversibleRevert(t *testing.T) {
	withSys(t, nil)
	tc := testCtx(t, false)
	if err := runReset(tc.Ctx, []string{"--winsock"}); err != nil {
		t.Fatal(err)
	}
	if len(callsContaining(tc, "netsh")) != 0 {
		t.Fatal("preview ran netsh")
	}
	if err := runReset(tc.Ctx, nil); !errors.Is(err, cli.ErrUsage) {
		t.Errorf("no action must be a usage error: %v", err)
	}
	h := resetHandler{}
	for action, wantErr := range map[string]bool{"winsock": true, "ip": true, "dns": false, "dhcp": false} {
		e := &journal.Entry{Before: []byte(`{"action":"` + action + `"}`)}
		if h.Validate(e) != nil {
			t.Errorf("%s rejected", action)
		}
		if err := h.Revert(t.Context(), journal.Env{}, e); (err != nil) != wantErr {
			t.Errorf("%s revert err=%v", action, err)
		}
	}
	if h.Validate(&journal.Entry{Before: []byte(`{"action":"format c:"}`)}) == nil {
		t.Error("unknown action accepted")
	}
}

func TestResetIPBacksUpFirst(t *testing.T) {
	withSys(t, nil)
	tc := testCtx(t, true)
	tc.Runner.Responses["ps:Get-NetIPAddress"] = core.FakeResponse{Out: `{"Addresses":[]}`}
	tc.Runner.Responses["netsh.exe *"] = core.FakeResponse{}
	if err := runReset(tc.Ctx, []string{"--ip"}); err != nil {
		t.Fatal(err)
	}
	ss := lastSession(t, tc)
	var b ResetAction
	_ = json.Unmarshal(ss.Entries[0].Before, &b)
	if data, err := os.ReadFile(b.Backup); err != nil || !strings.Contains(string(data), "Addresses") {
		t.Fatalf("backup missing: %v", err)
	}
	if c := callsContaining(tc, "netsh.exe int ip reset"); len(c) != 1 {
		t.Errorf("reset calls %v", tc.Runner.Calls)
	}
	// Backup failure => refuse.
	tc2 := testCtx(t, true)
	tc2.Runner.Responses["netsh.exe *"] = core.FakeResponse{}
	if err := runReset(tc2.Ctx, []string{"--ip"}); err == nil || len(callsContaining(tc2, "netsh")) != 0 {
		t.Errorf("reset without backup must be refused: %v", err)
	}
}

func TestAnalysisFindings(t *testing.T) {
	q := 40
	rssi := int32(-75)
	an := Analysis{
		Adapter:  &Adapter{Name: "Wi-Fi", Description: "Intel AX201", Medium: 9, Hardware: true, OperStatus: 1, FullDuplex: true},
		Physical: true, Kind: "wifi",
		WiFi:    &WLANInfo{Connected: true, SignalQuality: q, RSSIdBm: &rssi, Channel: 6},
		Gateway: &Stats{Sent: 20, Received: 19, LossPct: 5, P95: 30, P50: 3},
	}
	ids := map[string]advice.Finding{}
	for _, f := range analysisFindings(an) {
		ids[f.ID] = f
		if f.Module != module {
			t.Errorf("finding %s without module", f.ID)
		}
	}
	for _, want := range []string{"net-wifi", "net-wifi-signal", "net-wifi-24", "net-gw-latency"} {
		if _, ok := ids[want]; !ok {
			t.Errorf("missing %s in %v", want, ids)
		}
	}
	if ids["net-wifi"].Class != advice.ClassProven {
		t.Error("Ethernet recommendation must be class A")
	}
	eth := Analysis{Adapter: &Adapter{Name: "VPN", Description: "Fortinet SSL VPN", Medium: 14, RxBps: 100e6, FullDuplex: false}, Kind: "ethernet",
		NICProps: []NICProperty{{Keyword: "*SpeedDuplex", Value: "0", Valid: []string{"0", "6"}}}}
	ids = map[string]advice.Finding{}
	for _, f := range analysisFindings(eth) {
		ids[f.ID] = f
	}
	for _, want := range []string{"net-virtual-route", "net-link-slow", "net-half-duplex"} {
		if _, ok := ids[want]; !ok {
			t.Errorf("missing %s", want)
		}
	}
	if fs := analysisFindings(Analysis{}); len(fs) != 1 || fs[0].ID != "net-no-route" {
		t.Errorf("no adapter: %+v", fs)
	}
}

func TestAdapterClassification(t *testing.T) {
	var list []Adapter
	if err := core.DecodeJSONList([]byte(adaptersJSON), &list); err != nil {
		t.Fatal(err)
	}
	if !list[0].IsPhysical() || list[0].Kind() != "ethernet" || list[0].LinkLabel() != "1.0 Gbps" {
		t.Errorf("ethernet: %+v", list[0])
	}
	if list[1].IsPhysical() {
		t.Error("Fortinet VPN classified as physical")
	}
	wd := Adapter{Description: "Microsoft Wi-Fi Direct Virtual Adapter", Hardware: true, Medium: 9}
	if wd.IsPhysical() {
		t.Error("Wi-Fi Direct classified as physical")
	}
}

func TestPingCommandJSONAndPOPTarget(t *testing.T) {
	withSys(t, func(e *sysEnv) {
		e.HTTP = &fakeHTTP{bodies: map[string]string{sdrConfigURL: string(fixture(t))}}
		e.ICMP = &fakePinger{fn: func(d netip.Addr, _ PingOpts, n int) Reply {
			if d.String() == "155.133.248.37" {
				return Reply{OK: true, RTT: 20 * time.Millisecond}
			}
			return Reply{OK: true, RTT: 50 * time.Millisecond}
		}}
	})
	tc := testCtx(t, false)
	tc.SetJSON(true)
	if err := runPing(tc.Ctx, []string{"--targets", "gateway,cloudflare", "--pop", "ams", "--count", "3", "--no-dns"}); err != nil {
		t.Fatal(err)
	}
	var res PingResult
	if err := json.Unmarshal(tc.Stdout.Bytes(), &res); err != nil {
		t.Fatalf("json: %v\n%s", err, tc.Stdout.String())
	}
	if len(res.Targets) != 3 || res.Targets[2].POP != "ams" || res.Targets[2].Addr.String() != "155.133.248.37" {
		t.Fatalf("targets %+v", res.Targets)
	}
	if res.Targets[2].Stats.Sent != 3 || !strings.Contains(res.Note, "net_print_sdr_ping_times") {
		t.Errorf("stats/note wrong: %+v", res.Targets[2])
	}
	h, rows := res.CSV()
	if len(h) != len(rows[0]) || len(rows) != 3 {
		t.Error("CSV shape")
	}
	if err := runPing(tc.Ctx, []string{"--pop", "fsn", "--count", "1"}); err == nil || !strings.Contains(err.Error(), "no relays") {
		t.Errorf("relay-less POP must explain itself: %v", err)
	}
}

func TestServersOfflineCacheAndSort(t *testing.T) {
	withSys(t, func(e *sysEnv) {
		e.HTTP = &fakeHTTP{bodies: map[string]string{sdrConfigURL: string(fixture(t))}}
		e.ICMP = &fakePinger{fn: func(d netip.Addr, _ PingOpts, _ int) Reply {
			if strings.HasPrefix(d.String(), "155.133.226.") || strings.HasPrefix(d.String(), "162.254.197.") {
				return Reply{OK: true, RTT: 10 * time.Millisecond}
			}
			return Reply{Err: "timed out"}
		}}
	})
	tc := testCtx(t, false)
	tc.SetJSON(true)
	if err := runServers(tc.Ctx, []string{"--count", "2", "--geo=false"}); err != nil {
		t.Fatal(err)
	}
	var res ServersResult
	if err := json.Unmarshal(tc.Stdout.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Rows[0].Code != "fra" || !res.Source.Fresh {
		t.Errorf("first row %s fresh=%v", res.Rows[0].Code, res.Source.Fresh)
	}
	for _, r := range res.Rows {
		if r.China || r.Relays == 0 {
			t.Errorf("China/relay-less POP listed by default: %s", r.Code)
		}
	}
	// Offline: network gone, cache used.
	sys.HTTP = &fakeHTTP{bodies: map[string]string{}}
	tc.Stdout.Reset()
	if err := runServers(tc.Ctx, []string{"--offline", "--count", "0", "--all", "--china"}); err != nil {
		t.Fatal(err)
	}
	res = ServersResult{}
	_ = json.Unmarshal(tc.Stdout.Bytes(), &res)
	if len(res.Rows) != 54 || res.Source.Fresh {
		t.Errorf("offline rows %d fresh %v", len(res.Rows), res.Source.Fresh)
	}
	// loadSDR falls back to the cache when the fetch fails.
	cfg, src, err := loadSDR(tc.Ctx, true)
	if err != nil || cfg == nil || src.Fresh || !strings.Contains(src.Note, "offline") {
		t.Errorf("fallback: %v %+v", err, src)
	}
	if _, _, err := loadSDR(tc.Ctx, false); err == nil {
		t.Error("blocker path (no cache) must fail when offline")
	}
}
