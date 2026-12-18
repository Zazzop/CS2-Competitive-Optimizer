// Package netx implements the `network` command group: latency/jitter/loss
// probes, the CS2 SDR server list ("server plotter"), live latency plots,
// native traceroute/pathping, a Waveform-style bufferbloat test, DNS
// benchmarking and switching, Cloudflare WARP comparison, the relay
// "server blocker", NIC analysis/tuning and network resets.
//
// Research and sources: docs/research/network.md. Everything that touches
// the OS goes through small interfaces (sysEnv) so the logic is unit-tested
// with fakes; nothing in tests changes this PC.
package netx

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const module = "network"

// Source URLs referenced by findings.
const (
	srcResearch = "docs/research/network.md"
	srcSDR      = "https://partner.steamgames.com/doc/features/multiplayer/steamdatagramrelay"
	srcNICTune  = "https://learn.microsoft.com/en-us/windows-server/networking/technologies/network-subsystem/net-sub-performance-tuning-nics"
	srcKeywords = "https://learn.microsoft.com/en-us/windows-hardware/drivers/network/enumeration-keywords"
	srcPowerKW  = "https://learn.microsoft.com/en-us/windows-hardware/drivers/network/standardized-inf-keywords-for-power-management"
	srcBloat    = "https://www.bufferbloat.net/projects/bloat/wiki/What_can_I_do_about_Bufferbloat/"
)

// honestPingNote is printed after every relay latency measurement.
const honestPingNote = "ICMP latency to Valve relays is an estimate: CS2 measures relays with its own UDP SDR probes. " +
	"For ground truth run `net_print_sdr_ping_times` in the CS2 console (it prints ping to every SDR POP and the selected route)."

// Pinger sends one ICMP echo. Implemented with IcmpSendEcho2 (no admin).
type Pinger interface {
	Ping(ctx context.Context, dst netip.Addr, opt PingOpts) Reply
}

// PingOpts controls one echo request.
type PingOpts struct {
	TTL     int           // 0 = system default
	Timeout time.Duration // per request
	Size    int           // payload bytes
}

// Reply is the outcome of one echo request.
type Reply struct {
	OK         bool          // echo reply from the destination
	TTLExpired bool          // an intermediate hop answered (traceroute)
	From       netip.Addr    // responder
	RTT        time.Duration // wall-clock round trip measured around the API call
	APIRTTms   uint32        // RoundTripTime reported by Windows (whole ms)
	Status     uint32        // IP_STATUS code (0 = success)
	Err        string        `json:",omitempty"`
}

// Route is the best route Windows would use for a destination.
type Route struct {
	IfIndex uint32     `json:"ifIndex"`
	NextHop netip.Addr `json:"nextHop"` // unspecified when on-link
	Source  netip.Addr `json:"source"`
}

// RouteFinder wraps GetBestRoute2.
type RouteFinder interface {
	BestRoute(dst netip.Addr) (Route, error)
}

// WLANReader reads Wi-Fi connection attributes via wlanapi.dll.
type WLANReader interface {
	Interfaces() ([]WLANInfo, error)
}

// HTTPDoer is satisfied by *http.Client.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// DNSClient sends one raw DNS query to a specific server.
type DNSClient interface {
	Query(ctx context.Context, server netip.Addr, name string, timeout time.Duration) (DNSAnswer, error)
}

// sysEnv bundles every OS dependency of this package.
type sysEnv struct {
	ICMP     Pinger
	Route    RouteFinder
	WLAN     WLANReader
	HTTP     HTTPDoer
	DNS      DNSClient
	LookupIP func(ctx context.Context, host string) ([]netip.Addr, error)
	Now      func() time.Time
	Sleep    func(ctx context.Context, d time.Duration) error
	Stat     func(path string) error
	Getenv   func(string) string
	// Terminal reports whether live redraw (ANSI) is possible on c.UI.Out.
	Terminal func(c *cli.Ctx) bool
}

var sys = defaultEnv()

