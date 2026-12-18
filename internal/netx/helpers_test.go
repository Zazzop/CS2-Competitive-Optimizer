package netx

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

// fakePinger answers via a function.
type fakePinger struct {
	mu    sync.Mutex
	calls int
	fn    func(dst netip.Addr, o PingOpts, n int) Reply
}

func (f *fakePinger) Ping(_ context.Context, dst netip.Addr, o PingOpts) Reply {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.mu.Unlock()
	return f.fn(dst, o, n)
}

type fakeRoute struct {
	r   Route
	err error
}

func (f fakeRoute) BestRoute(netip.Addr) (Route, error) { return f.r, f.err }

type fakeWLAN struct{ list []WLANInfo }

func (f fakeWLAN) Interfaces() ([]WLANInfo, error) { return f.list, nil }

// fakeHTTP serves canned bodies by URL prefix; records requests.
type fakeHTTP struct {
	mu     sync.Mutex
	bodies map[string]string
	hdr    http.Header
	reqs   []string
}

func (f *fakeHTTP) Do(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Method+" "+r.URL.String())
	f.mu.Unlock()
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
	}
	for k, v := range f.bodies {
		if strings.HasPrefix(r.URL.String(), k) {
			h := http.Header{}
			for hk, hv := range f.hdr {
				h[hk] = hv
			}
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(v))}, nil
		}
	}
	return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
}

type fakeDNS struct {
	fn func(server netip.Addr, name string) (DNSAnswer, error)
}

func (f fakeDNS) Query(_ context.Context, s netip.Addr, n string, _ time.Duration) (DNSAnswer, error) {
	return f.fn(s, n)
}

// withSys installs a fully fake environment for the duration of a test.
func withSys(t *testing.T, mod func(e *sysEnv)) *sysEnv {
	t.Helper()
	old := sys
	e := sysEnv{
		ICMP:  &fakePinger{fn: func(netip.Addr, PingOpts, int) Reply { return Reply{OK: true, RTT: 10 * time.Millisecond} }},
		Route: fakeRoute{r: Route{IfIndex: 4, NextHop: netip.MustParseAddr("192.168.1.1")}},
		WLAN:  fakeWLAN{},
		HTTP:  &fakeHTTP{bodies: map[string]string{}},
		DNS: fakeDNS{fn: func(netip.Addr, string) (DNSAnswer, error) {
			return DNSAnswer{RTT: 5 * time.Millisecond}, nil
		}},
		LookupIP: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil
		},
		Now:      time.Now,
		Sleep:    func(ctx context.Context, d time.Duration) error { return ctx.Err() },
		Stat:     func(string) error { return os.ErrNotExist },
		Getenv:   func(string) string { return "" },
		Terminal: func(*cli.Ctx) bool { return false },
	}
	if mod != nil {
		mod(&e)
	}
	sys = e
	t.Cleanup(func() { sys = old })
	return &sys
}

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "sdrconfig.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func fixtureCfg(t *testing.T) *SDRConfig {
	t.Helper()
	cfg, err := ParseSDRConfig(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// testCtx returns an isolated context; elevated/apply/yes as requested.
func testCtx(t *testing.T, apply bool) *cli.TestCtx {
	t.Helper()
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = apply, apply, apply
	tc.Runner.Responses["icacls.exe *"] = core.FakeResponse{}
	return tc
}

// lastSession loads the only journal session of a test context.
func lastSession(t *testing.T, tc *cli.TestCtx) *journal.Session {
	t.Helper()
	st, err := tc.Journal()
	if err != nil {
		t.Fatal(err)
	}
	ss, err := st.Sessions()
	if err != nil || len(ss) != 1 {
		t.Fatalf("expected one session, got %d (%v)", len(ss), err)
	}
	return ss[0]
}

// callsContaining returns runner calls containing s.
func callsContaining(tc *cli.TestCtx, s string) []string {
	var out []string
	for _, c := range tc.Runner.Calls {
		if strings.Contains(c, s) {
			out = append(out, c)
		}
	}
	return out
}

const adaptersJSON = `[{"Name":"Ethernet","InterfaceDescription":"Realtek PCIe GbE Family Controller","ifIndex":4,"InterfaceGuid":"{11111111-2222-3333-4444-555555555555}",` +
	`"OperStatus":1,"MediaState":1,"RxBps":1000000000,"TxBps":1000000000,"FullDuplex":true,"Medium":14,"HardwareInterface":true,"Virtual":false,` +
	`"PnPDeviceID":"PCI\\VEN_10EC&DEV_8168&SUBSYS_00000000&REV_15\\4&1234&0&00E4","DriverProvider":"Realtek","DriverVersionString":"10.1"},` +
	`{"Name":"VPN","InterfaceDescription":"Fortinet SSL VPN Virtual Ethernet Adapter","ifIndex":13,"InterfaceGuid":"{AAAAAAAA-2222-3333-4444-555555555555}",` +
	`"OperStatus":1,"MediaState":1,"RxBps":100000000000,"TxBps":100000000000,"FullDuplex":true,"Medium":14,"HardwareInterface":false,"Virtual":true,` +
	`"PnPDeviceID":"ROOT\\NET\\0000","DriverProvider":"Fortinet","DriverVersionString":"1"}]`
