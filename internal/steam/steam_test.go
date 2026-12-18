package steam

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zazzop/cs2opt/internal/core"
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeSteam builds a Steam root plus a second library that holds CS2.
func fakeSteam(t *testing.T, withExe bool) (steamDir, lib2 string, reg *core.FakeRegistry) {
	root := t.TempDir()
	steamDir = filepath.Join(root, "Steam")
	lib2 = filepath.Join(root, "SteamLibrary")
	esc := func(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }
	write(t, filepath.Join(steamDir, "steamapps", "libraryfolders.vdf"), `"libraryfolders"
{
	"0" { "path" "`+esc(steamDir)+`" "apps" { "228980" "1" } }
	"1" { "path" "`+esc(lib2)+`" "apps" { "730" "38458243072" } }
}`)
	write(t, filepath.Join(lib2, "steamapps", "appmanifest_730.acf"), `"AppState"
{
	"appid"		"730"
	"installdir"		"Counter-Strike Global Offensive"
	"buildid"		"21000000"
}`)
	if withExe {
		write(t, filepath.Join(lib2, "steamapps", "common", "Counter-Strike Global Offensive", "game", "bin", "win64", "cs2.exe"), "MZ")
	}
	write(t, filepath.Join(steamDir, "config", "loginusers.vdf"), `"users"
{
	"76561198000000001" { "AccountName" "a" "PersonaName" "older" "MostRecent" "0" }
	"76561198000000002" { "AccountName" "b" "PersonaName" "player" "MostRecent" "1" }
}`)
	// account id of ...002 = 76561198000000002 - 76561197960265728 = 39734274
	write(t, filepath.Join(steamDir, "userdata", "39734274", "730", "local", "cfg", "cs2_video.txt"), `"video.cfg" { }`)
	reg = core.NewFakeRegistry()
	_ = reg.Set("HKCU", `Software\Valve\Steam`, "SteamPath", core.String(filepath.ToSlash(steamDir)))
	return
}

func TestDetectFullInstall(t *testing.T) {
	steamDir, lib2, reg := fakeSteam(t, true)
	in, err := Detect(reg, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(in.SteamPath, steamDir) || len(in.Libraries) != 2 || !strings.EqualFold(in.CS2Library, lib2) {
		t.Fatalf("libraries wrong: %+v", in)
	}
	if !strings.HasSuffix(in.CS2Exe, `game\bin\win64\cs2.exe`) || in.BuildID != "21000000" {
		t.Fatalf("cs2 paths wrong: %+v", in)
	}
	u, err := in.PrimaryUser("")
	if err != nil || u.AccountID != "39734274" || u.Persona != "player" || !u.CfgExists {
		t.Fatalf("primary user wrong: %+v %v", u, err)
	}
	if !strings.HasSuffix(in.LocalConfigPath(u), `userdata\39734274\config\localconfig.vdf`) {
		t.Fatalf("localconfig path: %s", in.LocalConfigPath(u))
	}
	if _, err := in.PrimaryUser("123"); err == nil {
		t.Fatal("unknown explicit user must error")
	}
}

func TestDetectMissingExe(t *testing.T) {
	_, _, reg := fakeSteam(t, false)
	in, err := Detect(reg, "")
	if !errors.Is(err, ErrCS2NotFound) || in == nil {
		t.Fatalf("expected ErrCS2NotFound with partial install, got %v", err)
	}
}

func TestSteamNotFound(t *testing.T) {
	t.Setenv("ProgramFiles(x86)", t.TempDir())
	if _, err := Detect(core.NewFakeRegistry(), ""); !errors.Is(err, ErrSteamNotFound) {
		t.Fatalf("expected ErrSteamNotFound, got %v", err)
	}
}

func TestAccountID(t *testing.T) {
	if id, ok := AccountID("76561198000000002"); !ok || id != "39734274" {
		t.Fatalf("got %s %v", id, ok)
	}
	if _, ok := AccountID("garbage"); ok {
		t.Fatal("garbage accepted")
	}
}

func TestIsManagedFile(t *testing.T) {
	ok := []string{
		`C:\Steam\userdata\1\config\localconfig.vdf`,
		`C:\Steam\userdata\1\730\local\cfg\cs2_video.txt`,
		`C:\Steam\userdata\1\730\local\cfg\cs2_user_convars_0_slot0.vcfg`,
		`D:\Lib\steamapps\common\Counter-Strike Global Offensive\game\csgo\cfg\autoexec.cfg`,
		`D:\Lib\steamapps\common\Counter-Strike Global Offensive\game\csgo\cfg\gamestate_integration_cs2opt.cfg`,
	}
	bad := []string{
		`C:\Windows\System32\drivers\etc\hosts`,
		`D:\Lib\steamapps\common\Counter-Strike Global Offensive\game\bin\win64\cs2.exe`,
		`C:\Steam\userdata\1\730\local\cfg\evil.dll`,
		`C:\Steam\config\localconfig.vdf`,
	}
	for _, p := range ok {
		if !IsManagedFile(p) {
			t.Errorf("should be managed: %s", p)
		}
	}
	for _, p := range bad {
		if IsManagedFile(p) {
			t.Errorf("must not be managed: %s", p)
		}
	}
}
