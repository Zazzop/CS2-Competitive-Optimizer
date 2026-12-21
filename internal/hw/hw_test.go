package hw

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Real capture from the research laptop (Quadro T1000 + Intel UHD, i7-10750H,
// one SODIMM, Turkish locale 041f).
func TestParseLaptopFixture(t *testing.T) {
	in, err := Parse(loadFixture(t, "detect-laptop-t1000.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !in.OS.Windows11 || in.OS.Build != 26300 || in.OS.Locale != "041f" {
		t.Errorf("os = %+v", in.OS)
	}
	if !in.Laptop {
		t.Error("expected laptop (chassis 10, PCSystemType 2)")
	}
	if in.CPU.Vendor != "Intel" || in.CPU.Cores != 6 || in.CPU.Threads != 12 || in.CPU.X3D {
		t.Errorf("cpu = %+v", in.CPU)
	}
	if len(in.GPUs) != 2 {
		t.Fatalf("gpus = %d", len(in.GPUs))
	}
	nv := in.GPUs[0]
	if nv.Vendor != VendorNVIDIA || nv.Integrated || nv.VendorVersion != "621.47" || nv.VRAMBytes != 4294967296 {
		t.Errorf("nvidia gpu = %+v", nv)
	}
	if !in.GPUs[1].Integrated || in.GPUs[1].Vendor != VendorIntel {
		t.Errorf("intel gpu = %+v", in.GPUs[1])
	}
	if !in.Hybrid {
		t.Error("expected hybrid graphics")
	}
	if g := in.PrimaryGPU(); g == nil || g.Vendor != VendorNVIDIA {
		t.Errorf("primary gpu = %+v", g)
	}
	m := in.Memory
	if m.Type != "DDR4" || m.Count != 1 || m.Channels != 1 || m.SpeedMTs != 3200 || m.ConfigMTs != 2933 || !m.SODIMM {
		t.Errorf("memory = %+v", m)
	}
	// The naive Speed>Configured rule would say "XMP off"; laptop SODIMM must not nag.
	if m.XMP != "not-applicable" {
		t.Errorf("xmp = %s (%s)", m.XMP, m.XMPNote)
	}
	if m.DIMMs[0].Channel != "A" {
		t.Errorf("channel = %q", m.DIMMs[0].Channel)
	}
}

func TestParseEmptyAndMalformed(t *testing.T) {
	if _, err := Parse([]byte("")); err == nil {
		t.Error("empty output must error")
	}
	if _, err := Parse([]byte("{not json")); err == nil {
		t.Error("malformed output must error")
	}
}

func TestNVIDIAVersion(t *testing.T) {
	cases := map[string]string{
		"32.0.16.2147": "621.47",
		"31.0.15.5222": "552.22",
		"32.0.15.6094": "560.94",
		"30.0.14.9649": "496.49",
		"garbage":      "",
		"1.2.3":        "",
	}
	for in, want := range cases {
		if got := NVIDIAVersion(in); got != want {
			t.Errorf("NVIDIAVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAnalyzeCPUX3D(t *testing.T) {
	c := AnalyzeCPU("AMD Ryzen 7 5700X3D 8-Core Processor", "AuthenticAMD", 8, 16, 3000, 98304)
	if !c.X3D || c.DualCCDX3D || c.Vendor != "AMD" || c.MaxMemMTs != 3200 || c.MaxMemType != "DDR4" || c.L3MB != 96 {
		t.Errorf("5700X3D = %+v", c)
	}
	d := AnalyzeCPU("AMD Ryzen 9 7950X3D 16-Core Processor", "AuthenticAMD", 16, 32, 4200, 131072)
	if !d.X3D || !d.DualCCDX3D || d.MaxMemMTs != 5200 || !strings.Contains(d.Note, "Game Mode") {
		t.Errorf("7950X3D = %+v", d)
	}
	e := AnalyzeCPU("AMD Ryzen 9 9950X3D 16-Core Processor", "AuthenticAMD", 16, 32, 4300, 131072)
	if !e.DualCCDX3D || e.MaxMemMTs != 5600 {
		t.Errorf("9950X3D = %+v", e)
	}
	f := AnalyzeCPU("AMD Ryzen 7 9800X3D 8-Core Processor", "AuthenticAMD", 8, 16, 4700, 98304)
	if !f.X3D || f.DualCCDX3D {
		t.Errorf("9800X3D = %+v", f)
	}
}

func TestOfficialMaxMemory(t *testing.T) {
	cases := []struct {
		name string
		mts  int
		typ  string
	}{
		{"AMD Ryzen 7 5800X3D 8-Core Processor", 3200, "DDR4"},
		{"AMD Ryzen 5 3600 6-Core Processor", 3200, "DDR4"},
		{"AMD Ryzen 7 7800X3D 8-Core Processor", 5200, "DDR5"},
		{"AMD Ryzen 5 9600X 6-Core Processor", 5600, "DDR5"},
		{"AMD Ryzen 7 7840HS w/ Radeon 780M Graphics", 0, ""},
		{"Intel(R) Core(TM) i7-10750H CPU @ 2.60GHz", 2933, "DDR4"},
		{"Intel(R) Core(TM) i5-10400F CPU @ 2.90GHz", 2666, "DDR4"},
		{"13th Gen Intel(R) Core(TM) i7-13700K", 5600, "DDR5"},
		{"12th Gen Intel(R) Core(TM) i5-12600K", 4800, "DDR5"},
		{"Intel(R) Core(TM) Ultra 7 265K", 6400, "DDR5"},
		{"Intel(R) Core(TM) Ultra 7 155H", 0, ""},
		{"Some Unknown CPU", 0, ""},
	}
	for _, c := range cases {
		mts, typ := OfficialMaxMemory(c.name)
		if mts != c.mts || typ != c.typ {
			t.Errorf("%s = %d %s, want %d %s", c.name, mts, typ, c.mts, c.typ)
		}
	}
}

func dimm(loc string, rated, conf, typ int) DIMM {
	return DIMM{Locator: loc, Capacity: 16 << 30, SpeedMTs: rated, ConfigMTs: conf, SMBIOSType: typ, FormFactor: 8, Channel: channelOf(loc, "")}
}

func TestAnalyzeMemoryXMP(t *testing.T) {
	zen3 := AnalyzeCPU("AMD Ryzen 7 5700X3D 8-Core Processor", "AMD", 8, 16, 3000, 98304)
	zen5 := AnalyzeCPU("AMD Ryzen 7 9700X 8-Core Processor", "AMD", 8, 16, 3800, 32768)
	cases := []struct {
		name  string
		dimms []DIMM
		cpu   CPU
		xmp   string
		ch    int
	}{
		{"zen3 3600 on", []DIMM{dimm("DIMM 1", 2133, 3600, 26), dimm("DIMM 2", 2133, 3600, 26)}, zen3, "likely-on", 2},
		{"zen3 2133 off (speed==configured JEDEC base)", []DIMM{dimm("P0 CHANNEL A", 2133, 2133, 26), dimm("P0 CHANNEL B", 2133, 2133, 26)}, zen3, "likely-off", 2},
		{"zen3 rated 3600 running 2666", []DIMM{dimm("A2", 3600, 2666, 26), dimm("B2", 3600, 2666, 26)}, zen3, "likely-off", 2},
		{"zen5 EXPO 6000 above 5600", []DIMM{dimm("DIMM_A2", 4800, 6000, 34), dimm("DIMM_B2", 4800, 6000, 34)}, zen5, "likely-on", 2},
		{"zen5 4800 default", []DIMM{dimm("DIMM_A2", 4800, 4800, 34), dimm("DIMM_B2", 4800, 4800, 34)}, zen5, "likely-off", 2},
		{"zen3 rated 3600 at 3200 = platform limit", []DIMM{dimm("A2", 3600, 3200, 26), dimm("B2", 3600, 3200, 26)}, zen3, "platform-limit", 2},
		{"same channel letters", []DIMM{dimm("ChannelA-DIMM0", 3200, 3200, 26), dimm("ChannelA-DIMM1", 3200, 3200, 26)}, zen3, "unknown", 1},
	}
	for _, c := range cases {
		m := AnalyzeMemory(c.dimms, c.cpu, false)
		if m.XMP != c.xmp || m.Channels != c.ch {
			t.Errorf("%s: xmp=%s channels=%d (%s | %s)", c.name, m.XMP, m.Channels, m.XMPNote, m.ChannelNote)
		}
		if !strings.Contains(m.XMPNote, "heuristic") {
			t.Errorf("%s: XMP note must be labelled heuristic: %s", c.name, m.XMPNote)
		}
	}
	if m := AnalyzeMemory(nil, zen3, false); m.Count != 0 || m.XMP != "unknown" {
		t.Errorf("empty = %+v", m)
	}
}

func TestChannelOf(t *testing.T) {
	cases := map[string]string{"ChannelA-DIMM0": "A", "P0 CHANNEL B": "B", "DIMM_B2": "B", "A1": "A", "DIMM 1": "", "Controller0-ChannelB-DIMM1": "B"}
	for loc, want := range cases {
		if got := channelOf(loc, ""); got != want {
			t.Errorf("channelOf(%q) = %q want %q", loc, got, want)
		}
	}
	if got := channelOf("DIMM 1", "BANK 0"); got != "" {
		t.Errorf("bank fallback = %q", got)
	}
}

func TestAnalyzeFindings(t *testing.T) {
	in, err := Parse(loadFixture(t, "detect-laptop-t1000.json"))
	if err != nil {
		t.Fatal(err)
	}
	ms := true
	in.ModernStandby = &ms
	ids := map[string]bool{}
	for _, f := range Analyze(in) {
		ids[f.ID] = true
		if f.Module != module {
			t.Errorf("finding %s module %q", f.ID, f.Module)
		}
	}
	for _, want := range []string{"hw.ram.single-channel", "hw.gpu.hybrid", "hw.power.modern-standby"} {
		if !ids[want] {
			t.Errorf("missing finding %s (got %v)", want, ids)
		}
	}
}

func TestDetectWithFakeRunnerAndBanner(t *testing.T) {
	ResetCache()
	defer ResetCache()
	old := modernStandby
	modernStandby = func() (bool, error) { return false, nil }
	defer func() { modernStandby = old }()
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Runner.Responses["ps:Win32_PhysicalMemory"] = core.FakeResponse{Out: string(loadFixture(t, "detect-laptop-t1000.json"))}
	in, err := Detect(tc.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	if in.ModernStandby == nil || *in.ModernStandby {
		t.Error("modern standby should be false from fake")
	}
	// Second call is cached: no new runner call.
	n := len(tc.Runner.Calls)
	if _, err := Detect(tc.Ctx); err != nil || len(tc.Runner.Calls) != n {
		t.Errorf("expected cached result, calls %d -> %d", n, len(tc.Runner.Calls))
	}
	b := Banner(tc.Ctx)
	if len(b) != 4 || b[0][0] != "System" || !strings.Contains(b[2][1], "Quadro T1000") || !strings.Contains(b[3][1], "single channel") {
		t.Errorf("banner = %v", b)
	}
	// Disk cache is used by a fresh process (simulated by ResetCache).
	ResetCache()
	tc.Runner.Responses = map[string]core.FakeResponse{}
	if b := Banner(tc.Ctx); !strings.Contains(b[1][1], "i7-10750H") {
		t.Errorf("banner from disk cache = %v", b)
	}
}

func TestDetectFailure(t *testing.T) {
	ResetCache()
	defer ResetCache()
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Runner.Responses["ps:Win32_PhysicalMemory"] = core.FakeResponse{Err: errors.New("WMI broken")}
	if _, err := Detect(tc.Ctx); err == nil || !strings.Contains(err.Error(), "CIM") {
		t.Errorf("err = %v", err)
	}
	if b := Banner(tc.Ctx); !strings.Contains(b[0][1], "unavailable") {
		t.Errorf("banner on failure = %v", b)
	}
}

func TestAnalyzeCommandJSON(t *testing.T) {
	ResetCache()
	defer ResetCache()
	old := modernStandby
	modernStandby = func() (bool, error) { return true, nil }
	defer func() { modernStandby = old }()
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.SetJSON(true)
	tc.Runner.Responses["ps:Win32_PhysicalMemory"] = core.FakeResponse{Out: string(loadFixture(t, "detect-laptop-t1000.json"))}
	if err := runAnalyze(tc.Ctx, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tc.Stdout.String(), `"hybridGraphics": true`) || !strings.Contains(tc.Stdout.String(), "hw.power.modern-standby") {
		t.Errorf("json output = %s", tc.Stdout.String())
	}
}

func TestGPUsFromDXGIAndClassKey(t *testing.T) {
	ResetCache()
	defer ResetCache()
	oldEnum, oldMS := EnumDisplayAdapters, modernStandby
	defer func() { EnumDisplayAdapters, modernStandby = oldEnum, oldMS }()
	modernStandby = func() (bool, error) { return false, errors.New("n/a") }
	EnumDisplayAdapters = func() ([]DisplayDevice, error) {
		return []DisplayDevice{
			{Name: "NVIDIA GeForce RTX 3070", VendorID: 0x10DE, DeviceID: 0x2484, SubSysID: 0x146B10DE, VRAM: 8 << 30},
			{Name: "Microsoft Basic Render Driver", VendorID: 0x1414, DeviceID: 0x8C, Software: true},
		}, nil
	}
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Runner.Responses["ps:Win32_PhysicalMemory"] = core.FakeResponse{Out: string(loadFixture(t, "detect-laptop-nogpu.json"))}
	k := classDisplay + `\0000`
	tc.FReg.Set("HKLM", k, "MatchingDeviceId", core.String(`pci\ven_10de&dev_2484&subsys_146b10de`))
	tc.FReg.Set("HKLM", k, "DriverVersion", core.String("32.0.16.2147"))
	tc.FReg.Set("HKLM", k, "DriverDate", core.String("11-28-2026"))
	tc.FReg.Set("HKLM", k, "HardwareInformation.qwMemorySize", core.RegValue{Exists: true, Type: "BINARY", Bin: []byte{0, 0, 0, 0, 2, 0, 0, 0}})
	in, err := Detect(tc.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.GPUs) != 1 {
		t.Fatalf("software adapter must be skipped: %+v", in.GPUs)
	}
	g := in.GPUs[0]
	if g.VendorVersion != "621.47" || g.DriverDate != "2026-11-28" || g.VRAMBytes != 8<<30 || g.Integrated || in.Hybrid {
		t.Errorf("gpu = %+v hybrid=%v", g, in.Hybrid)
	}
	if in.ModernStandby != nil {
		t.Error("modern standby must stay unknown when the API fails")
	}
}

func TestIntelDDR4OnDDR5Platform(t *testing.T) {
	c := AnalyzeCPU("13th Gen Intel(R) Core(TM) i5-13600K", "GenuineIntel", 14, 20, 3500, 24576)
	if c.MaxMemDDR4 != 3200 {
		t.Fatalf("cpu = %+v", c)
	}
	m := AnalyzeMemory([]DIMM{dimm("DIMM_A2", 2133, 3600, 26), dimm("DIMM_B2", 2133, 3600, 26)}, c, false)
	if m.XMP != "likely-on" {
		t.Errorf("DDR4-3600 on Raptor Lake = %s (%s)", m.XMP, m.XMPNote)
	}
}

func TestX3DLayouts(t *testing.T) {
	for _, c := range []struct {
		name  string
		cores int
		want  X3DLayout
	}{
		{"AMD Ryzen 9 7900X3D 12-Core Processor", 12, X3DOneOf2},
		{"AMD Ryzen 9 9900X3D 12-Core Processor", 0, X3DOneOf2},
		{"AMD Ryzen 9 9950X3D 16-Core Processor", 16, X3DOneOf2},
		{"AMD Ryzen 9 9950X3D2 Dual Edition 16-Core Processor", 16, X3DBoth},
		{"AMD Ryzen 9 9955HX3D 16-Core Processor", 16, X3DOneOf2},
		{"AMD Ryzen 9 7945HX3D with Radeon Graphics", 16, X3DOneOf2},
		{"AMD Ryzen 5 7600X3D 6-Core Processor", 6, X3DSingle},
		{"AMD Ryzen 7 9850X3D 8-Core Processor", 8, X3DSingle},
		{"AMD Ryzen 7 5700X3D 8-Core Processor", 0, X3DSingle}, // core count from the name
		{"AMD Ryzen 7 4321X3D", 0, X3DUnknown},
		{"AMD Ryzen 9 1234X3D 24-Core Processor", 24, X3DUnknown},
		{"AMD Ryzen 9 9950X 16-Core Processor", 16, X3DNone},
		{"Intel(R) Core(TM) i7-10750H CPU @ 2.60GHz", 6, X3DNone},
	} {
		if got := LayoutOf(c.name, c.cores); got != c.want {
			t.Errorf("%s = %q, want %q", c.name, got, c.want)
		}
	}
	both := AnalyzeCPU("AMD Ryzen 9 9950X3D2 Dual Edition 16-Core Processor", "AuthenticAMD", 16, 32, 4300, 196608)
	if !both.X3D || both.DualCCDX3D || strings.Contains(both.Note, "single") {
		t.Errorf("9950X3D2 = %+v", both)
	}
	unknown := AnalyzeCPU("AMD Ryzen 9 1234X3D 24-Core Processor", "AuthenticAMD", 24, 48, 4300, 0)
	if unknown.DualCCDX3D || !strings.Contains(unknown.Note, "not known") {
		t.Errorf("an unknown model must be called unknown: %+v", unknown)
	}
}

func TestWindowsSupport(t *testing.T) {
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		build   int
		edition string
		now     time.Time
		state   string
		text    string
	}{
		{26300, "Core", now, SupportOK, "26H2"},
		{28000, "Professional", now, SupportOK, "26H1"},
		{26200, "Professional", now, SupportOK, "12 October 2027"},
		{26200, "Professional", day(2027, 8, 1), SupportEnding, "only until"},
		{26200, "Professional", day(2027, 10, 13), SupportEnded, "no more"},
		{26100, "Core", now, SupportEnded, "Home and Pro"},
		{26100, "CoreSingleLanguage", now, SupportEnded, ""},
		{26100, "ProfessionalWorkstation", now, SupportEnded, ""},
		{26100, "Enterprise", now, SupportOK, "12 October 2027"},
		{26100, "Education", now, SupportOK, ""},
		{26100, "EnterpriseS", now, SupportUnknown, "LTSC"},
		{26100, "IoTEnterpriseS", now, SupportUnknown, "LTSC"},
		{22631, "Professional", now, SupportEnded, ""},
		{19045, "Core", now, SupportESU, "October 2027"},
		{19044, "Professional", now, SupportEnded, "22H2 with ESU"},
		{26999, "Professional", now, SupportUnknown, "Insider"},
	} {
		s, ok := SupportOf(c.build, c.edition, c.now)
		if !ok || s.State != c.state || !strings.Contains(s.Text, c.text) {
			t.Errorf("%d %s = %+v %v, want %s", c.build, c.edition, s, ok, c.state)
		}
	}
	if _, ok := SupportOf(26100, "ServerDatacenter", now); ok {
		t.Error("Windows Server must not be judged by the client table")
	}
	fs := Analyze(&Info{OS: OSInfo{Build: 26100, Edition: "Professional", DisplayVersion: "24H2"}})
	if len(fs) != 1 || fs[0].Severity != "warning" || fs[0].Fix == "" {
		t.Errorf("24H2 Pro finding = %+v", fs)
	}
}
