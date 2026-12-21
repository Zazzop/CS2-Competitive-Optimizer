package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/cs2"
	"github.com/Zazzop/cs2opt/internal/hw"
	"github.com/Zazzop/cs2opt/internal/win"
)

type noLive struct{}

func (noLive) Apply(string) error { return nil }

// fakeCS2 creates a Steam tree with one player who keeps -noreflex and V-Sync.
func fakeCS2(t *testing.T) (steamDir, launch, video string) {
	t.Helper()
	steamDir = filepath.Join(t.TempDir(), "Steam")
	user := filepath.Join(steamDir, "userdata", "39734274")
	launch = filepath.Join(user, "config", "localconfig.vdf")
	video = filepath.Join(user, "730", "local", "cfg", "cs2_video.txt")
	game := filepath.Join(steamDir, "steamapps", "common", "Counter-Strike Global Offensive", "game")
	for p, data := range map[string]string{
		filepath.Join(steamDir, "steamapps", "appmanifest_730.acf"): `"AppState" { "installdir" "Counter-Strike Global Offensive" }`,
		filepath.Join(game, "bin", "win64", "cs2.exe"):              "MZ",
		launch: `"UserLocalConfigStore" { "Software" { "Valve" { "Steam" { "apps" { "730" { "LaunchOptions" "-novid -noreflex -freq 240" } } } } } }`,
		video:  "\"video.cfg\"\n{\n\t\"setting.mat_vsync\"\t\t\"1\"\n\t\"setting.r_low_latency\"\t\t\"0\"\n\t\"setting.msaa_samples\"\t\t\"8\"\n}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return steamDir, launch, video
}

// No default step may change the game's own settings or the power plan: both
// are the player's choice (--cs2-settings, 'cs2opt power set').
func TestOptimizeStepsLeaveGameAndPowerPlanAlone(t *testing.T) {
	for _, p := range optProfiles {
		for _, s := range p.Steps {
			if slices.Contains([]string{"cs2", "pro", "power"}, s.Argv[0]) {
				t.Errorf("%s changes %q by default", p.ID, strings.Join(s.Argv, " "))
			}
		}
		if len(p.CS2Steps) == 0 {
			t.Errorf("%s has no --cs2-settings steps", p.ID)
		}
		for _, s := range p.CS2Steps {
			if s.Argv[0] == "power" {
				t.Errorf("%s changes the power plan", p.ID)
			}
		}
	}
}

func TestOptimizeChangesCS2OnlyWhenAsked(t *testing.T) {
	if game, steam := cs2.Running(); game || steam {
		t.Skip("Steam or CS2 is running: its config files cannot be written")
	}
	oldLive := win.Live
	win.Live = noLive{}
	hw.ResetCache()
	defer func() { win.Live = oldLive; hw.ResetCache() }()
	steamDir, launch, video := fakeCS2(t)
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	launch0, video0 := read(launch), read(video)
	a := Build()
	dir := t.TempDir()

	for _, id := range []string{"competitive", "low-latency", "max-fps"} {
		tc := jsonCtx(t, dir)
		tc.Cfg.SteamPath = steamDir
		if code := a.Execute(tc.Ctx, []string{"optimize", "--profile", id, "--no-restore-point"}); code != cli.ExitOK {
			t.Fatalf("%s: exit %d: %s", id, code, tc.Stderr.String())
		}
		if len(tc.FReg.Data) == 0 {
			t.Errorf("%s: no Windows setting was applied", id)
		}
		if read(launch) != launch0 || read(video) != video0 {
			t.Fatalf("%s changed CS2's settings without --cs2-settings", id)
		}
		if !strings.Contains(tc.Stderr.String(), "--cs2-settings") {
			t.Errorf("%s does not say that CS2's settings were left alone", id)
		}
	}

	tc := jsonCtx(t, t.TempDir())
	tc.Cfg.SteamPath = steamDir
	if code := a.Execute(tc.Ctx, []string{"optimize", "--profile", "max-fps", "--no-restore-point", "--cs2-settings"}); code != cli.ExitOK {
		t.Fatalf("exit %d: %s", code, tc.Stderr.String())
	}
	if got := read(launch); !strings.Contains(got, `"-noreflex -freq 240"`) {
		t.Errorf("launch options: %s", got)
	}
	v, err := cs2.LoadVideo(video)
	if err != nil {
		t.Fatal(err)
	}
	if v.Get("setting.mat_vsync") != "0" || v.Get("setting.msaa_samples") != "0" || v.Get("setting.r_low_latency") != "0" {
		t.Errorf("video settings: %s", read(video))
	}
	if code := a.Execute(tc.Ctx, []string{"rollback", "--last"}); code != cli.ExitOK {
		t.Fatalf("rollback: exit %d: %s", code, tc.Stderr.String())
	}
	if read(launch) != launch0 || read(video) != video0 {
		t.Error("rollback did not restore CS2's files byte for byte")
	}
}
