package win

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/win/pnp"
	"github.com/Zazzop/cs2opt/internal/win/winsvc"
)

type fakeLive struct{ ids []string }

func (f *fakeLive) Apply(id string) error { f.ids = append(f.ids, id); return nil }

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

func TestCatalogValidAndAllowlisted(t *testing.T) {
	if len(Catalog()) < 20 {
		t.Fatalf("catalog has %d tweaks", len(Catalog()))
	}
	computed := map[string]bool{}
	for _, tw := range Catalog() {
		if tw.Computed() {
			computed[tw.ID] = true
		}
		for _, r := range tw.Registry {
			if !journal.RegistryAllowed(r.Hive, r.Path) || !staticAllowed(r.Hive, r.Path) {
				t.Errorf("%s: %s\\%s not allowlisted", tw.ID, r.Hive, r.Path)
			}
		}
	}
	for _, id := range []string{"sticky-keys-hotkey-off", "filter-keys-hotkey-off", "toggle-keys-hotkey-off", "windowed-game-optimizations-on"} {
		if !computed[id] {
			t.Errorf("%s must be COMPUTED", id)
		}
	}
	// The embedded copy must equal the research catalog.
	a, _ := os.ReadFile(filepath.Join("catalog", "tweaks.json"))
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "research", "tweaks.json"))
	if err == nil && string(a) != string(b) {
		t.Error("internal/win/catalog/tweaks.json differs from docs/research/tweaks.json")
	}
}

