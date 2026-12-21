package system

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/win/pnp"
	"github.com/Zazzop/cs2opt/internal/win/winsvc"
)

func newCtx(t *testing.T, apply bool) *cli.TestCtx {
	t.Helper()
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = apply, apply, apply
	return tc
}

func rollbackLast(t *testing.T, tc *cli.TestCtx) []journal.RollbackResult {
	t.Helper()
	st, err := tc.Journal()
	if err != nil {
		t.Fatal(err)
	}
	ss, err := st.Sessions()
	if err != nil || len(ss) == 0 {
		t.Fatalf("no session: %v", err)
	}
	return ss[0].Rollback(tc)
}

// ------------------------------------------------------------------ startup

func TestApprovedBytesRoundTrip(t *testing.T) {
	when := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	b := ApprovedBytes(false, when)
	if len(b) != 12 || b[0] != 0x03 {
		t.Fatalf("disabled bytes = % x", b)
	}
	en, at := ParseApproved(core.RegValue{Exists: true, Type: "BINARY", Bin: b})
	if en || !at.Equal(when) {
		t.Fatalf("parse disabled = %v %v", en, at)
	}
	if e := ApprovedBytes(true, when); e[0] != 0x02 || string(e[1:]) != string(make([]byte, 11)) {
		t.Fatalf("enabled bytes = % x", e)
	}
	cases := []struct {
		v  core.RegValue
		en bool
	}{
		{core.Absent(), true},
		{core.RegValue{Exists: true, Type: "BINARY", Bin: []byte{0x02, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}}, true},
		{core.RegValue{Exists: true, Type: "BINARY", Bin: []byte{0x06, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}}, true},
		{core.RegValue{Exists: true, Type: "BINARY", Bin: []byte{0x03, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}}, false}, // zero FILETIME (seen on real PCs)
		{core.RegValue{Exists: true, Type: "BINARY", Bin: []byte{0x07, 0, 0, 0}}, false},
	}
	for _, c := range cases {
		if en, _ := ParseApproved(c.v); en != c.en {
			t.Errorf("ParseApproved(% x) = %v", c.v.Bin, en)
		}
	}
}

func TestExtractExe(t *testing.T) {
	t.Setenv("CS2OPT_TESTDIR", `C:\Tools`)
	cases := map[string]string{
		`"C:\Program Files\App\app.exe" --minimized`:                    `C:\Program Files\App\app.exe`,
		`C:\Program Files\KeePass Password Safe 2\KeePass.exe -preload`: `C:\Program Files\KeePass Password Safe 2\KeePass.exe`,
		`%CS2OPT_TESTDIR%\x.EXE /s`:                                     `C:\Tools\x.EXE`,
		`rundll32.exe shell32.dll,Foo`:                                  `rundll32.exe`,
		``:                                                              ``,
	}
	for in, want := range cases {
		if got := ExtractExe(in); got != want {
			t.Errorf("ExtractExe(%q) = %q want %q", in, got, want)
		}
	}
}