func defaultEnv() sysEnv {
	return sysEnv{
		ICMP:  newWinPinger(),
		Route: winRoute{},
		WLAN:  winWLAN{},
		HTTP:  &http.Client{Timeout: 60 * time.Second},
		DNS:   udpDNS{},
		LookupIP: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		},
		Now:   time.Now,
		Sleep: sleepCtx,
		Stat: func(p string) error {
			_, err := os.Stat(p)
			return err
		},
		Getenv: os.Getenv,
		Terminal: func(c *cli.Ctx) bool {
			f, ok := c.UI.Out.(*os.File)
			return ok && core.IsTerminal(f) && !c.Opts.JSON && !c.UI.Quiet
		},
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// userAgent identifies the tool honestly to remote services.
func userAgent() string { return "CS2-Competitive-Optimizer/" + core.Version + " (cs2opt)" }

// Commands returns the network command group.
func Commands() []*cli.Command {
	return []*cli.Command{
		{Path: "network analyze", Summary: "Adapter, link, Wi-Fi, gateway, DNS, WARP, blocker and NIC analysis with A–E findings", Run: runAnalyze},
		{Path: "network ping", Summary: "ICMP latency/jitter/loss to gateway, 1.1.1.1 and Valve SDR POPs (+DNS time)", Run: runPing,
			Usage: "Targets: gateway, cloudflare, google, pop:<code>, an IPv4 address or a host name.\n" + honestPingNote},
		{Path: "network servers", Summary: "CS2 server plotter: every SDR POP with relays, latency, loss and jitter", Run: runServers},
		{Path: "network plot", Summary: "Live latency graph (sparklines) for several targets, CSV export of samples", Run: runPlot},
		{Path: "network route", Summary: "Native traceroute / pathping (per-hop RTT and loss) to a POP or host", Run: runRoute},
		{Path: "network bufferbloat", Summary: "Latency under load (Waveform-style grade) using Cloudflare speed endpoints", Run: runBufferbloat},
		{Path: "network dns test", Summary: "Benchmark current, Cloudflare, Google and Quad9 resolvers (cached + cache-busting)", Run: runDNSTest},
		{Path: "network dns set", Summary: "Set DNS servers of one adapter (journaled; DNS does not change in-match ping)", Mutates: true, Run: runDNSSet},
		{Path: "network warp", Summary: "Cloudflare WARP detection and honest before/after latency comparison", Run: runWarp},
		{Path: "network blocker list", Summary: "Server blocker: POPs, relay counts and active CS2OPT-Block rules", Run: runBlockerList},
		{Path: "network blocker block", Summary: "Block exact relay IPs of chosen POPs (outbound UDP firewall rules)", Mutates: true, Run: runBlockerBlock},
		{Path: "network blocker unblock", Summary: "Remove CS2OPT-Block rules (one POP or --all)", Mutates: true, Run: runBlockerUnblock},
		{Path: "network nic", Summary: "NIC advanced properties by RegistryKeyword with evidence classes", Run: runNIC},
		{Path: "network nic tune", Summary: "Latency profile: EEE/green ethernet off, power saving off (+opt-in interrupt moderation)", Mutates: true, Run: runNICTune},
		{Path: "network reset", Summary: "Repair actions: DNS cache flush, DHCP renew, adapter restart, winsock/IP reset", Mutates: true, Run: runReset},
	}
}

func init() {
	journal.Register(kindDNS, dnsHandler{})
	journal.Register(kindFirewall, fwHandler{})
	journal.Register(kindNIC, nicHandler{})
	journal.Register(kindReset, resetHandler{})
	journal.Register(kindWarp, warpHandler{})
	advice.Register(advice.Check{Name: "network-adapter", Module: module, Run: checkAdapter})
	advice.Register(advice.Check{Name: "network-latency", Module: module, Slow: true, Run: checkLatency})
}

// ---------------------------------------------------------------- helpers

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func fmtMS(v float64) string {
	switch {
	case v != v: // NaN
		return "-"
	case v < 10:
		return fmt.Sprintf("%.1f", v)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// psQuote quotes s as a PowerShell single-quoted literal.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func parseAddr(s string) (netip.Addr, error) { return netip.ParseAddr(strings.TrimSpace(s)) }

// defaultRoute returns the route used for Internet traffic (towards 1.1.1.1).
func defaultRoute() (Route, error) {
	return sys.Route.BestRoute(netip.MustParseAddr("1.1.1.1"))
}