func TestParseCatalogRejects(t *testing.T) {
	base := `{"id":"x","title":"t","category":"ui","class":"%C","profile":"safe","description":"d","reason":"r","impact":"i","risks":"r","hardwareDependent":false,"requiresAdmin":%A,"requiresReboot":false,"sources":["https://a"],"confidence":"high","registry":[{"hive":"%H","path":"%P","name":"n","type":"DWORD","value":1}]}`
	mk := func(class, admin, hive, path string) string {
		r := strings.NewReplacer("%C", class, "%A", admin, "%H", hive, "%P", strings.ReplaceAll(path, `\`, `\\`))
		return "[" + r.Replace(base) + "]"
	}
	bad := map[string]string{
		"outside allowlist": mk("A", "true", "HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`),
		"defender":          mk("A", "true", "HKLM", `SOFTWARE\Policies\Microsoft\Windows Defender`),
		"class E in safe":   mk("E", "true", "HKCU", `Control Panel\Mouse`),
		"HKLM no admin":     mk("A", "false", "HKLM", `SOFTWARE\Policies\Microsoft\Edge`),
		"bad hive":          mk("A", "true", "HKU", `Control Panel\Mouse`),
		"duplicate":         "[" + strings.Trim(mk("A", "true", "HKCU", `Control Panel\Mouse`), "[]") + "," + strings.Trim(mk("A", "true", "HKCU", `Control Panel\Mouse`), "[]") + "]",
	}
	for name, js := range bad {
		if _, err := ParseCatalog([]byte(js)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseCatalog([]byte(mk("A", "true", "HKCU", `Control Panel\Mouse`))); err != nil {
		t.Errorf("valid entry rejected: %v", err)
	}
}

func TestClearFlagBit(t *testing.T) {
	cases := []struct {
		cur     core.RegValue
		want    string
		ok      bool
		noteHas string
	}{
		{core.Absent(), "506", true, ""},
		{core.String("510"), "506", true, ""},
		{core.String("506"), "506", true, ""},            // already applied
		{core.String("511"), "511", false, "customised"}, // Sticky Keys ON: must not be touched
		{core.String("abc"), "abc", false, "not a number"},
	}
	for _, c := range cases {
		v, note, ok := ClearFlagBit(c.cur, "510")
		if ok != c.ok || v.Str != c.want || (c.noteHas != "" && !strings.Contains(note, c.noteHas)) {
			t.Errorf("ClearFlagBit(%v) = %v %q %v", c.cur, v, note, ok)
		}
	}
}

func TestMergeToken(t *testing.T) {
	cases := map[string]string{
		"":                                     "SwapEffectUpgradeEnable=1;",
		"VRROptimizeEnable=0;AutoHDREnable=1;": "VRROptimizeEnable=0;AutoHDREnable=1;SwapEffectUpgradeEnable=1;",
		"SwapEffectUpgradeEnable=0;X=1;":       "SwapEffectUpgradeEnable=1;X=1;",
		"X=1;swapeffectupgradeenable=0;Y=2":    "X=1;SwapEffectUpgradeEnable=1;Y=2;",
	}
	for in, want := range cases {
		if got := MergeToken(in, "SwapEffectUpgradeEnable", "1"); got != want {
			t.Errorf("MergeToken(%q) = %q want %q", in, got, want)
		}
	}
}

func TestTweaksPreviewApplyNoopRollback(t *testing.T) {
	live := &fakeLive{}
	Live = live
	defer func() { Live = spiLive{} }()
	ids := "sticky-keys-hotkey-off,filter-keys-hotkey-off,windowed-game-optimizations-on,game-dvr-background-recording-off,mouse-acceleration-off"

	tc := newCtx(t, false)
	_ = tc.FReg.Set("HKCU", `Control Panel\Accessibility\Keyboard Response`, "Flags", core.String("127")) // customised
	_ = tc.FReg.Set("HKCU", `Software\Microsoft\DirectX\UserGpuPreferences`, "DirectXUserGlobalSettings", core.String("VRROptimizeEnable=0;"))
	if err := runTweaksApply(tc.Ctx, []string{"--id", ids}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc.FReg.Get("HKCU", `Control Panel\Accessibility\StickyKeys`, "Flags"); v.Exists {
		t.Fatal("preview wrote to the registry")
	}

	tc.Opts.Apply, tc.Opts.Yes = true, true
	if err := runTweaksApply(tc.Ctx, []string{"--id", ids}); !errors.Is(err, cli.ErrNeedAdmin) {
		t.Fatalf("non-admin apply: %v", err)
	}
	tc.Elevated = true
	if err := runTweaksApply(tc.Ctx, []string{"--id", ids}); err != nil {
		t.Fatal(err)
	}
	get := func(p, n string) core.RegValue { v, _ := tc.FReg.Get("HKCU", p, n); return v }
	if v := get(`Control Panel\Accessibility\StickyKeys`, "Flags"); v.Str != "506" {
		t.Errorf("sticky = %v", v)
	}
	if v := get(`Control Panel\Accessibility\Keyboard Response`, "Flags"); v.Str != "127" {
		t.Errorf("customised filter keys changed: %v", v)
	}
	if v := get(`Software\Microsoft\DirectX\UserGpuPreferences`, "DirectXUserGlobalSettings"); v.Str != "VRROptimizeEnable=0;SwapEffectUpgradeEnable=1;" {
		t.Errorf("merge = %v", v)
	}
	if v := get(`System\GameConfigStore`, "GameDVR_Enabled"); !v.Equal(core.Dword(0)) {
		t.Errorf("game dvr = %v", v)
	}
	if v := get(`Control Panel\Mouse`, "MouseSpeed"); v.Str != "0" || v.Type != "SZ" {
		t.Errorf("mouse = %v", v)
	}
	if !strings.Contains(strings.Join(live.ids, ","), "mouse-acceleration-off") {
		t.Errorf("live apply not called: %v", live.ids)
	}
	// Second run: no-op.
	for _, id := range strings.Split(ids, ",") {
		if id == "filter-keys-hotkey-off" {
			continue
		}
		tw, _ := Select(Selection{IDs: []string{id}})
		if st := Evaluate(tc.FReg, tw[0]); st.State != "applied" {
			t.Errorf("%s state %s after apply", id, st.State)
		}
	}
	tc.Stderr.Reset()
	if err := runTweaksApply(tc.Ctx, []string{"--id", "sticky-keys-hotkey-off"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tc.Stderr.String()+tc.Stdout.String(), "nothing to change") {
		t.Error("re-apply should be a no-op")
	}
	for _, r := range rollbackLast(t, tc) {
		if !r.OK {
			t.Errorf("rollback %s: %s", r.Target, r.Error)
		}
	}
	if v := get(`Control Panel\Accessibility\StickyKeys`, "Flags"); v.Exists {
		t.Errorf("rollback left sticky = %v", v)
	}
	if v := get(`Software\Microsoft\DirectX\UserGpuPreferences`, "DirectXUserGlobalSettings"); v.Str != "VRROptimizeEnable=0;" {
		t.Errorf("rollback merge = %v", v)
	}
}

func TestSelectProfiles(t *testing.T) {
	safe, _ := Select(Selection{Profile: "safe", Classes: []string{"A", "B"}})
	for _, tw := range safe {
		if tw.Profile != "safe" || (tw.Class != "A" && tw.Class != "B") {
			t.Errorf("unexpected %s %s/%s", tw.ID, tw.Profile, tw.Class)
		}
	}
	adv, _ := Select(Selection{Profile: "advanced"})
	if len(adv) != len(Catalog()) {
		t.Errorf("advanced should include everything")
	}
	if _, err := Select(Selection{IDs: []string{"nope"}}); !errors.Is(err, cli.ErrUsage) {
		t.Error("unknown id must be a usage error")
	}
	if _, err := Select(Selection{Profile: "turbo"}); !errors.Is(err, cli.ErrUsage) {
		t.Error("bad profile must be a usage error")
	}
}

func TestPlaceboDefaultsResetAndRollback(t *testing.T) {
	tc := newCtx(t, true)
	sp := `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile`
	_ = tc.FReg.Set("HKLM", sp, "SystemResponsiveness", core.Dword(0))
	_ = tc.FReg.Set("HKLM", sp, "NetworkThrottlingIndex", core.Dword(0xFFFFFFFF))
	_ = tc.FReg.Set("HKLM", `SYSTEM\CurrentControlSet\Control\PriorityControl`, "Win32PrioritySeparation", core.Dword(0x26))
	found := FindPlacebo(tc.FReg)
	if len(found) != 2 {
		t.Fatalf("found %d placebo values: %+v", len(found), found)
	}
	if err := runTweaksDefaults(tc.Ctx, []string{"--placebo"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc.FReg.Get("HKLM", sp, "SystemResponsiveness"); !v.Equal(core.Dword(20)) {
		t.Errorf("SystemResponsiveness = %v", v)
	}
	if v, _ := tc.FReg.Get("HKLM", `SYSTEM\CurrentControlSet\Control\PriorityControl`, "Win32PrioritySeparation"); !v.Equal(core.Dword(0x26)) {
		t.Errorf("0x26 (Windows default-equivalent) must be kept, got %v", v)
	}
	rollbackLast(t, tc)
	if v, _ := tc.FReg.Get("HKLM", sp, "SystemResponsiveness"); !v.Equal(core.Dword(0)) {
		t.Errorf("rollback SystemResponsiveness = %v", v)
	}
	if err := runTweaksDefaults(tc.Ctx, nil); !errors.Is(err, cli.ErrUsage) {
		t.Error("missing --placebo must be a usage error")
	}
}

func TestLastPercentLocalised(t *testing.T) {
	out := "Deployment Image Servicing\r\n[==         10,0%          ]\r[=====      20,0%          ]\r[==========45,5%==]\r\nİşlem başarıyla tamamlandı.\r\n"
	if p, ok := LastPercent(out); !ok || p != 45.5 {
		t.Fatalf("turkish progress = %v %v", p, ok)
	}
	if p, ok := LastPercent("[==========================100.0%==========================]"); !ok || p != 100 {
		t.Fatalf("english progress = %v %v", p, ok)
	}
	if _, ok := LastPercent(""); ok {
		t.Fatal("empty output has no progress")
	}
	if !strings.Contains(DISMExit(int(int32(-2146498529))), "0x800F081F") {
		t.Error("source-not-found code not mapped")
	}
}

func TestParseCBS(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "cbs_sr.log"))
	if err != nil {
		t.Fatal(err)
	}
	all := ParseCBS(string(b), time.Time{})
	if all.CannotRepair != 1 || all.Repaired != 1 || !all.VerifyDone || all.Lines < 4 {
		t.Fatalf("all = %+v", all)
	}
	since, _ := time.ParseInLocation("2006-01-02 15:04:05", "2026-12-16 10:00:00", time.Local)
	recent := ParseCBS(string(b), since)
	if recent.CannotRepair != 0 || !recent.VerifyDone {
		t.Fatalf("recent = %+v", recent)
	}
}

func TestSweepStaysInsideRootAndSkipsLinks(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{filepath.Join(root, "sub"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-72 * time.Hour)
	write := func(p string, age time.Time) {
		if err := os.WriteFile(p, []byte("xxxx"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, age, age)
	}
	write(filepath.Join(root, "old.tmp"), old)
	write(filepath.Join(root, "sub", "old2.tmp"), old)
	write(filepath.Join(root, "new.tmp"), time.Now())
	write(filepath.Join(outside, "precious.txt"), old)
	// Junction root\link -> outside (no privilege needed).
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "link"), outside).CombinedOutput(); err != nil {
		t.Skipf("cannot create junction: %v %s", err, out)
	}
	var st CleanStat
	Sweep(root, "", 24*time.Hour, time.Now(), true, &st)
	if _, err := os.Stat(filepath.Join(outside, "precious.txt")); err != nil {
		t.Fatal("sweep followed a junction and deleted a file outside its root")
	}
	if _, err := os.Stat(filepath.Join(root, "link")); err != nil {
		t.Fatal("junction itself must not be deleted")
	}
	if _, err := os.Stat(filepath.Join(root, "new.tmp")); err != nil {
		t.Fatal("file newer than min age deleted")
	}
	if _, err := os.Stat(filepath.Join(root, "old.tmp")); err == nil {
		t.Fatal("old file not deleted")
	}
	if st.Freed != 8 || st.Skipped == 0 {
		t.Fatalf("stat = %+v", st)
	}
	if within(root, filepath.Join(root, "..", "outside", "precious.txt")) || within(root, root) {
		t.Fatal("within() accepted an escaping path")
	}
	// A root that is itself a link is refused entirely.
	var st2 CleanStat
	Sweep(filepath.Join(root, "link"), "", 0, time.Now(), true, &st2)
	if _, err := os.Stat(filepath.Join(outside, "precious.txt")); err != nil || st2.Files != 0 {
		t.Fatal("link root was swept")
	}
}

func TestCleanupPreviewDeletesNothing(t *testing.T) {
	tc := newCtx(t, false)
	tmp := t.TempDir()
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	p := filepath.Join(tmp, "x.tmp")
	_ = os.WriteFile(p, []byte("1"), 0o644)
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(p, old, old)
	if err := runCleanup(tc.Ctx, []string{"--categories", "temp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("preview deleted a file")
	}
	if err := runCleanup(tc.Ctx, []string{"--categories", "temp,bogus"}); !errors.Is(err, cli.ErrUsage) {
		t.Fatal("unknown category must be a usage error")
	}
}

func TestUnsafeTempRootIsNeverSwept(t *testing.T) {
	prof := t.TempDir()
	t.Setenv("USERPROFILE", prof)
	t.Setenv("LOCALAPPDATA", filepath.Join(prof, `AppData\Local`))
	for _, bad := range []string{`R:\`, `C:\`, `relative\temp`, prof, filepath.Dir(prof), filepath.Join(prof, "AppData"),
		filepath.Join(prof, "downloads"), os.Getenv("SystemRoot"), strings.ToUpper(os.Getenv("ProgramFiles"))} {
		if unsafeRoot(bad) == "" {
			t.Errorf("%q accepted as a temp folder", bad)
		}
	}
	for _, ok := range []string{filepath.Join(prof, `AppData\Local\Temp`), `R:\Temp`, `D:\Temp\user`} {
		if why := unsafeRoot(ok); why != "" {
			t.Errorf("%q refused: %s", ok, why)
		}
	}

	// End to end: TEMP is the profile itself, an old personal file survives.
	old := time.Now().Add(-72 * time.Hour)
	p := filepath.Join(prof, "thesis.docx")
	_ = os.WriteFile(p, []byte("1"), 0o644)
	_ = os.Chtimes(p, old, old)
	t.Setenv("TMP", prof)
	t.Setenv("TEMP", prof)
	tc := newCtx(t, true)
	tc.Opts.Apply, tc.Opts.Yes = true, true
	if err := runCleanup(tc.Ctx, []string{"--categories", "temp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("cleanup deleted a personal file because TEMP pointed to the profile")
	}
}

var ghostFixture = []pnp.Device{
	{InstanceID: `USB\VID_047F&PID_430A\B823`, Class: "USB", Name: "USB Composite Device", LastRemoval: time.Now().Add(-40 * 24 * time.Hour)},
	{InstanceID: `USB\VID_0B95&PID_1790\00F5`, Class: "Net", Name: "ASIX USB Ethernet", LastRemoval: time.Now().Add(-60 * 24 * time.Hour)},
	{InstanceID: `HID\VID_17EF&PID_61AC\6&4E4`, Class: "Mouse", Name: "HID-compliant mouse", LastRemoval: time.Now().Add(-2 * 24 * time.Hour)},
	{InstanceID: `SWD\MMDEVAPI\{0.0.1.00000000}.{7ADA}`, Class: "AudioEndpoint", Name: "Headset Microphone"},
	{InstanceID: `BTHENUM\{0000110B-0000-1000-8000-00805F9B34FB}_VID&0001`, Class: "Bluetooth", Name: "Headset"},
	{InstanceID: `HID\{00001124-0000-1000-8000-00805F9B34FB}_VID&0002046D`, Class: "HIDClass", Name: "BT keyboard"},
	{InstanceID: `STORAGE\VOLUMESNAPSHOT\HARDDISKVOLUMESNAPSHOT1`, Class: "VolumeSnapshot", Name: "Shadow copy"},
	{InstanceID: `ROOT\NET\0001`, Class: "Net", Name: "Old VPN adapter"},
	{InstanceID: `PCI\VEN_10DE&DEV_1FB9\4&1`, Class: "Display", Name: "GPU"},
	{InstanceID: `USB\VID_17EF&PID_60AB\6&1`, Class: "USB", Name: "present", Present: true},
}

func TestGhostClassification(t *testing.T) {
	gs := Ghosts(ghostFixture, time.Now())
	if len(gs) != 9 {
		t.Fatalf("ghosts = %d", len(gs))
	}
	want := map[string]bool{`USB\VID_047F&PID_430A\B823`: true, `USB\VID_0B95&PID_1790\00F5`: true, `HID\VID_17EF&PID_61AC\6&4E4`: true}
	for _, g := range gs {
		if g.Removable != want[g.InstanceID] {
			t.Errorf("%s removable=%v (%s)", g.InstanceID, g.Removable, g.Reason)
		}
	}
}

func TestDeviceRemovePlanAndJournal(t *testing.T) {
	orig := pnp.Enumerate
	pnp.Enumerate = func(bool) ([]pnp.Device, error) { return ghostFixture, nil }
	defer func() { pnp.Enumerate = orig }()
	tc := newCtx(t, true)
	tc.Runner.Responses["pnputil.exe /remove-device *"] = core.FakeResponse{Out: "ok"}
	if err := runDevices(tc.Ctx, []string{"--remove", "--class", "USB,Mouse,Bluetooth"}); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(tc.Runner.Calls, "\n")
	if !strings.Contains(calls, `USB\VID_047F&PID_430A\B823`) || strings.Contains(calls, "BTHENUM") || strings.Contains(calls, `PID_61AC`) {
		t.Fatalf("unexpected pnputil calls (mouse is younger than 30 days, Bluetooth protected):\n%s", calls)
	}
	if err := runDevices(tc.Ctx, []string{"--remove", "--id", `BTHENUM\{0000110B-0000-1000-8000-00805F9B34FB}_VID&0001`}); err == nil {
		t.Fatal("explicit removal of a protected device must be refused")
	}
	res := rollbackLast(t, tc)
	if len(res) == 0 || res[0].OK || !strings.Contains(res[0].Error, "re-appears") {
		t.Fatalf("device rollback must explain non-reversibility: %+v", res)
	}
	// Tampered journal entry for a protected device is rejected.
	if err := (deviceHandler{}).Validate(&journal.Entry{Before: []byte(`{"instanceId":"ROOT\\SYSTEM\\0001","class":"System"}`)}); err == nil {
		t.Fatal("protected device accepted by Validate")
	}
}

func TestDebloatProtectionAndRollback(t *testing.T) {
	installed := []InstalledAppx{
		{Name: "Microsoft.BingNews", PackageFullName: "Microsoft.BingNews_4.1_x64__8wekyb3d8bbwe", PackageFamilyName: "Microsoft.BingNews_8wekyb3d8bbwe"},
		{Name: "Microsoft.WindowsStore", PackageFullName: "Microsoft.WindowsStore_1_x64__8wekyb3d8bbwe"},
		{Name: "Microsoft.XboxGamingOverlay", PackageFullName: "Microsoft.XboxGamingOverlay_1_x64__8wekyb3d8bbwe"},
		{Name: "Microsoft.Copilot", PackageFullName: "Microsoft.Copilot_1_x64__8wekyb3d8bbwe"},
		{Name: "Microsoft.Windows.DevHome", PackageFullName: "Microsoft.Windows.DevHome_1_x64__8wekyb3d8bbwe"},
		{Name: "Microsoft.ZuneVideo", PackageFullName: "Microsoft.ZuneVideo_1_x64__8wekyb3d8bbwe", NonRemovable: true},
	}
	c := Candidates(installed, "safe")
	names := []string{}
	for _, x := range c {
		names = append(names, x.InstalledAppx.Name)
	}
	if strings.Join(names, ",") != "Microsoft.BingNews,Microsoft.Windows.DevHome" {
		t.Fatalf("safe candidates = %v", names)
	}
	if got := len(Candidates(installed, "moderate")); got != 3 {
		t.Fatalf("moderate candidates = %d", got)
	}
	for _, p := range []string{"Microsoft.WindowsStore", "Microsoft.DesktopAppInstaller", "Microsoft.XboxIdentityProvider", "Microsoft.VCLibs.140.00", "Microsoft.HEVCVideoExtension"} {
		if !isProtectedAppx(p) {
			t.Errorf("%s must be protected", p)
		}
	}
	if err := (appxHandler{}).Validate(&journal.Entry{Before: []byte(`{"name":"Microsoft.WindowsStore","fullName":"x_1"}`)}); err == nil {
		t.Fatal("Validate accepted a protected package")
	}

	tc := newCtx(t, true)
	tc.Runner.Responses["ps:Get-AppxPackage"] = core.FakeResponse{Out: `[{"Name":"Microsoft.BingNews","PackageFullName":"Microsoft.BingNews_4.1_x64__8wekyb3d8bbwe","PackageFamilyName":"Microsoft.BingNews_8wekyb3d8bbwe","Version":"4.1","NonRemovable":false,"IsFramework":false}]`}
	tc.Runner.Responses["ps:Remove-AppxPackage"] = core.FakeResponse{}
	if err := runDebloat(tc.Ctx, nil); !errors.Is(err, cli.ErrUsage) {
		t.Fatalf("apply without --confirm-removal must be refused, got %v", err)
	}
	if err := runDebloat(tc.Ctx, []string{"--confirm-removal"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(tc.Runner.Calls, "\n"), "Remove-AppxPackage -Package 'Microsoft.BingNews_4.1_x64__8wekyb3d8bbwe'") {
		t.Fatalf("remove not called: %v", tc.Runner.Calls)
	}
	tc.Runner.Responses["ps:RegisterByFamilyName"] = core.FakeResponse{Err: errors.New("not staged")}
	tc.Runner.Responses["winget.exe install --id 9WZDNCRFHVFW*"] = core.FakeResponse{Out: "ok"}
	if res := rollbackLast(t, tc); len(res) != 1 || !res[0].OK {
		t.Fatalf("appx rollback = %+v", res)
	}

	// A removal that was cut off: nothing to do while the app is still there,
	// but an app that Windows removed anyway must stay on the rollback list.
	cut := &journal.Entry{State: journal.Pending, Error: "time limit", Before: []byte(`{"name":"Microsoft.BingNews","storeId":"9WZDNCRFHVFW"}`)}
	env := journal.Env{Run: tc.Runner}
	if err := (appxHandler{}).Revert(tc.Ctx, env, cut); err != nil {
		t.Fatalf("app still installed: %v", err)
	}
	tc.Runner.Responses["ps:Get-AppxPackage"] = core.FakeResponse{}
	tc.Runner.Responses["winget.exe install --id 9WZDNCRFHVFW*"] = core.FakeResponse{Err: errors.New("offline")}
	if err := (appxHandler{}).Revert(tc.Ctx, env, cut); err == nil {
		t.Fatal("a removed app was booked as undone")
	}
}

func TestRestorePointCreateRestoresFrequency(t *testing.T) {
	tc := newCtx(t, true)
	t.Setenv("SystemDrive", "C:")
	_ = tc.FReg.Set("HKLM", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\SPP\Clients`, "{09F7EDC5-294E-4180-AF6A-FB0E6A0E9513}",
		core.RegValue{Exists: true, Type: "MULTI_SZ", Strs: []string{`\\?\Volume{abc}\:(C%3A)`}})
	tc.Runner.Responses["ps:Checkpoint-Computer"] = core.FakeResponse{}
	tc.Runner.Responses["ps:Get-ComputerRestorePoint"] = core.FakeResponse{Out: `{"SequenceNumber":7,"Description":"cs2opt test","RestorePointType":12,"Created":"2026-12-16T10:00:00"}`}
	if err := runRPCreate(tc.Ctx, []string{"--description", "cs2opt test"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc.FReg.Get("HKLM", srKey, srFreq); v.Exists {
		t.Fatalf("frequency override not restored: %v", v)
	}
	// Disabled by policy: refuse, nothing run.
	tc2 := newCtx(t, true)
	_ = tc2.FReg.Set("HKLM", `SOFTWARE\Policies\Microsoft\Windows NT\SystemRestore`, "DisableSR", core.Dword(1))
	if err := runRPCreate(tc2.Ctx, nil); err == nil || !strings.Contains(err.Error(), "DisableSR") {
		t.Fatalf("expected policy refusal, got %v", err)
	}
	if len(tc2.Runner.Calls) != 0 {
		t.Fatal("commands run although System Restore is disabled by policy")
	}
	// Protection state unknown/off: tries, and reports clearly when no point appears.
	tc3 := newCtx(t, true)
	tc3.Runner.Responses["ps:Checkpoint-Computer"] = core.FakeResponse{}
	tc3.Runner.Responses["ps:Get-ComputerRestorePoint"] = core.FakeResponse{Out: ""}
	if err := runRPCreate(tc3.Ctx, []string{"--description", "x"}); err == nil || !strings.Contains(err.Error(), "System Protection is probably off") {
		t.Fatalf("expected verification failure, got %v", err)
	}
	if v, _ := tc3.FReg.Get("HKLM", srKey, srFreq); v.Exists {
		t.Fatal("frequency override not restored after failed verification")
	}
}

func TestGameModeAbsentIsDefault(t *testing.T) {
	tw, _ := Select(Selection{IDs: []string{"game-mode-on"}})
	reg := core.NewFakeRegistry()
	if st := Evaluate(reg, tw[0]); st.State != "applied" {
		t.Fatalf("absent AutoGameModeEnabled (Windows default = on) must count as applied, got %s", st.State)
	}
	_ = reg.Set("HKCU", `Software\Microsoft\GameBar`, "AutoGameModeEnabled", core.Dword(0))
	if st := Evaluate(reg, tw[0]); st.State != "not-applied" {
		t.Fatalf("disabled Game Mode must be not-applied, got %s", st.State)
	}
}

func TestUpdatePoliciesAndRollback(t *testing.T) {
	winsvc.Default = &winsvc.Fake{Services: []winsvc.Service{{Name: "wuauserv", Start: "manual", State: "running"}}}
	defer func() { winsvc.Default = defaultSvc }()
	tc := newCtx(t, true)
	if err := runUpdate(tc.Ctx, []string{"--exclude-drivers", "on", "--delivery-optimization", "off"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := tc.FReg.Get("HKLM", wuPolicy, "ExcludeWUDriversInQualityUpdate"); !v.Equal(core.Dword(1)) {
		t.Fatalf("exclude = %v", v)
	}
	if v, _ := tc.FReg.Get("HKLM", doPolicy, "DODownloadMode"); !v.Equal(core.Dword(0)) {
		t.Fatalf("DO = %v", v)
	}
	rollbackLast(t, tc)
	if v, _ := tc.FReg.Get("HKLM", wuPolicy, "ExcludeWUDriversInQualityUpdate"); v.Exists {
		t.Fatal("rollback did not remove the policy")
	}
	if err := runUpdate(tc.Ctx, []string{"--exclude-drivers", "maybe"}); !errors.Is(err, cli.ErrUsage) {
		t.Fatal("bad value must be a usage error")
	}
	st, err := ReadUpdateStatus(tc.Ctx, false)
	if err != nil || len(st.Services) != 1 || st.ExcludeDrivers != "off" {
		t.Fatalf("status = %+v %v", st, err)
	}
}

func TestRepairDISMExitCode(t *testing.T) {
	tc := newCtx(t, false)
	tc.Runner.Responses["dism.exe /Online /Cleanup-Image /CheckHealth"] = core.FakeResponse{Out: "[====30,0%]",
		Err: &core.ExecError{Cmd: "dism.exe", ExitCode: int(int32(-2146498529))}}
	if err := runRepair(tc.Ctx, []string{"--dism-check"}); !errors.Is(err, cli.ErrNeedAdmin) {
		t.Fatalf("non-admin: %v", err)
	}
	tc.Elevated = true
	tc.SetJSON(true)
	if err := runRepair(tc.Ctx, []string{"--dism-check"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tc.Stdout.String(), "0x800F081F") || !strings.Contains(tc.Stdout.String(), `"lastProgress": 30`) {
		t.Fatalf("output = %s", tc.Stdout.String())
	}
	if l := tc.Runner.Limits[len(tc.Runner.Limits)-1]; l != core.TimeoutRepair {
		t.Errorf("DISM time limit = %s", l)
	}
	if err := runRepair(tc.Ctx, []string{"--sfc", "--dism-check"}); !errors.Is(err, cli.ErrUsage) {
		t.Fatal("two steps must be a usage error")
	}
	// Mutating repair is preview-only without --apply.
	tc.Opts.Apply = false
	if err := runRepair(tc.Ctx, []string{"--sfc"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range tc.Runner.Calls {
		if strings.HasPrefix(c, "sfc.exe") {
			t.Fatal("sfc ran in preview")
		}
	}
}

func TestChipsetReport(t *testing.T) {
	h := HWInfo{CPU: "AMD Ryzen 9 7950X3D 16-Core Processor", CPUVendor: "AuthenticAMD", Chassis: []int{3},
		Drivers: []Driver{{DeviceName: "AMD PSP 11.0 Device", DriverVersion: "5.25"}, {DeviceName: "AMD GPIO Controller"}}}
	r := BuildChipsetReport(h, core.NewFakeRegistry())
	all := strings.Join(r.Recommendations, "\n")
	if r.Platform != "AMD" || !r.DualCCDX3D || r.X3DOptimizer || len(r.KeyDrivers) != 2 || r.Laptop ||
		!strings.Contains(all, "Game Bar") || !strings.Contains(all, "AMD Chipset Software not found") {
		t.Fatalf("report = %+v", r)
	}
	reg := core.NewFakeRegistry()
	_ = reg.Set("HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\{x}`, "DisplayName", core.String("Intel(R) Chipset Device Software"))
	_ = reg.Set("HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\{x}`, "DisplayVersion", core.String("10.1.19"))
	r = BuildChipsetReport(HWInfo{CPU: "Intel(R) Core(TM) i7-10750H", CPUVendor: "GenuineIntel", Chassis: []int{10},
		Drivers: []Driver{{DeviceName: "Intel(R) Management Engine Interface #1"}, {DeviceName: "Intel Processor"}}}, reg)
	if r.Platform != "Intel" || !r.Laptop || len(r.KeyDrivers) != 1 || !strings.Contains(r.ChipsetPackage, "10.1.19") {
		t.Fatalf("intel report = %+v", r)
	}
}

func TestTPMAndSecurityReadOnly(t *testing.T) {
	devs := []pnp.Device{{InstanceID: `ACPI\STM0125\1`, Service: "TPM", Present: true, HardwareIDs: []string{`ACPI\STM0125`}, CompatibleIDs: []string{`ACPI\MSFT0101`}}}
	if s := TPMState(devs); s != "present" {
		t.Fatalf("tpm = %s", s)
	}
	if s := TPMState(nil); s != "absent" {
		t.Fatalf("tpm none = %s", s)
	}
	orig := pnp.Enumerate
	pnp.Enumerate = func(bool) ([]pnp.Device, error) { return devs, nil }
	defer func() { pnp.Enumerate = orig }()
	tc := newCtx(t, false)
	_ = tc.FReg.Set("HKLM", `SYSTEM\CurrentControlSet\Control\SecureBoot\State`, "UEFISecureBootEnabled", core.Dword(1))
	tc.Runner.Responses["ps:Win32_DeviceGuard"] = core.FakeResponse{Out: `{"VirtualizationBasedSecurityStatus":2,"SecurityServicesRunning":[2],"AvailableSecurityProperties":[1,3]}`}
	s := ReadSecurity(tc.Ctx)
	if s.SecureBoot != "on" || s.VBS != "running" || s.HVCI != "running" || s.DMAProtect != "available" || !s.FaceitReady {
		t.Fatalf("security = %+v", s)
	}
	if len(tc.FReg.Data) != 1 {
		t.Fatal("security read must not write")
	}
}

func TestAnalyzeAndChecks(t *testing.T) {
	orig := pnp.Enumerate
	pnp.Enumerate = func(bool) ([]pnp.Device, error) { return ghostFixture, nil }
	defer func() { pnp.Enumerate = orig }()
	DiskFree = func(string) (uint64, uint64, error) { return 5 << 30, 500 << 30, nil }
	defer func() { DiskFree = diskFree }()
	tc := newCtx(t, false)
	_ = tc.FReg.Set("HKLM", ntCurrentVersion, "ProductName", core.String("Windows 10 Pro"))
	_ = tc.FReg.Set("HKLM", ntCurrentVersion, "CurrentBuildNumber", core.String("26100"))
	_ = tc.FReg.Set("HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired`, "x", core.Dword(1))
	tc.Runner.Responses["ps:Win32_DeviceGuard"] = core.FakeResponse{Out: `{"VirtualizationBasedSecurityStatus":0}`}
	a := Analyze(tc.Ctx)
	if a.OS.Product != "Windows 11 Pro" || len(a.PendingReboot) != 1 || len(a.Warnings) < 3 {
		t.Fatalf("analysis = %+v", a)
	}
	fs, _ := checkState(tc.Ctx)
	ids := ""
	for _, f := range fs {
		ids += f.ID + ","
	}
	if !strings.Contains(ids, "pending-reboot") || !strings.Contains(ids, "low-disk") {
		t.Fatalf("state findings = %s", ids)
	}
	gf, _ := checkGhosts(tc.Ctx)
	if len(gf) != 1 || gf[0].ID != "ghost-nics" {
		t.Fatalf("ghost findings = %+v", gf)
	}
}

var defaultSvc = winsvc.Default

// Older versions wrote these three values. They are no longer offered, but a
// backup made by such a version must still be undone.
func TestRetiredTweaksStayRestorable(t *testing.T) {
	old := []struct {
		id, path, name, before, after string
		want                          core.RegValue
	}{
		{"power-throttling-off", `SYSTEM\CurrentControlSet\Control\Power\PowerThrottling`, "PowerThrottlingOff",
			`{"exists":false}`, `{"exists":true,"type":"DWORD","num":1}`, core.Absent()},
		{"mmcss-system-responsiveness-10", `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile`, "SystemResponsiveness",
			`{"exists":true,"type":"DWORD","num":20}`, `{"exists":true,"type":"DWORD","num":10}`, core.Dword(20)},
		{"global-timer-resolution-requests", `SYSTEM\CurrentControlSet\Control\Session Manager\kernel`, "GlobalTimerResolutionRequests",
			`{"exists":false}`, `{"exists":true,"type":"DWORD","num":1}`, core.Absent()},
	}
	if len(old) != len(retiredTweaks) {
		t.Fatalf("%d retired tweaks, %d tested", len(retiredTweaks), len(old))
	}
	tc := newCtx(t, true)
	st, err := tc.Journal()
	if err != nil {
		t.Fatal(err)
	}
	var entries []string
	for i, o := range old {
		for _, tw := range Catalog() {
			if tw.ID == o.id {
				t.Errorf("%s is still offered", o.id)
			}
		}
		if _, err := Select(Selection{IDs: []string{o.id}}); !errors.Is(err, cli.ErrUsage) || !strings.Contains(err.Error(), "no longer offered") {
			t.Errorf("--id %s: %v", o.id, err)
		}
		key, _ := json.Marshal(o.path)
		side := func(v string) string {
			return fmt.Sprintf(`{"hive":"HKLM","path":%s,"name":%q,"value":%s}`, key, o.name, v)
		}
		entries = append(entries, fmt.Sprintf(`{"seq":%d,"kind":"registry","target":"HKLM","before":%s,"after":%s,"state":"applied","time":"2026-12-16T10:00:00Z"}`,
			i+1, side(o.before), side(o.after)))
	}
	_ = tc.FReg.Set("HKLM", old[0].path, old[0].name, core.Dword(1))
	_ = tc.FReg.Set("HKLM", old[1].path, old[1].name, core.Dword(10))
	_ = tc.FReg.Set("HKLM", old[2].path, old[2].name, core.Dword(1))
	doc := `{"id":"20261216-100000-abcd","command":"windows tweaks apply","created":"2026-12-16T10:00:00Z","host":"x","entries":[` + strings.Join(entries, ",") + `]}`
	if err := os.WriteFile(filepath.Join(st.Dir, "20261216-100000-abcd.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	res := rollbackLast(t, tc)
	if len(res) != len(old) {
		t.Fatalf("rollback = %+v", res)
	}
	for _, r := range res {
		if !r.OK {
			t.Errorf("rollback %s: %s", r.Target, r.Error)
		}
	}
	for _, o := range old {
		if v, _ := tc.FReg.Get("HKLM", o.path, o.name); !v.Equal(o.want) {
			t.Errorf("%s = %v after rollback, want %v", o.name, v, o.want)
		}
	}
}

func TestSecureBootCertificates(t *testing.T) {
	const state, serv = `SYSTEM\CurrentControlSet\Control\SecureBoot\State`, `SYSTEM\CurrentControlSet\Control\SecureBoot\Servicing`
	orig := pnp.Enumerate
	pnp.Enumerate = func(bool) ([]pnp.Device, error) { return nil, nil }
	defer func() { pnp.Enumerate = orig }()
	for _, tt := range []struct {
		on             uint64
		status         string
		errCode        uint64
		sev            advice.Severity
		wantNoFinding  bool
		wantCertStatus string
	}{
		{1, "Updated", 0, "", true, "updated"},
		{1, "InProgress", 0, advice.Info, false, "in-progress"},
		{1, "NotStarted", 0, advice.Info, false, "not-started"},
		{1, "NotStarted", 0x8007015E, advice.Suggest, false, "not-started"},
		{1, "", 0, "", true, "unknown"},
		{0, "NotStarted", 0, "", true, ""}, // Secure Boot off is the finding that matters
	} {
		tc := newCtx(t, false)
		_ = tc.FReg.Set("HKLM", state, "UEFISecureBootEnabled", core.Dword(uint32(tt.on)))
		if tt.status != "" {
			_ = tc.FReg.Set("HKLM", serv, "UEFICA2023Status", core.String(tt.status))
			_ = tc.FReg.Set("HKLM", serv, "UEFICA2023Error", core.Dword(uint32(tt.errCode)))
		}
		got := ""
		if cert := ReadSecurity(tc.Ctx).Cert; cert != nil {
			got = cert.Status
		}
		if got != tt.wantCertStatus {
			t.Errorf("%q: status %q, want %q", tt.status, got, tt.wantCertStatus)
		}
		fs, _ := checkSecurity(tc.Ctx)
		var hit *advice.Finding
		for i := range fs {
			if fs[i].ID == "secure-boot-certificates" {
				hit = &fs[i]
			}
		}
		if (hit == nil) != tt.wantNoFinding || (hit != nil && hit.Severity != tt.sev) {
			t.Errorf("%+v: finding %+v", tt, hit)
		}
	}
}

const bcdFixture = `
Windows Boot Loader
-------------------
identifier              {current}
device                  partition=C:
path                    \WINDOWS\system32\winload.efi
useplatformclock        %s
disabledynamictick      %s
nx                      OptIn
`

func TestBootClock(t *testing.T) {
	if got := ParseBootClock("nx OptIn\r\npath x\r\n"); len(got) != 0 {
		t.Errorf("clean entry: %+v", got)
	}
	for _, no := range []string{"No", "Hayır", "Hay\ufffdr", "n\xc6o", "Nein"} {
		if got := ParseBootClock(fmt.Sprintf(bcdFixture, no, no)); len(got) != 0 {
			t.Errorf("%q read as on: %+v", no, got)
		}
	}
	tc := newCtx(t, false)
	if fs, err := checkBootClock(tc.Ctx); err != nil || fs != nil || len(tc.Runner.Calls) != 0 {
		t.Errorf("without administrator rights: %v %v %v", fs, err, tc.Runner.Calls)
	}
	tc.Elevated = true
	for word, sev := range map[string]advice.Severity{"Yes": advice.Warning, "Evet": advice.Warning, "Oo": advice.Info} {
		tc.Runner.Responses["bcdedit.exe /enum {current}"] = core.FakeResponse{Out: fmt.Sprintf(bcdFixture, word, word)}
		fs, err := checkBootClock(tc.Ctx)
		if err != nil || len(fs) != 2 || fs[0].Severity != sev || fs[1].Severity != advice.Info {
			t.Errorf("%s: %+v %v", word, fs, err)
		}
	}
	for _, c := range tc.Runner.Calls {
		if c != "bcdedit.exe /enum {current}" {
			t.Errorf("boot options may only be read, got %q", c)
		}
	}
}