func startupFixture(t *testing.T, tc *cli.TestCtx) string {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("ProgramData", t.TempDir())
	folder := filepath.Join(dir, `Microsoft\Windows\Start Menu\Programs\Startup`)
	_ = os.MkdirAll(folder, 0o755)
	_ = os.WriteFile(filepath.Join(folder, "Discord.lnk"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(folder, "desktop.ini"), []byte("x"), 0o644)
	_ = tc.FReg.Set("HKCU", `Software\Microsoft\Windows\CurrentVersion\Run`, "OneDrive", core.String(`"C:\OneDrive\OneDrive.exe" /background`))
	_ = tc.FReg.Set("HKCU", `Software\Microsoft\Windows\CurrentVersion\Run`, "Steam", core.String(`"C:\Steam\steam.exe" -silent`))
	_ = tc.FReg.Set("HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`, "Steam", core.String(`C:\Steam\steam.exe`))
	_ = tc.FReg.Set("HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\RunOnce`, "Installer", core.String(`C:\x\setup.exe /finish`))
	_ = tc.FReg.Set("HKCU", approvedBase+`\Run`, "OneDrive", core.RegValue{Exists: true, Type: "BINARY", Bin: ApprovedBytes(false, time.Now())})
	return folder
}

func TestReadStartupStates(t *testing.T) {
	tc := newCtx(t, false)
	startupFixture(t, tc)
	es := ReadStartup(tc.FReg)
	got := map[string]StartupEntry{}
	for _, e := range es {
		got[strings.ToLower(e.Source+"/"+e.Name)] = e
	}
	if len(es) != 5 {
		t.Fatalf("entries = %d: %+v", len(es), es)
	}
	if e := got["hkcu-run/onedrive"]; e.Enabled || e.Target != `C:\OneDrive\OneDrive.exe` {
		t.Errorf("onedrive = %+v", e)
	}
	if e := got["user-folder/discord.lnk"]; !e.Enabled {
		t.Errorf("discord = %+v", e)
	}
	if e := got["hklm-runonce/installer"]; !e.ReadOnly {
		t.Errorf("runonce must be read-only: %+v", e)
	}
}

func TestStartupDisableEnableRollback(t *testing.T) {
	tc := newCtx(t, false)
	startupFixture(t, tc)
	key := approvedBase + `\StartupFolder`
	if err := runStartup(tc.Ctx, []string{"--disable", "Discord.lnk"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc.FReg.Get("HKCU", key, "Discord.lnk"); v.Exists {
		t.Fatal("preview wrote")
	}
	tc.Opts.Apply, tc.Opts.Yes = true, true
	if err := runStartup(tc.Ctx, []string{"--disable", "Discord.lnk"}); !errors.Is(err, cli.ErrNeedAdmin) {
		t.Fatalf("non-admin: %v", err)
	}
	tc.Elevated = true
	if err := runStartup(tc.Ctx, []string{"--disable", "Discord.lnk"}); err != nil {
		t.Fatal(err)
	}
	v, _ := tc.FReg.Get("HKCU", key, "Discord.lnk")
	if en, at := ParseApproved(v); en || at.IsZero() || v.Type != "BINARY" {
		t.Fatalf("not disabled: %v", v)
	}
	if err := runStartup(tc.Ctx, []string{"--disable", "Steam"}); !errors.Is(err, cli.ErrUsage) || !strings.Contains(err.Error(), "--source") {
		t.Fatalf("ambiguous name must require --source: %v", err)
	}
	if err := runStartup(tc.Ctx, []string{"--disable", "Installer"}); err == nil {
		t.Fatal("RunOnce must be refused")
	}
	if err := runStartup(tc.Ctx, []string{"--enable", "OneDrive", "--source", "hkcu-run"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc.FReg.Get("HKCU", approvedBase+`\Run`, "OneDrive"); v.Bin[0] != 0x02 {
		t.Fatalf("enable bytes = %v", v)
	}
	rollbackLast(t, tc) // the OneDrive enable session
	if v, _ := tc.FReg.Get("HKCU", approvedBase+`\Run`, "OneDrive"); v.Bin[0] != 0x03 {
		t.Fatalf("rollback did not restore disabled bytes: %v", v)
	}
}

// ------------------------------------------------------------------ tasks

func TestTasksCuratedDisableAndRollback(t *testing.T) {
	tc := newCtx(t, true)
	b, err := os.ReadFile(filepath.Join("testdata", "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	tc.Runner.Responses["ps:Schedule.Service"] = core.FakeResponse{Out: string(b)}
	tc.Runner.Responses["ps:Disable-ScheduledTask"] = core.FakeResponse{}
	tc.Runner.Responses["ps:Enable-ScheduledTask"] = core.FakeResponse{}
	ts, err := ListTasks(tc.Ctx)
	if err != nil || len(ts) != 4 {
		t.Fatalf("tasks = %d %v", len(ts), err)
	}
	cur := map[string]string{}
	for _, x := range ts {
		cur[x.Path] = x.Curated
	}
	if cur[`\Microsoft\Windows\UpdateOrchestrator\Schedule Scan`] != "never-touch" || cur[`\Microsoft\Windows\Customer Experience Improvement Program\Consolidator`] != "safe:safe" {
		t.Fatalf("curation = %v", cur)
	}
	if err := runTasks(tc.Ctx, []string{"--disable", `\Microsoft\Windows\UpdateOrchestrator\Schedule Scan`}); err == nil {
		t.Fatal("never-touch task accepted")
	}
	if err := runTasks(tc.Ctx, []string{"--disable", `\Vendor\Random`}); !errors.Is(err, cli.ErrUsage) {
		t.Fatalf("non-curated: %v", err)
	}
	if err := runTasks(tc.Ctx, []string{"--disable", `\Microsoft\Windows\Customer Experience Improvement Program\Consolidator`}); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(tc.Runner.Calls, "\n")
	if !strings.Contains(calls, `Disable-ScheduledTask -TaskPath '\Microsoft\Windows\Customer Experience Improvement Program\' -TaskName 'Consolidator'`) {
		t.Fatalf("calls = %s", calls)
	}
	if res := rollbackLast(t, tc); len(res) != 1 || !res[0].OK {
		t.Fatalf("rollback = %+v", res)
	}
	if !strings.Contains(strings.Join(tc.Runner.Calls, "\n"), "Enable-ScheduledTask") {
		t.Fatal("rollback did not re-enable")
	}
	if err := (taskHandler{}).Validate(&journal.Entry{Before: []byte(`{"path":"\\Microsoft\\Windows\\Defrag\\ScheduledDefrag","enabled":true}`)}); err == nil {
		t.Fatal("Validate accepted a never-touch task")
	}
}

// Older versions could disable the Compatibility Appraiser. Now only turning
// it on again and rolling back an old backup are possible.
func TestRetiredTaskOnlyTurnsOn(t *testing.T) {
	const app = `\Microsoft\Windows\Application Experience\Microsoft Compatibility Appraiser`
	tc := newCtx(t, true)
	tc.Runner.Responses["ps:Schedule.Service"] = core.FakeResponse{Out: `[{"Path":"\\Microsoft\\Windows\\Application Experience\\Microsoft Compatibility Appraiser","Enabled":false,"State":1,"LastRun":"","LastResult":0,"Author":"Microsoft","Actions":[],"Triggers":[]}]`}
	tc.Runner.Responses["ps:Disable-ScheduledTask"] = core.FakeResponse{}
	tc.Runner.Responses["ps:Enable-ScheduledTask"] = core.FakeResponse{}
	if _, ok := CuratedTask(app); ok {
		t.Fatal("still on the list of tasks to disable")
	}
	ts, err := ListTasks(tc.Ctx)
	if err != nil || len(ts) != 1 || ts[0].Curated != "leave on" || !strings.Contains(ts[0].Note, "--enable") {
		t.Fatalf("list = %+v %v", ts, err)
	}
	if err := runTasks(tc.Ctx, []string{"--disable", app}); !errors.Is(err, cli.ErrUsage) {
		t.Fatalf("--disable: %v", err)
	}
	if n := countCalls(tc, "able-ScheduledTask"); n != 0 {
		t.Fatalf("refused, but %d calls: %v", n, tc.Runner.Calls)
	}
	if err := runTasks(tc.Ctx, []string{"--enable", app}); err != nil {
		t.Fatal(err)
	}
	if n := countCalls(tc, "Enable-ScheduledTask"); n != 1 {
		t.Fatalf("--enable: %d calls: %v", n, tc.Runner.Calls)
	}

	// A backup as 1.x wrote it.
	tc = newCtx(t, true)
	tc.Runner.Responses["ps:Enable-ScheduledTask"] = core.FakeResponse{}
	st, err := tc.Journal()
	if err != nil {
		t.Fatal(err)
	}
	const p = `"path":"\\Microsoft\\Windows\\Application Experience\\Microsoft Compatibility Appraiser"`
	doc := `{"id":"20261216-100000-abcd","command":"system tasks","created":"2026-12-16T10:00:00Z","host":"x","entries":[
	{"seq":1,"kind":"schtask","target":"x","before":{` + p + `,"enabled":true},"after":{` + p + `,"enabled":false},"state":"applied","time":"2026-12-16T10:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(st.Dir, "20261216-100000-abcd.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := rollbackLast(t, tc); len(res) != 1 || !res[0].OK {
		t.Fatalf("rollback = %+v", res)
	}
	if n := countCalls(tc, "Enable-ScheduledTask"); n != 1 {
		t.Fatalf("rollback calls: %v", tc.Runner.Calls)
	}
}

func countCalls(tc *cli.TestCtx, part string) int {
	n := 0
	for _, c := range tc.Runner.Calls {
		if strings.Contains(c, part) {
			n++
		}
	}
	return n
}

// ------------------------------------------------------------------ services

func svcFixture() *winsvc.Fake {
	return &winsvc.Fake{Services: []winsvc.Service{
		{Name: "DiagTrack", Start: "auto", State: "running", Type: 0x10},
		{Name: "WinDefend", Start: "auto", State: "running", Type: 0x10},
		{Name: "RasMan", Start: "manual", State: "running", Type: 0x20, Dependencies: []string{"SstpSvc", "DnsCache", "WanHelper"}},
		{Name: "WanHelper", Start: "manual", Type: 0x20},
		{Name: "SstpSvc", Start: "manual", State: "running", Type: 0x20},
		{Name: "FACEIT", DisplayName: "FACEIT AC", Start: "manual", Type: 0x10},
		{Name: "NVDisplay.ContainerLocalSystem", DisplayName: "NVIDIA Display Container LS", Start: "auto", Type: 0x10},
		{Name: "SomeVendorSvc", Start: "auto", Type: 0x10},
		{Name: "MessagingService", Start: "manual", Type: 0x60},
		{Name: "MessagingService_1ad548", Start: "manual", Type: 0xE0},
		{Name: "SysMain", Start: "auto", Type: 0x20, State: "running"},
	}}
}

func TestServiceProtection(t *testing.T) {
	f := svcFixture()
	ss, _ := f.List()
	want := map[string]bool{"DiagTrack": false, "WinDefend": true, "SstpSvc": true, "FACEIT": true, "NVDisplay.ContainerLocalSystem": true, "SomeVendorSvc": false}
	for name, prot := range want {
		s, _ := winsvc.Find(ss, name)
		if got := ServiceProtection(s, ss) != ""; got != prot {
			t.Errorf("%s protected=%v (%s)", name, got, ServiceProtection(s, ss))
		}
	}
	s, _ := winsvc.Find(ss, "WanHelper")
	if !strings.Contains(ServiceProtection(s, ss), "RasMan") {
		t.Error("a dependency of RasMan (PPPoE) must be protected")
	}
}

func TestServiceSetAndRollback(t *testing.T) {
	f := svcFixture()
	winsvc.Default = f
	defer func() { winsvc.Default = origSvc }()
	tc := newCtx(t, true)
	if err := runServices(tc.Ctx, []string{"--set", "DiagTrack", "--start", "disabled"}); err != nil {
		t.Fatal(err)
	}
	if s, _ := winsvc.Find(f.Services, "DiagTrack"); s.Start != "disabled" {
		t.Fatalf("DiagTrack = %s", s.Start)
	}
	for _, bad := range [][]string{
		{"--set", "WinDefend", "--start", "disabled"},
		{"--set", "SstpSvc", "--start", "disabled"},
		{"--set", "SomeVendorSvc", "--start", "manual"},
		{"--set", "MessagingService_1ad548", "--start", "disabled"},
		{"--set", "SysMain", "--start", "disabled"}, // curated but only auto/manual allowed
	} {
		if err := runServices(tc.Ctx, bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if err := runServices(tc.Ctx, []string{"--set", "DiagTrack", "--start", "turbo"}); !errors.Is(err, cli.ErrUsage) {
		t.Error("bad start type must be a usage error")
	}
	st, _ := tc.Journal()
	sessions, _ := st.Sessions()
	for _, s := range sessions {
		s.Rollback(tc)
	}
	if s, _ := winsvc.Find(f.Services, "DiagTrack"); s.Start != "auto" {
		t.Fatalf("rollback: DiagTrack = %s", s.Start)
	}
	// Per-user template is changed through its registry Start value.
	tc2 := newCtx(t, true)
	if err := runServices(tc2.Ctx, []string{"--set", "MessagingService", "--start", "disabled"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc2.FReg.Get("HKLM", `SYSTEM\CurrentControlSet\Services\MessagingService`, "Start"); !v.Equal(core.Dword(4)) {
		t.Fatalf("template Start = %v", v)
	}
	rollbackLast(t, tc2)
	if v, _ := tc2.FReg.Get("HKLM", `SYSTEM\CurrentControlSet\Services\MessagingService`, "Start"); !v.Equal(core.Dword(3)) {
		t.Fatalf("template rollback = %v", v)
	}
}

var origSvc = winsvc.Default

// ------------------------------------------------------------------ processes

type fakeSampler struct{ snaps [][]RawProc }

func (f *fakeSampler) Snapshot() ([]RawProc, error) {
	s := f.snaps[0]
	if len(f.snaps) > 1 {
		f.snaps = f.snaps[1:]
	}
	return s, nil
}

type fakeControl struct{ calls []string }

func (f *fakeControl) SetPriority(pid uint32, class uint32) error {
	f.calls = append(f.calls, fmt.Sprintf("prio:%d:%s", pid, priorityNames[class]))
	return nil
}
func (f *fakeControl) SetAffinity(pid uint32, mask uint64) error {
	f.calls = append(f.calls, fmt.Sprintf("aff:%d", pid))
	return nil
}

func TestComputeAndGPUAggregation(t *testing.T) {
	a := []RawProc{{PID: 10, Name: "cs2.exe", CPU100ns: 0, IOBytes: 0}, {PID: 20, Name: "chrome.exe", CPU100ns: 0}}
	b := []RawProc{{PID: 10, Name: "cs2.exe", CPU100ns: 2e7, IOBytes: 4096, Priority: 0x80}, {PID: 20, Name: "chrome.exe", CPU100ns: 4e7, Priority: 0x20},
		{PID: 30, Name: "new.exe", CPU100ns: 9e9}}
	gpu := AggregateGPU([]GPUSample{
		{"pid_10_luid_0x00000000_0x0001A800_phys_0_eng_0_engtype_3D", 40},
		{"pid_10_luid_0x00000000_0x0001A800_phys_0_eng_1_engtype_3D", 20},
		{"pid_10_luid_0x00000000_0x0001A800_phys_0_eng_5_engtype_Copy", 5},
		{"pid_20_luid_0x00000000_0x0001A800_phys_0_eng_7_engtype_VideoDecode", 12},
		{"garbage", 99},
	})
	if gpu[10] != 60 || gpu[20] != 12 {
		t.Fatalf("gpu = %v", gpu)
	}
	rows := Compute(a, b, 2*time.Second, 4, gpu)
	if !rows[0].CS2 || rows[0].CPU != 25 || rows[0].IORate != 2048 || rows[0].Priority != "high" || rows[0].GPU != 60 {
		t.Fatalf("cs2 row = %+v", rows[0])
	}
	if rows[1].Name != "chrome.exe" || rows[1].CPU != 50 {
		t.Fatalf("chrome row = %+v", rows[1])
	}
	if rows[2].CPU != 0 {
		t.Fatal("a process without a previous sample must not get a CPU value")
	}
	if _, ok := PriorityClass("realtime"); ok {
		t.Fatal("realtime must never be allowed")
	}
}

func TestPriorityLiveAndPersist(t *testing.T) {
	fc := &fakeControl{}
	control, sampler = fc, &fakeSampler{snaps: [][]RawProc{{{PID: 4242, Name: "cs2.exe", Priority: 0x20}}}}
	processLister = func() ([]core.Proc, error) { return []core.Proc{{PID: 4242, Name: "cs2.exe"}}, nil }
	defer func() { control, sampler, processLister = winControl{}, winSampler{}, core.ListProcesses }()
	tc := newCtx(t, true)
	if err := runProcesses(tc.Ctx, []string{"--priority", "cs2.exe", "--level", "realtime"}); !errors.Is(err, cli.ErrUsage) {
		t.Fatalf("realtime: %v", err)
	}
	if err := runProcesses(tc.Ctx, []string{"--priority", "cs2.exe", "high"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(fc.calls, ",") != "prio:4242:high" {
		t.Fatalf("calls = %v", fc.calls)
	}
	rollbackLast(t, tc)
	if strings.Join(fc.calls, ",") != "prio:4242:high,prio:4242:normal" {
		t.Fatalf("rollback calls = %v", fc.calls)
	}
	// Persist: IFEO PerfOptions only, cs2.exe only.
	tc2 := newCtx(t, true)
	if err := runProcesses(tc2.Ctx, []string{"--priority", "chrome.exe", "--level", "high", "--persist"}); !errors.Is(err, cli.ErrUsage) {
		t.Fatalf("persist for other exe: %v", err)
	}
	if err := runProcesses(tc2.Ctx, []string{"--priority", "cs2.exe", "--level", "abovenormal", "--persist"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc2.FReg.Get("HKLM", ifeoCS2, "CpuPriorityClass"); !v.Equal(core.Dword(6)) {
		t.Fatalf("IFEO = %v", v)
	}
	for k := range tc2.FReg.Data {
		if strings.Contains(k, "DEBUGGER") || strings.Contains(k, "GLOBALFLAG") {
			t.Fatal("IFEO Debugger/GlobalFlag must never be written")
		}
	}
	rollbackLast(t, tc2)
	if v, _ := tc2.FReg.Get("HKLM", ifeoCS2, "CpuPriorityClass"); v.Exists {
		t.Fatal("persist rollback failed")
	}
	// Process gone: revert is a no-op, not an error.
	processLister = func() ([]core.Proc, error) { return nil, nil }
	if err := (procHandler{}).Revert(tc, journal.Env{}, &journal.Entry{Before: []byte(`{"pid":4242,"name":"cs2.exe","class":32}`)}); err != nil {
		t.Fatal(err)
	}
}

// ------------------------------------------------------------------ usb

var usbFixture = []pnp.Device{
	{InstanceID: `PCI\VEN_8086&DEV_06ED\3&1&A0`, Class: "USB", Name: "Intel xHCI", Present: true},
	{InstanceID: `USB\ROOT_HUB30\4&1`, Class: "USB", Name: "Root hub", Parent: `PCI\VEN_8086&DEV_06ED\3&1&A0`, Present: true},
	{InstanceID: `USB\VID_1A40&PID_0101\5&1`, Class: "USB", Name: "Generic USB Hub", Parent: `USB\ROOT_HUB30\4&1`, Present: true},
	{InstanceID: `USB\VID_17EF&PID_60AB\6&2`, Class: "HIDClass", Name: "USB Input Device", Parent: `USB\VID_1A40&PID_0101\5&1`, Present: true},
	{InstanceID: `HID\VID_17EF&PID_60AB\7&0000`, Class: "Mouse", Name: "HID-compliant mouse", Parent: `USB\VID_17EF&PID_60AB\6&2`, Present: true},
	{InstanceID: `PCI\VEN_1022&DEV_43EE\4&2`, Class: "USB", Name: "AMD xHCI", Present: true},
	{InstanceID: `USB\ROOT_HUB30\5&2`, Class: "USB", Name: "Root hub", Parent: `PCI\VEN_1022&DEV_43EE\4&2`, Present: true},
	{InstanceID: `USB\VID_046D&PID_C547\7&3`, Class: "USB", Name: "USB Composite Device", Parent: `USB\ROOT_HUB30\5&2`, Present: true},
	{InstanceID: `USB\VID_046D&PID_C547&MI_00\8&4`, Class: "HIDClass", Name: "USB Input Device", Parent: `USB\VID_046D&PID_C547\7&3`, Present: true},
	{InstanceID: `HID\VID_046D&PID_C547&MI_00\9&5`, Class: "Mouse", Name: "HID-compliant mouse", Parent: `USB\VID_046D&PID_C547&MI_00\8&4`, Present: true},
	{InstanceID: `ACPI\LEN0071\4&1`, Class: "Keyboard", Name: "Standard PS/2 Keyboard", Parent: `ACPI\PNP0A08\0`, Present: true},
}

func TestBuildUSBTopology(t *testing.T) {
	rep := BuildUSB(usbFixture)
	if len(rep.Controllers) != 2 || len(rep.Inputs) != 2 || len(rep.NonUSBInputs) != 1 {
		t.Fatalf("report = %+v", rep)
	}
	by := map[string]InputDevice{}
	for _, in := range rep.Inputs {
		by[in.VID] = in
	}
	if l := by["17EF"]; l.ControllerVendor != "Intel" || len(l.Hubs) != 1 || l.USBDevice != `USB\VID_17EF&PID_60AB\6&2` {
		t.Errorf("lenovo mouse = %+v", l)
	}
	if g := by["046D"]; g.ControllerVendor != "AMD" || len(g.Hubs) != 0 || g.USBDevice != `USB\VID_046D&PID_C547\7&3` || g.USBInterface != `USB\VID_046D&PID_C547&MI_00\8&4` {
		t.Errorf("composite receiver = %+v", g)
	}
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "behind 1 hub") {
		t.Error("hub note missing")
	}
	if p, ok := MatchPower([]PowerEntry{{InstanceName: `USB\VID_046D&PID_C547\7&3_0`, Enable: true}}, `usb\vid_046d&pid_c547\7&3`); !ok || !p.Enable {
		t.Error("MatchPower failed")
	}
}

func TestUSBPowerChangeAndRollback(t *testing.T) {
	orig := pnp.Enumerate
	pnp.Enumerate = func(bool) ([]pnp.Device, error) { return usbFixture, nil }
	defer func() { pnp.Enumerate = orig }()
	SelectiveSuspend = func() (uint32, uint32, error) { return 1, 1, nil }
	defer func() { SelectiveSuspend = readSelectiveSuspend }()
	tc := newCtx(t, true)
	tc.Runner.Responses["ps:Select-Object InstanceName,Enable"] = core.FakeResponse{Out: `[{"InstanceName":"USB\\VID_17EF&PID_60AB\\6&2_0","Enable":true},{"InstanceName":"USB\\VID_1A40&PID_0101\\5&1_0","Enable":false},{"InstanceName":"USB\\VID_046D&PID_C547\\7&3_0","Enable":true}]`}
	tc.Runner.Responses["ps:Set-CimInstance"] = core.FakeResponse{}
	if err := runUSB(tc.Ctx, []string{"--power-save", "off", "--input-devices"}); err != nil {
		t.Fatal(err)
	}
	sets := 0
	for _, c := range tc.Runner.Calls {
		if strings.Contains(c, "Set-CimInstance") {
			sets++
			if !strings.Contains(c, "Enable=$false") {
				t.Fatalf("wrong value: %s", c)
			}
		}
	}
	if sets != 2 {
		t.Fatalf("expected 2 changes (hub already off), got %d", sets)
	}
	for _, r := range rollbackLast(t, tc) {
		if !r.OK {
			t.Fatalf("rollback: %+v", r)
		}
	}
	if err := (usbPowerHandler{}).Validate(&journal.Entry{Before: []byte(`{"instance":"PCI\\VEN_8086'; rm x","enable":true}`)}); err == nil {
		t.Fatal("Validate accepted a non-USB/injected instance")
	}
	if err := runUSB(tc.Ctx, []string{"--power-save", "off"}); !errors.Is(err, cli.ErrUsage) {
		t.Fatal("missing target must be a usage error")
	}
}

// ------------------------------------------------------------------ mouse

func TestPollingHint(t *testing.T) {
	if pollingHint(1000) != "" {
		t.Error("1000 Hz needs no hint")
	}
	if h := pollingHint(8000); !strings.Contains(h, "--label 8000hz") || !strings.Contains(h, "no published measurement") {
		t.Errorf("hint = %q", h)
	}
}

func TestAnalyzeMouse(t *testing.T) {
	rc := RawCounts{
		Foreground: []bool{true, true, true, false, true, true, true},
		Devices: map[string][]int{
			`\\?\HID#VID_046D&PID_C547&MI_00#8&4#{378de44c}`: {400, 998, 1001, 125, 1000, 0, 999},
			`\\?\HID#VID_17EF&PID_60AB#7&0000#{378de44c}`:    {0, 0, 3, 0, 0, 0, 0},
		},
	}
	rs := AnalyzeMouse(rc)
	if len(rs) != 1 { // the second device has a single (discarded) second
		t.Fatalf("devices = %+v", rs)
	}
	g := rs[0]
	if g.VID != "046D" || g.Seconds != 4 || g.Nominal != 1000 || g.Median != 999.5 || g.Peak != 1001 {
		t.Fatalf("logitech = %+v", g)
	}
	recordMouse = func(int, func(string)) (RawCounts, error) { return rc, nil }
	defer func() { recordMouse = recordRawInput }()
	tc := newCtx(t, false)
	tc.SetJSON(true)
	if err := runMouseTest(tc.Ctx, []string{"--seconds", "5"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tc.Stdout.String(), `"nominalHz": 1000`) {
		t.Fatalf("json = %s", tc.Stdout.String())
	}
	if err := runMouseTest(tc.Ctx, []string{"--seconds", "1"}); !errors.Is(err, cli.ErrUsage) {
		t.Fatal("seconds bound")
	}
}
