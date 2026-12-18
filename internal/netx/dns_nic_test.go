package netx

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const testGUID = "{11111111-2222-3333-4444-555555555555}"

func TestDNSMessage(t *testing.T) {
	q, err := buildQuery(0xBEEF, "api.steampowered.com.")
	if err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint16(q[0:]) != 0xBEEF || binary.BigEndian.Uint16(q[2:]) != 0x0100 || binary.BigEndian.Uint16(q[4:]) != 1 {
		t.Errorf("header wrong: % x", q[:12])
	}
	if string(q[12:16]) != "\x03api" || !strings.HasSuffix(string(q), "\x03com\x00\x00\x01\x00\x01") {
		t.Errorf("question wrong: %q", q[12:])
	}
	for _, bad := range []string{"", "a..b", strings.Repeat("x", 64) + ".com"} {
		if _, err := buildQuery(1, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	reply := append([]byte(nil), q...)
	binary.BigEndian.PutUint16(reply[2:], 0x8183) // QR, RD, RA, NXDOMAIN
	binary.BigEndian.PutUint16(reply[6:], 0)
	a, err := parseReply(reply, 0xBEEF)
	if err != nil || a.RCode != 3 {
		t.Errorf("parse: %+v %v", a, err)
	}
	if _, err := parseReply(reply, 1); err == nil {
		t.Error("ID mismatch accepted")
	}
	if _, err := parseReply(q, 0xBEEF); err == nil {
		t.Error("query (QR=0) accepted as reply")
	}
	if _, err := parseReply(q[:5], 0xBEEF); err == nil {
		t.Error("short packet accepted")
	}
}

func TestBenchmarkDNSRanksAndCountsFailures(t *testing.T) {
	withSys(t, func(e *sysEnv) {
		e.DNS = fakeDNS{fn: func(s netip.Addr, name string) (DNSAnswer, error) {
			switch s.String() {
			case "9.9.9.9":
				return DNSAnswer{}, errors.New("timeout")
			case "8.8.8.8":
				return DNSAnswer{RTT: 30e6}, nil
			}
			if strings.HasSuffix(name, ".example.com") {
				return DNSAnswer{RTT: 50e6, RCode: 3}, nil // NXDOMAIN counts as success
			}
			return DNSAnswer{RTT: 5e6}, nil
		}}
	})
	rows := benchmarkDNS(t.Context(), []dnsJob{{"quad9", netip.MustParseAddr("9.9.9.9")}, {"google", netip.MustParseAddr("8.8.8.8")}, {"cloudflare", netip.MustParseAddr("1.1.1.1")}}, 2, 0)
	if rows[0].Provider != "cloudflare" || rows[1].Provider != "google" || rows[2].Provider != "quad9" {
		t.Fatalf("ranking: %v %v %v", rows[0].Provider, rows[1].Provider, rows[2].Provider)
	}
	if rows[0].SuccessPct != 100 || rows[2].SuccessPct != 0 || rows[2].Errors != 10 {
		t.Errorf("success: %+v / %+v", rows[0], rows[2])
	}
	if rows[0].Uncached.P50 != 50 || rows[0].Cached.P50 != 5 {
		t.Errorf("cached/uncached split wrong: %v %v", rows[0].Cached.P50, rows[0].Uncached.P50)
	}
}

func dnsTestCtx(t *testing.T, apply bool, static string) *cli.TestCtx {
	tc := testCtx(t, apply)
	tc.Runner.Responses["ps:Get-NetAdapter | Select-Object Name"] = core.FakeResponse{Out: adaptersJSON}
	tc.Runner.Responses["ps:Get-DnsClientServerAddress"] = core.FakeResponse{Out: `[{"InterfaceIndex":4,"Family":2,"Servers":"192.168.1.1"}]`}
	tc.Runner.Responses["ps:Clear-DnsClientCache"] = core.FakeResponse{}
	tc.Runner.Responses["netsh.exe *"] = core.FakeResponse{}
	if static != "" {
		_ = tc.FReg.Set("HKLM", dnsRegPath("ipv4", testGUID), "NameServer", core.String(static))
	}
	return tc
}

func TestDNSSetPreviewApplyRollback(t *testing.T) {
	withSys(t, nil)
	tc := dnsTestCtx(t, false, "")
	if err := runDNSSet(tc.Ctx, []string{"--provider", "cloudflare"}); err != nil {
		t.Fatal(err)
	}
	if len(callsContaining(tc, "netsh")) != 0 {
		t.Fatal("preview must not run netsh")
	}
	tc = dnsTestCtx(t, true, "")
	if err := runDNSSet(tc.Ctx, []string{"--provider", "cloudflare"}); err != nil {
		t.Fatal(err)
	}
	set := callsContaining(tc, "netsh")
	want := []string{
		"netsh.exe interface ipv4 set dnsservers name=4 source=static address=1.1.1.1 register=primary validate=no",
		"netsh.exe interface ipv4 add dnsservers name=4 address=1.0.0.1 index=2 validate=no",
	}
	if strings.Join(set, "|") != strings.Join(want, "|") {
		t.Fatalf("apply calls:\n%v", set)
	}
	ss := lastSession(t, tc)
	n := len(tc.Runner.Calls)
	for _, r := range ss.Rollback(tc) {
		if !r.OK {
			t.Fatalf("rollback: %+v", r)
		}
	}
	if undo := tc.Runner.Calls[n:]; len(undo) != 1 || undo[0] != "netsh.exe interface ipv4 set dnsservers name=4 source=dhcp" {
		t.Errorf("rollback must restore DHCP: %v", undo)
	}
}

func TestDNSSetRestoresPreviousStaticAndNoOp(t *testing.T) {
	withSys(t, nil)
	tc := dnsTestCtx(t, true, "10.0.0.53,10.0.0.54")
	if err := runDNSSet(tc.Ctx, []string{"--provider", "auto"}); err != nil {
		t.Fatal(err)
	}
	if c := callsContaining(tc, "netsh"); len(c) != 1 || !strings.Contains(c[0], "source=dhcp") {
		t.Fatalf("apply: %v", c)
	}
	ss := lastSession(t, tc)
	n := len(tc.Runner.Calls)
	ss.Rollback(tc)
	undo := strings.Join(tc.Runner.Calls[n:], "|")
	if !strings.Contains(undo, "address=10.0.0.53") || !strings.Contains(undo, "address=10.0.0.54 index=2") {
		t.Errorf("previous static servers not restored: %s", undo)
	}
	// No-op: already Cloudflare.
	tc = dnsTestCtx(t, true, "1.1.1.1 1.0.0.1")
	if err := runDNSSet(tc.Ctx, []string{"--provider", "cloudflare"}); err != nil {
		t.Fatal(err)
	}
	if len(callsContaining(tc, "netsh")) != 0 {
		t.Error("no-op must not run netsh")
	}
}

func TestDNSSetRefusesVirtualAdapterAndBadInput(t *testing.T) {
	withSys(t, func(e *sysEnv) { e.Route = fakeRoute{r: Route{IfIndex: 13}} })
	tc := dnsTestCtx(t, true, "")
	if err := runDNSSet(tc.Ctx, []string{"--provider", "google"}); err == nil || !strings.Contains(err.Error(), "virtual") {
		t.Fatalf("virtual adapter must be refused: %v", err)
	}
	if err := runDNSSet(tc.Ctx, []string{"--provider", "evil"}); !errors.Is(err, cli.ErrUsage) {
		t.Errorf("bad provider: %v", err)
	}
	h := dnsHandler{}
	bad := &journal.Entry{Before: []byte(`{"ifIndex":4,"guid":"` + strings.ReplaceAll(testGUID, `"`, "") + `","family":"ipv4","static":["1.1.1.1 & calc"]}`),
		After: []byte(`{"ifIndex":4,"guid":"` + testGUID + `","family":"ipv4","static":[]}`)}
	if h.Validate(bad) == nil {
		t.Error("journal must reject non-IP DNS entries")
	}
}

// ---------------------------------------------------------------- NIC

func rawProps() []rawProp {
	return []rawProp{
		{Keyword: "*EEE", Value: "1", Valid: []string{"0", "1"}},
		{Keyword: "GreenEthernet", Value: "1", Valid: []string{"0", "1"}},
		{Keyword: "PowerSavingMode", Value: "1", Valid: []string{"2", "1"}}, // 0 not valid: must be skipped
		{Keyword: "*InterruptModeration", Value: "1", Valid: []string{"0", "1"}},
		{Keyword: "*SpeedDuplex", Value: "4", Valid: []string{"0", "1", "2", "3", "4", "5", "6"}},
		{Keyword: "*RSS", Value: "0", Valid: []string{"0", "1"}},
		{Keyword: "*SelectiveSuspend", Value: "0"},
		{Keyword: "DriverDesc", Value: "x"},
	}
}

func TestNICFindings(t *testing.T) {
	a := Adapter{Name: "Ethernet", GUID: testGUID}
	fs := propFindings(a, classifyProps(rawProps()))
	ids := map[string]advice.Finding{}
	for _, f := range fs {
		ids[f.ID] = f
	}
	if f, ok := ids["nic-eee"]; !ok || f.Class != advice.ClassHardware || !strings.Contains(f.Current, "*EEE=1") || strings.Contains(f.Current, "PowerSavingMode") {
		t.Errorf("EEE finding wrong: %+v", f)
	}
	if f, ok := ids["nic-forced-speed"]; !ok || f.Class != advice.ClassRegression {
		t.Errorf("forced speed finding missing: %+v", ids)
	}
	if _, ok := ids["nic-rss-off"]; !ok {
		t.Error("RSS off finding missing")
	}
	if _, ok := ids["nic-selective-suspend"]; ok {
		t.Error("selective suspend already 0 must not be reported")
	}
}

func TestBuildNICTune(t *testing.T) {
	a := Adapter{Name: "Ethernet", GUID: testGUID, Description: "Realtek", PnPDeviceID: `PCI\VEN_10EC&DEV_8168\4&1&0`}
	props := classifyProps(rawProps())
	pairs, skipped := buildNICTune(a, props, nil, false)
	var kws []string
	for _, p := range pairs {
		kws = append(kws, p[0].Keyword+":"+p[0].Value+">"+p[1].Value)
	}
	if strings.Join(kws, ",") != "*EEE:1>0,GreenEthernet:1>0" {
		t.Errorf("pairs = %v", kws)
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "PowerSavingMode") {
		t.Errorf("skipped = %v", skipped)
	}
	on := true
	pairs, _ = buildNICTune(a, props, &on, true)
	has := map[string]bool{}
	for _, p := range pairs {
		has[p[0].Keyword] = true
	}
	if !has["*InterruptModeration"] || !has[powerKeyword] {
		t.Errorf("IM (opt-in) or power pair missing: %v", has)
	}
	// Already optimal => no-op.
	opt := classifyProps([]rawProp{{Keyword: "*EEE", Value: "0", Valid: []string{"0", "1"}}})
	off := false
	if p, _ := buildNICTune(a, opt, &off, true); len(p) != 0 {
		t.Errorf("optimal adapter must produce no changes: %v", p)
	}
}

func TestNICStateValidation(t *testing.T) {
	ok := NICState{GUID: testGUID, Keyword: "*EEE", Value: "0"}
	if ok.validate() != nil {
		t.Fatal("valid state rejected")
	}
	for _, s := range []NICState{
		{GUID: "bad", Keyword: "*EEE", Value: "0"},
		{GUID: testGUID, Keyword: "*RSS", Value: "0"},   // report-only keyword
		{GUID: testGUID, Keyword: "*EEE", Value: "0;x"}, // injection
		{GUID: testGUID, Keyword: powerKeyword, Value: "maybe", PnP: "PCI\\X"},
	} {
		if s.validate() == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}

func nicTestCtx(t *testing.T, apply bool) *cli.TestCtx {
	tc := testCtx(t, apply)
	tc.Runner.Responses["ps:Get-NetAdapter | Select-Object Name"] = core.FakeResponse{Out: adaptersJSON}
	tc.Runner.Responses["ps:Get-NetAdapterAdvancedProperty"] = core.FakeResponse{Out: `[{"Keyword":"*EEE","Value":"1","Display":"Enerji Verimli Ethernet","DisplayValue":"Etkin","Valid":["0","1"]}]`}
	tc.Runner.Responses["ps:MSPower_DeviceEnable"] = core.FakeResponse{Out: `[{"InstanceName":"PCI\\VEN_10EC&DEV_8168&SUBSYS_00000000&REV_15\\4&1234&0&00E4_0","Enable":true}]`}
	tc.Runner.Responses["ps:Set-NetAdapterAdvancedProperty"] = core.FakeResponse{}
	tc.Runner.Responses["ps:Restart-NetAdapter"] = core.FakeResponse{}
	return tc
}

func TestNICTunePreviewApplyRollback(t *testing.T) {
	withSys(t, nil)
	tc := nicTestCtx(t, false)
	if err := runNICTune(tc.Ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(callsContaining(tc, "Set-NetAdapterAdvancedProperty")) != 0 || len(callsContaining(tc, "Set-CimInstance")) != 0 {
		t.Fatal("preview changed something")
	}
	tc = nicTestCtx(t, true)
	if err := runNICTune(tc.Ctx, nil); err != nil {
		t.Fatal(err)
	}
	set := callsContaining(tc, "Set-NetAdapterAdvancedProperty")
	if len(set) != 1 || !strings.Contains(set[0], "-RegistryKeyword '*EEE' -RegistryValue '0' -NoRestart") {
		t.Fatalf("apply: %v", set)
	}
	if len(callsContaining(tc, "Set-CimInstance -Property @{Enable=$false}")) != 1 {
		t.Error("power management not disabled")
	}
	if len(callsContaining(tc, "Restart-NetAdapter")) != 1 {
		t.Error("adapter not restarted once")
	}
	ss := lastSession(t, tc)
	n := len(tc.Runner.Calls)
	for _, r := range ss.Rollback(tc) {
		if !r.OK {
			t.Fatalf("rollback: %+v", r)
		}
	}
	undo := strings.Join(tc.Runner.Calls[n:], "|")
	if !strings.Contains(undo, "-RegistryKeyword '*EEE' -RegistryValue '1'") || !strings.Contains(undo, "Enable=$true") {
		t.Errorf("rollback did not restore exact previous values: %s", undo)
	}
}

func TestWLANConnectionParse(t *testing.T) {
	b := make([]byte, 604)
	binary.LittleEndian.PutUint32(b[0:], 1)
	binary.LittleEndian.PutUint32(b[520:], 4)
	copy(b[524:], "home")
	copy(b[560:], []byte{0xaa, 0xbb, 0xcc, 0x01, 0x02, 0x03})
	binary.LittleEndian.PutUint32(b[568:], 10)
	binary.LittleEndian.PutUint32(b[576:], 64)
	binary.LittleEndian.PutUint32(b[580:], 1201000)
	binary.LittleEndian.PutUint32(b[584:], 960000)
	var w WLANInfo
	w.applyConnection(b)
	if !w.Connected || w.SSID != "home" || w.BSSID != "aa:bb:cc:01:02:03" || w.SignalQuality != 64 || w.RxRateMbps != 1201 || w.TxRateMbps != 960 || !strings.Contains(w.Radio, "ax") {
		t.Errorf("parsed %+v", w)
	}
	if approxDBm(64) != -68 {
		t.Errorf("approxDBm(64) = %d", approxDBm(64))
	}
	info := make([]byte, wlanInterfaceInfoSize)
	copy(info[0:16], []byte{0x3e, 0x79, 0x69, 0xe4, 0xb9, 0x3b, 0x64, 0x40, 0xba, 0x25, 0x1a, 0x00, 0x36, 0xfe, 0x6e, 0xe8})
	copy(info[16:], []byte{'W', 0, 'i', 0})
	binary.LittleEndian.PutUint32(info[528:], 1)
	got := parseWLANInterfaceInfo(info)
	if got.GUID != "{E469793E-3BB9-4064-BA25-1A0036FE6EE8}" || got.Description != "Wi" || !got.Connected {
		t.Errorf("interface info %+v", got)
	}
}
