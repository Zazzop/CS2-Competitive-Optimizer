package cs2

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

func TestSplitLaunch(t *testing.T) {
	toks := SplitLaunch(`-novid -freq 240 +fps_max 0 +exec "auto exec" -threads 8 -tickrate 128`)
	got := []string{}
	for _, tk := range toks {
		got = append(got, tk.String())
	}
	want := "-novid|-freq 240|+fps_max 0|+exec auto exec|-threads 8|-tickrate 128"
	if strings.Join(got, "|") != want {
		t.Fatalf("got %q", strings.Join(got, "|"))
	}
	// negative numbers are arguments, not options
	if tk := SplitLaunch("+volume -1"); len(tk) != 1 || tk[0].Args[0] != "-1" {
		t.Fatalf("negative number handling: %+v", tk)
	}
}

func TestAnalyzeLaunch(t *testing.T) {
	a := AnalyzeLaunch("-novid -high -threads 8 -freq 240 +cl_updaterate 128 -allow_third_party_software -foo -freq 240")
	verdicts := map[string]Verdict{}
	for _, o := range a.Options {
		verdicts[o.Token.Name] = o.Verdict
	}
	if verdicts["-threads"] != Redundant || verdicts["-allow_third_party_software"] != Harmful {
		t.Errorf("verdicts = %v", verdicts)
	}
	if verdicts["+cl_updaterate"] != Deprecated || verdicts["-novid"] != Redundant || verdicts["-foo"] != Unknown {
		t.Errorf("classification wrong: %v", verdicts)
	}
	if a.Recommended != "-freq 240 -foo" {
		t.Errorf("recommended = %q", a.Recommended)
	}
	if len(a.Duplicates) != 1 || a.Duplicates[0] != "-freq" {
		t.Errorf("duplicates = %v", a.Duplicates)
	}
	if empty := AnalyzeLaunch(""); empty.Recommended != "" || len(empty.Options) != 0 {
		t.Errorf("empty analysis: %+v", empty)
	}
}

// -noreflex and -noantilag are the player's choice: the evidence is mixed, so
// --clean must never strip them, whatever else it removes.
func TestLowLatencyOffIsKeptByClean(t *testing.T) {
	a := AnalyzeLaunch("-novid -noreflex -threads 8 -NOANTILAG -insecure +r_drawparticles 0")
	if a.Recommended != "-noreflex -NOANTILAG" {
		t.Errorf("recommended = %q", a.Recommended)
	}
	for _, o := range a.Options {
		if (o.Token.Name == "-noreflex" || o.Token.Name == "-NOANTILAG") && (o.Verdict != Neutral || o.Class != "E") {
			t.Errorf("%s = %s/%s, want neutral/E", o.Token.Name, o.Verdict, o.Class)
		}
	}
}

func TestLowLatencyOffOption(t *testing.T) {
	defer func() { GPUVendorFunc = nil }()
	for _, c := range []struct{ vendor, opts, want string }{
		{"NVIDIA", "-noreflex", optNoReflex}, {"NVIDIA", "-noantilag", ""}, {"NVIDIA", "-high", ""},
		{"AMD", "-noantilag", optNoAntiLag}, {"AMD", "-noreflex", ""},
		{"", "-NoReflex", optNoReflex}, {"", "-noantilag", optNoAntiLag}, {"", "", ""},
	} {
		GPUVendorFunc = func(*cli.Ctx) (string, error) { return c.vendor, nil }
		if got := lowLatencyOffOption(nil, c.opts); got != c.want {
			t.Errorf("%s %q = %q, want %q", c.vendor, c.opts, got, c.want)
		}
	}
}

