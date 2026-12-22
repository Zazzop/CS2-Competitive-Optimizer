package netx

import (
	"fmt"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
)

// Analysis is everything `network analyze` collected.
type Analysis struct {
	Route        *Route           `json:"route,omitempty"`
	Adapter      *Adapter         `json:"adapter,omitempty"`
	Physical     bool             `json:"physical"`
	Kind         string           `json:"kind,omitempty"`
	WiFi         *WLANInfo        `json:"wifi,omitempty"`
	Gateway      *Stats           `json:"gatewayLatency,omitempty"`
	DNSStatic    []string         `json:"dnsStatic,omitempty"`
	DNSEffective []string         `json:"dnsEffective,omitempty"`
	DNSKnown     bool             `json:"dnsKnown"`
	WARP         *bool            `json:"warp,omitempty"`
	BlockRules   []existingRule   `json:"blockerRules,omitempty"`
	FirewallOff  []string         `json:"firewallProfilesOff,omitempty"`
	NICProps     []NICProperty    `json:"nicProperties,omitempty"`
	PowerOff     *bool            `json:"allowTurnOff,omitempty"`
	Others       []Adapter        `json:"otherUpAdapters,omitempty"`
	Findings     []advice.Finding `json:"findings"`
	Errors       []string         `json:"errors,omitempty"`
}

// collect gathers the analysis. probes=false skips anything that sends
// packets (gateway ping, WARP trace) — used by the quick advice check.
func collect(c *cli.Ctx, probes bool) Analysis {
	var an Analysis
	fail := func(what string, err error) { an.Errors = append(an.Errors, what+": "+err.Error()) }
	rt, err := defaultRoute()
	if err != nil {
		fail("default route", err)
	} else {
		an.Route = &rt
	}
	var idx uint32
	if an.Route != nil {
		idx = an.Route.IfIndex
	}
	snap, err := readSnapshot(c, idx)
	if err != nil {
		fail("adapters", err)
	}
	get := func(name, what string, v any) bool {
		if err != nil {
			return false // already reported once for the whole query
		}
		perr := snap.part(name, v)
		if perr != nil && what != "" {
			fail(what, perr)
		}
		return perr == nil
	}
	var list []Adapter
	get("adapters", "adapters", &list)
	if an.Route != nil {
		if a, ok := findAdapter(list, an.Route.IfIndex); ok {
			an.Adapter = &a
			an.Physical = a.IsPhysical()
			an.Kind = a.Kind()
		}
	}
	for _, a := range list {
		if a.Up() && (an.Adapter == nil || a.IfIndex != an.Adapter.IfIndex) {
			an.Others = append(an.Others, a)
		}
	}
	if a := an.Adapter; a != nil {
		if a.Kind() == "wifi" {
			if ws, err := sys.WLAN.Interfaces(); err != nil {
				fail("wlan", err)
			} else {
				for _, w := range ws {
					if strings.EqualFold(w.GUID, a.GUID) {
						w := w
						an.WiFi = &w
					}
				}
			}
		}
		if reGUID.MatchString(a.GUID) {
			if st, err := readStaticDNS(c.Reg, "ipv4", a.GUID); err != nil {
				fail("dns registry", err)
			} else {
				an.DNSStatic, an.DNSKnown = st, true
			}
		}
		var eff []dnsServerEntry
		if get("dns", "", &eff) {
			an.DNSEffective = effectiveV4(eff)
		}
		var props []rawProp
		if get("props", "nic properties", &props) {
			an.NICProps = classifyProps(props)
		}
		var pw []powerState
		if get("power", "", &pw) {
			an.PowerOff = allowTurnOff(pw)
		}
	}
	var rules []existingRule
	if get("rules", "firewall rules", &rules) {
		if an.BlockRules = validRules(rules); len(an.BlockRules) > 0 {
			var ps []fwProfile
			if get("profiles", "", &ps) {
				an.FirewallOff = profilesOff(ps)
			}
		}
	}
	if probes {
		if an.Route != nil && an.Route.NextHop.Is4() {
			series := probeSeries(c, []Target{{Addr: an.Route.NextHop}}, probeConfig{Count: 20, Interval: 100 * time.Millisecond, Opts: PingOpts{Timeout: time.Second}})
			st := ComputeStats(series[0])
			an.Gateway = &st
		}
		if t, err := fetchTrace(c); err == nil {
			on := warpOn(t)
			an.WARP = &on
		}
	}
	an.Findings = analysisFindings(an)
	advice.Rank(an.Findings)
	return an
}

