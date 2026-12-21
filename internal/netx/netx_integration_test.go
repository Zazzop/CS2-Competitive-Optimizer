//go:build integration

package netx

// Read-only live checks against this PC and the Internet. They never
// change anything: no --apply, not elevated, real runner/registry used only
// for reads. Run: go test -tags integration ./internal/netx/ -run Live -v

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

func liveCtx(t *testing.T) *cli.TestCtx {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Run = core.ExecRunner{Timeout: 90 * time.Second}
	tc.Reg = core.WinRegistry{}
	tc.Elevated, tc.Opts.Apply = false, false
	return tc
}

func TestLiveICMPRouteWLAN(t *testing.T) {
	r := sys.ICMP.Ping(t.Context(), netip.MustParseAddr("1.1.1.1"), PingOpts{Timeout: 2 * time.Second})
	t.Logf("1.1.1.1: %+v", r)
	if !r.OK || r.RTT <= 0 {
		t.Errorf("ICMP to 1.1.1.1 failed: %+v", r)
	}
	h := sys.ICMP.Ping(t.Context(), netip.MustParseAddr("1.1.1.1"), PingOpts{TTL: 1, Timeout: 2 * time.Second})
	t.Logf("TTL=1: %+v", h)
	if !h.TTLExpired || !h.From.IsValid() {
		t.Errorf("TTL=1 probe did not report the first hop: %+v", h)
	}
	rt, err := defaultRoute()
	t.Logf("route %+v err %v", rt, err)
	if err != nil || rt.IfIndex == 0 {
		t.Errorf("GetBestRoute2: %+v %v", rt, err)
	}
	ws, err := sys.WLAN.Interfaces()
	t.Logf("wlan %+v err %v", ws, err)
}

func TestLiveSDRAndCM(t *testing.T) {
	tc := liveCtx(t)
	cfg, src, err := loadSDR(tc.Ctx, false)
	if err != nil || !src.Fresh || len(cfg.RelayCodes()) < 20 {
		t.Fatalf("SDR: %v %+v", err, src)
	}
	cm, err := fetchCMAddrs(t.Context())
	if err != nil || len(cm) < 5 {
		t.Fatalf("CM: %v (%d)", err, len(cm))
	}
	for _, k := range cfg.RelayCodes() {
		for _, a := range cfg.Pops[k].RelayAddrs() {
			if host, ok := cm[a]; ok {
				t.Logf("relay %s of %s is also CM %s (blocker would skip it)", a, k, host)
			}
		}
	}
	a, err := sys.DNS.Query(t.Context(), netip.MustParseAddr("1.1.1.1"), "api.steampowered.com", 3*time.Second)
	t.Logf("raw DNS: %+v %v", a, err)
	if err != nil || a.RCode != 0 || a.Answers == 0 {
		t.Errorf("raw DNS query failed: %+v %v", a, err)
	}
	tr, err := fetchTrace(t.Context())
	t.Logf("trace warp=%s colo=%s err=%v", tr["warp"], tr["colo"], err)
}

func TestLiveLoadGenSmall(t *testing.T) {
	g := &loadGen{base: cfSpeedBase, streams: 1, budget: 1_000_000}
	g.run(t.Context(), false)
	t.Logf("downloaded %d bytes, colo %v", g.used.Load(), g.colo.Load())
	if g.used.Load() != 1_000_000 {
		t.Errorf("used %d", g.used.Load())
	}
}

func TestLiveCommands(t *testing.T) {
	cases := [][]string{
		{"analyze"},
		{"ping", "--count", "3", "--best", "1"},
		{"servers", "--count", "1"},
		{"route", "pop:fra", "--max-hops", "4", "--probes", "1", "--timeout", "500ms"},
		{"dns", "test", "--rounds", "1"},
		{"nic"},
		{"blocker", "list"},
		{"warp"},
	}
	cmds := map[string]*cli.Command{}
	for _, c := range Commands() {
		cmds[c.Path] = c
	}
	for _, cs := range cases {
		tc := liveCtx(t)
		tc.SetJSON(true)
		path, args := "network "+cs[0], cs[1:]
		if cs[0] == "dns" || cs[0] == "blocker" {
			path, args = "network "+cs[0]+" "+cs[1], cs[2:]
		}
		start := time.Now()
		err := cmds[path].Run(tc.Ctx, args)
		out := tc.Stdout.String()
		t.Logf("%s (%s): err=%v\n%s\nstderr: %s", path, time.Since(start).Round(time.Millisecond), err, truncate(out, 2500), truncate(tc.Stderr.String(), 600))
		if err != nil {
			t.Errorf("%s failed: %v", path, err)
			continue
		}
		var v any
		if json.Unmarshal([]byte(out), &v) != nil {
			t.Errorf("%s: invalid JSON", path)
		}
		if strings.Contains(out, "NaN") {
			t.Errorf("%s: NaN in output", path)
		}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func TestLiveHumanRendering(t *testing.T) {
	for _, run := range []struct {
		f    func(*cli.Ctx, []string) error
		args []string
	}{
		{runAnalyze, []string{"--quick"}},
		{runPing, []string{"--count", "3", "--pop", "fra,ams", "--targets", "gateway"}},
		{runPlot, []string{"--duration", "2s", "--targets", "cloudflare", "--pop", "fra"}},
		{runServers, []string{"--count", "1"}},
		{runNICTune, nil}, // preview only: not elevated, no --apply
		{runDNSSet, []string{"--provider", "cloudflare"}},
	} {
		tc := liveCtx(t)
		err := run.f(tc.Ctx, run.args)
		t.Logf("args %v err=%v\n%s\n%s", run.args, err, truncate(tc.Stdout.String(), 3000), truncate(tc.Stderr.String(), 800))
	}
}

func TestLiveSnapshot(t *testing.T) {
	tc := liveCtx(t)
	an := collect(tc.Ctx, false)
	if an.Adapter == nil || len(an.Errors) != 0 {
		t.Fatalf("adapter %+v, errors %q", an.Adapter, an.Errors)
	}
	// The combined answer must say the same as the single commands.
	eff, err := effectiveDNS(tc.Ctx, an.Adapter.IfIndex)
	if err != nil || strings.Join(effectiveV4(eff), ",") != strings.Join(an.DNSEffective, ",") {
		t.Errorf("dns %v (%v), snapshot %v", effectiveV4(eff), err, an.DNSEffective)
	}
	props, err := readNICProps(tc.Ctx, an.Adapter.IfIndex)
	if err != nil || len(props) != len(an.NICProps) {
		t.Errorf("%d properties (%v), snapshot %d", len(props), err, len(an.NICProps))
	}
}