// With -noreflex set, neither the scan, nor the video comparison, nor
// 'pro apply' may push Reflex; the driver's Low Latency Mode is mentioned.
func TestNoReflexPushWhenReflexIsOff(t *testing.T) {
	tc, video, local, _ := fakeInstall(t)
	b, _ := os.ReadFile(local)
	if err := os.WriteFile(local, []byte(strings.Replace(string(b), "-novid", "-noreflex", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := analyzeVideo(tc.Ctx, video, "balanced", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range a.Diffs {
		if d.Key == keyLowLatency {
			t.Errorf("Reflex suggested although -noreflex is set: %+v", d)
		}
	}
	if !strings.Contains(strings.Join(a.Notes, " "), "Low Latency Mode") {
		t.Errorf("no hint about the driver setting: %v", a.Notes)
	}
	fs, err := checkLaunch(tc.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range fs {
		if f.ID == "launch-noreflex" {
			found = true
			if f.Severity != "info" || f.Fix != "" {
				t.Errorf("-noreflex finding = %+v", f)
			}
		}
	}
	if !found {
		t.Error("-noreflex is not explained")
	}
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	if err := runProApply(tc.Ctx, []string{"low-latency"}); err != nil {
		t.Fatal(err)
	}
	v, _ := LoadVideo(video)
	if v.Get(keyLowLatency) != "0" || v.Get("setting.mat_vsync") != "0" {
		t.Errorf("r_low_latency = %s, V-Sync = %s", v.Get(keyLowLatency), v.Get("setting.mat_vsync"))
	}
}

const videoFixture = `"video.cfg"
{
	"Version"		"17"
	"setting.defaultres"		"1024"
	"setting.defaultresheight"		"768"
	"setting.refreshrate_numerator"		"144"
	"setting.refreshrate_denominator"		"1"
	"setting.mat_vsync"		"1"
	"setting.r_low_latency"		"0"
	"setting.fullscreen"		"1"
	"setting.msaa_samples"		"8"
	"setting.videocfg_shadow_quality"		"3"
}
`

// fakeInstall builds a Steam tree with CS2 and one user and returns the ctx.
func fakeInstall(t *testing.T) (*cli.TestCtx, string, string, string) {
	t.Helper()
	root := t.TempDir()
	steamDir := filepath.Join(root, "Steam")
	mk := func(p, data string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join(steamDir, "steamapps", "appmanifest_730.acf"), `"AppState" { "installdir" "Counter-Strike Global Offensive" }`)
	gameDir := filepath.Join(steamDir, "steamapps", "common", "Counter-Strike Global Offensive", "game")
	mk(filepath.Join(gameDir, "bin", "win64", "cs2.exe"), "MZ")
	cfgDir := filepath.Join(steamDir, "userdata", "39734274", "730", "local", "cfg")
	video := filepath.Join(cfgDir, "cs2_video.txt")
	mk(video, videoFixture)
	local := filepath.Join(steamDir, "userdata", "39734274", "config", "localconfig.vdf")
	mk(local, `"UserLocalConfigStore" { "Software" { "Valve" { "Steam" { "apps" { "730" { "LaunchOptions" "-novid -threads 8 -freq 240" "LastPlayed" "1" } } } } } }`)
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Cfg.SteamPath = steamDir
	processLister = func() ([]core.Proc, error) { return []core.Proc{{Name: "explorer.exe"}}, nil }
	t.Cleanup(func() { processLister = core.ListProcesses })
	return tc, video, local, filepath.Join(gameDir, "csgo", "cfg")
}

func TestVideoAnalyzeAndProfileApplyWithRollback(t *testing.T) {
	tc, video, _, _ := fakeInstall(t)
	MaxRefreshAtFunc = func(_ *cli.Ctx, w, h int) (int, error) {
		if w == 1024 && h == 768 || w == 1280 && h == 960 {
			return 240, nil
		}
		return 0, nil
	}
	defer func() { MaxRefreshAtFunc = nil }()

	a, err := analyzeVideo(tc.Ctx, video, "balanced", false)
	if err != nil {
		t.Fatal(err)
	}
	differs := map[string]bool{}
	for _, d := range a.Diffs {
		differs[d.Key] = d.Differs
		if d.Impact == ImpactPreference {
			t.Errorf("preference key %s included without --preferences", d.Key)
		}
	}
	if !differs["setting.mat_vsync"] || !differs["setting.r_low_latency"] || differs["setting.fullscreen"] {
		t.Errorf("diffs wrong: %v", differs)
	}
	if !strings.Contains(strings.Join(a.Notes, " "), "monitor supports 240 Hz at 1024x768") {
		t.Errorf("refresh mismatch not reported: %v", a.Notes)
	}

	// Preview: nothing written.
	orig, _ := os.ReadFile(video)
	if err := runProApply(tc.Ctx, []string{"low-latency"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(video); string(b) != string(orig) {
		t.Fatal("preview modified the file")
	}

	// Apply as admin with --yes.
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	if err := runProApply(tc.Ctx, []string{"low-latency", "--res", "1280x960"}); err != nil {
		t.Fatal(err)
	}
	v, err := LoadVideo(video)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"setting.mat_vsync": "0", "setting.r_low_latency": "2", "setting.msaa_samples": "0",
		"setting.refreshrate_numerator": "240", "setting.defaultres": "1280", "Version": "17"} {
		if got := v.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	// Rollback restores the original bytes exactly.
	st, _ := tc.Journal()
	ss, _ := st.Sessions()
	if len(ss) != 1 {
		t.Fatalf("sessions = %d", len(ss))
	}
	for _, r := range ss[0].Rollback(tc) {
		if !r.OK {
			t.Fatalf("rollback: %+v", r)
		}
	}
	if b, _ := os.ReadFile(video); string(b) != string(orig) {
		t.Fatal("rollback did not restore cs2_video.txt byte-exact")
	}
}

func TestProApplyRefusesWhileCS2Running(t *testing.T) {
	tc, video, _, _ := fakeInstall(t)
	processLister = func() ([]core.Proc, error) { return []core.Proc{{Name: "CS2.EXE"}}, nil }
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	orig, _ := os.ReadFile(video)
	err := runProApply(tc.Ctx, []string{"max-fps"})
	if err == nil || !strings.Contains(err.Error(), "CS2 is running") {
		t.Fatalf("expected refusal, got %v", err)
	}
	if b, _ := os.ReadFile(video); string(b) != string(orig) {
		t.Fatal("file changed while CS2 running")
	}
}

func TestProApplyNonAdmin(t *testing.T) {
	tc, _, _, _ := fakeInstall(t)
	tc.Opts.Apply, tc.Opts.Yes = true, true
	if err := runProApply(tc.Ctx, []string{"balanced"}); !errors.Is(err, cli.ErrNeedAdmin) {
		t.Fatalf("expected ErrNeedAdmin, got %v", err)
	}
}

func TestLaunchSetCleanAndRollback(t *testing.T) {
	tc, _, local, _ := fakeInstall(t)
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	orig, _ := os.ReadFile(local)
	if err := runLaunchSet(tc.Ctx, []string{"--clean"}); err != nil {
		t.Fatal(err)
	}
	got, _, err := readLaunchOptions(local)
	if err != nil || got != "-freq 240" {
		t.Fatalf("launch options after clean = %q %v", got, err)
	}
	// LastPlayed and structure preserved
	b, _ := os.ReadFile(local)
	if !strings.Contains(string(b), `"LastPlayed"`) {
		t.Fatal("other keys lost")
	}
	st, _ := tc.Journal()
	ss, _ := st.Sessions()
	ss[0].Rollback(tc)
	if b, _ := os.ReadFile(local); string(b) != string(orig) {
		t.Fatal("rollback failed")
	}
	if err := runLaunchSet(tc.Ctx, []string{"--clean", "--clear"}); !errors.Is(err, cli.ErrUsage) {
		t.Fatalf("conflicting flags must be usage error, got %v", err)
	}
}

func TestSetAutoexecConvarsPreservesUserLines(t *testing.T) {
	in := "// my binds\nbind \"mouse4\" \"+voice\"\nfps_max 300\n\n"
	out, ch := setAutoexecConvars(in, map[string]string{"fps_max": "0", "cl_hud_telemetry_ping_show": "1"})
	if !ch {
		t.Fatal("expected change")
	}
	if !strings.Contains(out, `bind "mouse4" "+voice"`) || !strings.Contains(out, "fps_max 0") ||
		!strings.Contains(out, "cl_hud_telemetry_ping_show 1") || strings.Contains(out, "fps_max 300") {
		t.Fatalf("bad output:\n%s", out)
	}
	if _, ch := setAutoexecConvars(out, map[string]string{"fps_max": "0"}); ch {
		t.Fatal("idempotent re-apply must be a no-op")
	}
	if autoexecValue(out, "fps_max") != "0" || autoexecValue("", "fps_max") != "(not set)" {
		t.Fatal("autoexecValue wrong")
	}
}

func TestValidateProfileRejectsInjection(t *testing.T) {
	bad := []Profile{
		{ID: "x", Video: map[string]string{"setting.mat_vsync": "0\n\"evil\" \"1\""}},
		{ID: "x", Video: map[string]string{"setting.unknown": "1"}},
		{ID: "x", Autoexec: map[string]string{"bind": "1"}},
		{ID: "../evil"},
	}
	for i, p := range bad {
		if err := ValidateProfile(p); err == nil {
			t.Errorf("profile %d accepted", i)
		}
	}
	for _, p := range builtinProfiles {
		if err := ValidateProfile(p); err != nil {
			t.Errorf("built-in %s invalid: %v", p.ID, err)
		}
	}
}

func TestIntegrity(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "cs2_video.txt"), []byte(`"video.cfg" { "r_citadel_x" "1" }`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "cs2_machine_convars.vcfg"), []byte(`"config" { "convars" {`), 0o644)
	ro := filepath.Join(dir, "cs2_user_convars_0_slot0.vcfg")
	_ = os.WriteFile(ro, []byte(`"config" { }`), 0o444)
	issues := CheckIntegrity(dir, "")
	var s []string
	for _, i := range issues {
		s = append(s, i.File+":"+i.Problem)
	}
	joined := strings.Join(s, "\n")
	for _, want := range []string{"Deadlock", "corrupt", "read-only"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	_ = os.Chmod(ro, 0o644)
}

func TestGSIConfigAndTracker(t *testing.T) {
	cfg := GSIConfig(3000, "tok")
	if !strings.Contains(cfg, `"uri"		"http://127.0.0.1:3000/gsi"`) || strings.Contains(cfg, "allplayers") {
		t.Fatalf("bad GSI config:\n%s", cfg)
	}
	tr := &GSITracker{}
	var p GSIPayload
	mustJSON(t, `{"map":{"name":"de_mirage","mode":"competitive","phase":"live"},"round":{"phase":"live"},"player":{"activity":"playing","state":{"health":100},"match_stats":{"kills":0,"deaths":0}}}`, &p)
	ev := tr.Update(p, timeZero)
	if len(ev) < 3 {
		t.Fatalf("expected initial events, got %+v", ev)
	}
	mustJSON(t, `{"round":{"phase":"live","bomb":"planted"},"player":{"activity":"playing","state":{"health":0},"match_stats":{"kills":1,"deaths":1}}}`, &p)
	ev = tr.Update(p, timeZero)
	types := ""
	for _, e := range ev {
		types += e.Type + ","
	}
	if !strings.Contains(types, "bomb") || !strings.Contains(types, "player") || !strings.Contains(types, "stats") {
		t.Fatalf("events = %+v", ev)
	}
}

func TestJournalAllowsOnlyManagedFiles(t *testing.T) {
	tc := cli.NewTestCtx(t.TempDir(), "", false)
	tc.Elevated = true
	ss, err := tc.Session()
	if err != nil {
		t.Fatal(err)
	}
	err = journal.WriteFile(tc, ss, `C:\Windows\System32\drivers\etc\hosts`, []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("expected allowlist refusal, got %v", err)
	}
}

func TestProApplyKeepsRefreshWhenResolutionNotOffered(t *testing.T) {
	tc, video, _, _ := fakeInstall(t)
	// Monitor offers 240 Hz only at its native mode; CS2 runs 1024x768.
	MaxRefreshAtFunc = func(_ *cli.Ctx, w, h int) (int, error) {
		if w == 1920 && h == 1080 {
			return 240, nil
		}
		return 0, nil
	}
	defer func() { MaxRefreshAtFunc = nil }()
	tc.Opts.Apply, tc.Opts.Yes, tc.Elevated = true, true, true
	if err := runProApply(tc.Ctx, []string{"balanced"}); err != nil {
		t.Fatal(err)
	}
	v, _ := LoadVideo(video)
	if got := v.Get("setting.refreshrate_numerator"); got != "144" {
		t.Fatalf("refresh must stay 144 when 1024x768 is not a monitor mode, got %s", got)
	}
	if !strings.Contains(tc.Stderr.String(), "refresh rate left unchanged") {
		t.Fatal("missing warning")
	}
}

func TestConfigCommands(t *testing.T) {
	for in, want := range map[string]string{
		`fps_max 0 // cap`:                    "fps_max,0",
		`bind "k" "cl_crosshairsize 2; jump"`: "bind,k,cl_crosshairsize 2; jump",
		`a 1;b "x y" ;; c`:                    "a,1|b,x y|c",
		`// only a comment`:                   "",
		`say "http://x"`:                      "say,http://x",
		`bind k ""`:                           "bind,k,",
		"rate 1\r":                            "rate,1",
	} {
		var got []string
		for _, cmd := range configCommands(in) {
			got = append(got, strings.Join(cmd, ","))
		}
		if s := strings.Join(got, "|"); s != want {
			t.Errorf("%q: got %q, want %q", in, s, want)
		}
	}
}

func TestObsoleteConvarsInConfigs(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("autoexec.cfg", "// cl_crosshairsize 1\nfps_max 400\nCL_UpdateRate 128\nbind \"k\" \"viewmodel_fov 68; cl_righthand 0\"\nexec sub/crosshair\nexec ../outside\nexec missing\n")
	write("sub/crosshair.cfg", "cl_crosshair_length 4\ncl_crosshairgap -2\nexec autoexec\n")
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "outside.cfg"), []byte("cl_updaterate 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, i := range checkConfigFile(dir, "autoexec.cfg", 0, map[string]bool{}) {
		got = append(got, i.File+" "+strings.Fields(i.Problem)[1]+strings.Fields(i.Problem)[2])
	}
	want := "autoexec.cfg 3:CL_UpdateRate|autoexec.cfg 4:cl_righthand|sub/crosshair.cfg 2:cl_crosshairgap"
	if s := strings.Join(got, "|"); s != want {
		t.Fatalf("got  %q\nwant %q", s, want)
	}
	for name := range autoexecAllowed {
		if _, bad := obsoleteConvars[name]; bad {
			t.Errorf("cs2opt itself writes %s, which is listed as obsolete", name)
		}
	}
}

func TestBoostIsOnlyWrittenForNvidia(t *testing.T) {
	defer func() { GPUVendorFunc = nil }()
	base, err := LoadProfile(nil, "low-latency")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		vendor string
		err    error
		want   string
	}{{"NVIDIA", nil, "2"}, {"AMD", nil, "1"}, {"Intel", nil, "1"}, {"", nil, "2"}, {"AMD", errors.New("no CIM"), "2"}} {
		GPUVendorFunc = func(*cli.Ctx) (string, error) { return c.vendor, c.err }
		if got := forGPU(nil, base).Video["setting.r_low_latency"]; got != c.want {
			t.Errorf("%q %v: r_low_latency = %s, want %s", c.vendor, c.err, got, c.want)
		}
	}
	if base.Video["setting.r_low_latency"] != "2" {
		t.Error("the built-in profile was modified")
	}
}