// analysisFindings is pure: it turns collected facts into findings.
func analysisFindings(an Analysis) []advice.Finding {
	var fs []advice.Finding
	add := func(f advice.Finding) { f.Module = module; fs = append(fs, f) }
	a := an.Adapter
	if a == nil {
		add(advice.Finding{ID: "net-no-route", Title: "No default route / adapter found", Severity: advice.Warning, Detail: strings.Join(an.Errors, "; ")})
		return fs
	}
	if !an.Physical {
		add(advice.Finding{ID: "net-virtual-route", Title: "Internet traffic leaves through a virtual/VPN adapter", Severity: advice.Info, Class: advice.ClassNeutral,
			Current: a.Description, Detail: "Latency figures include the tunnel. A VPN adds a hop to every CS2 packet; disconnect it for matches unless it is intentional (e.g. WARP test).",
			Sources: []string{srcResearch}})
	}
	switch an.Kind {
	case "wifi":
		add(advice.Finding{ID: "net-wifi", Title: "Playing over Wi-Fi", Severity: advice.Suggest, Class: advice.ClassProven, Current: "Wi-Fi", Expected: "Ethernet cable",
			Detail: "Wi-Fi adds contention, retransmissions and background-scan spikes. A cable removes them; this is the single most reliable network improvement.", Sources: []string{srcResearch}})
		if w := an.WiFi; w != nil && w.Connected {
			dbm := approxDBm(w.SignalQuality)
			if w.RSSIdBm != nil {
				dbm = int(*w.RSSIdBm)
			}
			if w.SignalQuality < 70 || dbm < -67 {
				add(advice.Finding{ID: "net-wifi-signal", Title: "Weak Wi-Fi signal", Severity: advice.Warning, Class: advice.ClassHardware,
					Current: fmt.Sprintf("%d%% (~%d dBm)", w.SignalQuality, dbm), Expected: ">= 70% / > -67 dBm",
					Detail: "Move closer to the access point, use 5/6 GHz, or use Ethernet."})
			}
			if w.Channel > 0 && w.Channel <= 14 {
				add(advice.Finding{ID: "net-wifi-24", Title: "Connected on 2.4 GHz", Severity: advice.Suggest, Class: advice.ClassHardware,
					Current: fmt.Sprintf("channel %d", w.Channel), Expected: "5 GHz or 6 GHz", Detail: "2.4 GHz is more congested and slower."})
			}
		}
	case "ethernet":
		sp := max(a.RxBps, a.TxBps)
		if sp > 0 && sp < 1_000_000_000 && supportsGigabit(an.NICProps) {
			add(advice.Finding{ID: "net-link-slow", Title: "Ethernet link below 1 Gbps on a gigabit NIC", Severity: advice.Warning, Class: advice.ClassProven,
				Current: a.LinkLabel(), Expected: "1 Gbps", Detail: "Usually a damaged/old cable (only 2 pairs) or a 100 Mbps switch port. Check cable and port."})
		}
		if sp > 0 && !a.FullDuplex {
			add(advice.Finding{ID: "net-half-duplex", Title: "Link is half duplex", Severity: advice.Warning, Class: advice.ClassProven,
				Current: "half duplex", Expected: "full duplex", Detail: "Half duplex causes collisions and loss; usually a duplex mismatch from forced speed settings."})
		}
	}
	if g := an.Gateway; g != nil && g.Sent > 0 {
		lim := 5.0
		if an.Kind == "wifi" {
			lim = 20
		}
		switch {
		case !g.Valid():
			add(advice.Finding{ID: "net-gw-noreply", Title: "Router does not answer ping", Severity: advice.Info, Class: advice.ClassNeutral,
				Detail: "Some routers drop ICMP to themselves; not necessarily a problem."})
		case g.LossPct > 0 || g.P95 > lim:
			add(advice.Finding{ID: "net-gw-latency", Title: "Unstable latency to your own router", Severity: advice.Warning, Class: advice.ClassProven,
				Current: fmt.Sprintf("p95 %s ms, loss %.0f%%", fmtMS(g.P95), g.LossPct), Expected: fmt.Sprintf("p95 < %.0f ms, no loss", lim),
				Detail: "Problems inside your home network affect every packet. Check Wi-Fi/cable, other devices downloading, router load.", Fix: "cs2opt network plot --targets gateway"})
		default:
			add(advice.Finding{ID: "net-gw-ok", Title: "Latency to router is stable", Severity: advice.OK, Class: advice.ClassProven,
				Current: fmt.Sprintf("p50 %s ms, p95 %s ms", fmtMS(g.P50), fmtMS(g.P95))})
		}
	}
	fs = append(fs, tagModule(propFindings(*a, an.NICProps))...)
	if an.PowerOff != nil && *an.PowerOff && an.Physical {
		add(powerFinding(*a))
	}
	if an.DNSKnown && len(an.DNSStatic) > 0 {
		add(advice.Finding{ID: "net-dns-static", Title: "Static DNS servers configured", Severity: advice.Info, Class: advice.ClassNeutral,
			Current: strings.Join(an.DNSStatic, ", "), Detail: dnsNote, Fix: "cs2opt network dns test"})
	}
	if an.WARP != nil && *an.WARP {
		add(advice.Finding{ID: "net-warp-on", Title: "Cloudflare WARP is active", Severity: advice.Info, Class: advice.ClassExperimental,
			Detail: warpNote, Fix: "cs2opt network warp --compare --pop <your POP>"})
	}
	if len(an.BlockRules) > 0 {
		var pops []string
		for _, r := range an.BlockRules {
			pops = append(pops, r.POP())
		}
		f := advice.Finding{ID: "net-blocker-active", Title: "Server blocker rules are active", Severity: advice.Info, Class: advice.ClassExperimental,
			Current: strings.Join(pops, ", "), Detail: "Matchmaking avoids these POPs; this can lengthen queues. Remove with the fix command if matches fail to confirm.",
			Fix: "cs2opt network blocker unblock --all --apply"}
		if len(an.FirewallOff) > 0 {
			f.Severity = advice.Warning
			f.Detail = "Windows Firewall is off for " + strings.Join(an.FirewallOff, ", ") + ": the blocker rules have no effect there."
		}
		add(f)
	}
	return fs
}

func tagModule(fs []advice.Finding) []advice.Finding {
	for i := range fs {
		fs[i].Module = module
	}
	return fs
}

func supportsGigabit(props []NICProperty) bool {
	for _, p := range props {
		if strings.EqualFold(p.Keyword, "*SpeedDuplex") {
			for _, v := range p.Valid {
				if v == "6" || v == "1000" || v == "7" {
					return true
				}
			}
		}
	}
	return false
}

func runAnalyze(c *cli.Ctx, args []string) error {
	fs := c.Flags("network analyze", "Read-only: default-route adapter, link, Wi-Fi, gateway latency, DNS, WARP, blocker rules, NIC properties.")
	quick := fs.Bool("quick", false, "skip probes (no gateway ping, no WARP trace request)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	sp := c.UI.Spin("analysing network")
	an := collect(c, !*quick)
	sp.Stop()
	return c.Emit(an, func() { renderAnalysis(c, an) })
}

func renderAnalysis(c *cli.Ctx, an Analysis) {
	c.UI.Header("Network analysis")
	var kv [][2]string
	if a := an.Adapter; a != nil {
		phys := "physical"
		if !an.Physical {
			phys = c.UI.Yellow("virtual / VPN / tunnel")
		}
		kv = append(kv, [2]string{"Adapter", fmt.Sprintf("%s — %s (ifIndex %d, %s)", a.Name, a.Description, a.IfIndex, phys)},
			[2]string{"Medium / link", fmt.Sprintf("%s, %s, full duplex %v", an.Kind, a.LinkLabel(), a.FullDuplex)},
			[2]string{"Driver", strings.TrimSpace(a.DriverVendor + " " + a.DriverVersion)})
	}
	if an.Route != nil {
		gw := "on-link"
		if an.Route.NextHop.IsValid() {
			gw = an.Route.NextHop.String()
		}
		kv = append(kv, [2]string{"Gateway", gw})
	}
	if g := an.Gateway; g != nil && g.Valid() {
		kv = append(kv, [2]string{"Gateway latency", fmt.Sprintf("p50 %s / p95 %s / max %s ms, jitter %s, loss %.0f%%", fmtMS(g.P50), fmtMS(g.P95), fmtMS(g.Max), fmtMS(g.Jitter), g.LossPct)})
	}
	if w := an.WiFi; w != nil {
		s := "disconnected"
		if w.Connected {
			s = fmt.Sprintf("%s, %s, signal %d%%", w.SSID, w.Radio, w.SignalQuality)
			if w.RSSIdBm != nil {
				s += fmt.Sprintf(" (%d dBm)", *w.RSSIdBm)
			}
			if w.Channel > 0 {
				s += fmt.Sprintf(", channel %d %s", w.Channel, w.Band())
			}
			s += fmt.Sprintf(", rx/tx %.0f/%.0f Mbps", w.RxRateMbps, w.TxRateMbps)
		}
		kv = append(kv, [2]string{"Wi-Fi", s})
	}
	if an.DNSKnown {
		mode := "automatic (DHCP)"
		if len(an.DNSStatic) > 0 {
			mode = "static " + strings.Join(an.DNSStatic, ", ")
		}
		if len(an.DNSEffective) > 0 {
			mode += " — in use: " + strings.Join(an.DNSEffective, ", ")
		}
		kv = append(kv, [2]string{"DNS (IPv4)", mode})
	}
	if an.WARP != nil {
		kv = append(kv, [2]string{"Cloudflare WARP", onOff(*an.WARP)})
	}
	kv = append(kv, [2]string{"Blocker rules", fmt.Sprint(len(an.BlockRules))})
	if len(an.Others) > 0 {
		var names []string
		for _, o := range an.Others {
			names = append(names, o.Description)
		}
		kv = append(kv, [2]string{"Other active adapters", strings.Join(names, "; ")})
	}
	c.UI.KV(kv)
	c.UI.Header("Findings")
	advice.Render(c, an.Findings, true)
	for _, e := range an.Errors {
		c.UI.Warn("%s", e)
	}
}

// ---------------------------------------------------------------- advice checks

func checkAdapter(c *cli.Ctx) ([]advice.Finding, error) {
	an := collect(c, false)
	return an.Findings, nil
}

func checkLatency(c *cli.Ctx) ([]advice.Finding, error) {
	var fs []advice.Finding
	r := &targetResolver{c: c}
	targets, err := r.resolve("cloudflare")
	if err != nil {
		return nil, err
	}
	if gw, err := r.resolve("gateway"); err == nil {
		targets = append(gw, targets...)
	}
	series := probeSeries(c, targets, probeConfig{Count: 20, Interval: 100 * time.Millisecond, Opts: PingOpts{Timeout: time.Second}})
	for i, t := range targets {
		st := ComputeStats(series[i])
		f := advice.Finding{ID: "net-latency-" + t.Label, Module: module, Title: "Latency to " + t.Label + " (" + t.Addr.String() + ")",
			Current: fmt.Sprintf("p50 %s ms, p95 %s ms, jitter %s ms, loss %.0f%%", fmtMS(st.P50), fmtMS(st.P95), fmtMS(st.Jitter), st.LossPct),
			Class:   advice.ClassProven, Severity: advice.OK, Fix: "cs2opt network ping --best 3"}
		switch {
		case !st.Valid():
			f.Severity, f.Detail = advice.Warning, "no replies"
		case st.LossPct >= 5 || st.Jitter > 10:
			f.Severity, f.Detail = advice.Warning, "loss or jitter this high is felt in game; run 'cs2opt network bufferbloat' and check Wi-Fi/cable"
		case st.LossPct > 0 || st.Jitter > 3:
			f.Severity = advice.Suggest
			f.Detail = "some loss/jitter; watch it with 'cs2opt network plot'"
		}
		fs = append(fs, f)
	}
	return fs, nil
}
