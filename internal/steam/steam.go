// Package steam discovers the Steam installation, its library folders, the
// CS2 install and the local Steam users' CS2 config directories.
package steam

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/vdf"
)

// CS2AppID is Counter-Strike 2's Steam app id.
const CS2AppID = "730"

// steamID64Base converts SteamID64 <-> 32-bit account id.
const steamID64Base = 76561197960265728

// User is a Steam account that has logged in on this PC.
type User struct {
	SteamID64  string `json:"steamId64"`
	AccountID  string `json:"accountId"`
	Persona    string `json:"persona,omitempty"`
	MostRecent bool   `json:"mostRecent"`
	// CfgDir is userdata\<accountid>\730\local\cfg (may not exist yet).
	CfgDir    string `json:"cfgDir"`
	CfgExists bool   `json:"cfgExists"`
}

// Install describes what was found.
type Install struct {
	SteamPath  string   `json:"steamPath"`
	SteamExe   string   `json:"steamExe"`
	Libraries  []string `json:"libraries"`
	CS2Library string   `json:"cs2Library,omitempty"`
	CS2Dir     string   `json:"cs2Dir,omitempty"`     // ...\Counter-Strike Global Offensive
	CS2Exe     string   `json:"cs2Exe,omitempty"`     // ...\game\bin\win64\cs2.exe
	GameCfgDir string   `json:"gameCfgDir,omitempty"` // ...\game\csgo\cfg (autoexec, GSI)
	BuildID    string   `json:"buildId,omitempty"`
	Users      []User   `json:"users"`
}

// ErrSteamNotFound means no Steam installation could be located.
var ErrSteamNotFound = errors.New("Steam installation not found")

// ErrCS2NotFound means Steam exists but CS2 (app 730) is not installed.
var ErrCS2NotFound = errors.New("CS2 (app 730) is not installed in any Steam library")

// FindSteam returns the Steam root: config override, HKCU SteamPath,
// HKLM InstallPath, then the default location.
func FindSteam(reg core.Registry, override string) (string, error) {
	var cands []string
	if override != "" {
		cands = append(cands, override)
	}
	if v, err := reg.Get("HKCU", `Software\Valve\Steam`, "SteamPath"); err == nil && v.Exists {
		cands = append(cands, filepath.FromSlash(v.Str))
	}
	if v, err := reg.Get("HKLM", `SOFTWARE\WOW6432Node\Valve\Steam`, "InstallPath"); err == nil && v.Exists {
		cands = append(cands, v.Str)
	}
	if pf := os.Getenv("ProgramFiles(x86)"); pf != "" {
		cands = append(cands, filepath.Join(pf, "Steam"))
	}
	for _, c := range cands {
		if fileExists(filepath.Join(c, "steamapps")) || fileExists(filepath.Join(c, "steam.exe")) {
			return filepath.Clean(c), nil
		}
	}
	return "", ErrSteamNotFound
}

// Libraries parses steamapps\libraryfolders.vdf. The Steam root is always
// the first library. It also returns which library holds CS2, if any.
func Libraries(steamPath string) (libs []string, cs2Lib string, err error) {
	libs = []string{steamPath}
	b, err := os.ReadFile(filepath.Join(steamPath, "steamapps", "libraryfolders.vdf"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return libs, cs2LibByManifest(libs), nil
		}
		return libs, "", err
	}
	root, err := vdf.ParseString(string(b))
	if err != nil {
		return libs, "", fmt.Errorf("libraryfolders.vdf: %w", err)
	}
	lf := root.Get("libraryfolders")
	if lf == nil {
		return libs, cs2LibByManifest(libs), nil
	}
	for _, f := range lf.Objects() {
		p := filepath.Clean(f.String("path"))
		if p == "." || p == "" {
			continue
		}
		if !containsFold(libs, p) {
			libs = append(libs, p)
		}
		if f.Path("apps", CS2AppID) != nil && cs2Lib == "" {
			cs2Lib = p
		}
	}
	// Trust an actual manifest over the (sometimes stale) apps list.
	if m := cs2LibByManifest(libs); m != "" {
		cs2Lib = m
	}
	return libs, cs2Lib, nil
}

func cs2LibByManifest(libs []string) string {
	for _, l := range libs {
		if fileExists(filepath.Join(l, "steamapps", "appmanifest_"+CS2AppID+".acf")) {
			return l
		}
	}
	return ""
}

// Detect performs full discovery. Steam missing is an error; CS2 missing
// is reported with ErrCS2NotFound alongside the partial Install.
func Detect(reg core.Registry, override string) (*Install, error) {
	sp, err := FindSteam(reg, override)
	if err != nil {
		return nil, err
	}
	in := &Install{SteamPath: sp, SteamExe: filepath.Join(sp, "steam.exe")}
	in.Libraries, in.CS2Library, err = Libraries(sp)
	if err != nil {
		return in, err
	}
	in.Users = Users(sp)
	if in.CS2Library == "" {
		return in, ErrCS2NotFound
	}
	installDir := "Counter-Strike Global Offensive"
	if b, err := os.ReadFile(filepath.Join(in.CS2Library, "steamapps", "appmanifest_"+CS2AppID+".acf")); err == nil {
		if root, err := vdf.ParseString(string(b)); err == nil {
			if d := root.String("AppState", "installdir"); d != "" {
				installDir = d
			}
			in.BuildID = root.String("AppState", "buildid")
		}
	}
	in.CS2Dir = filepath.Join(in.CS2Library, "steamapps", "common", installDir)
	in.CS2Exe = filepath.Join(in.CS2Dir, "game", "bin", "win64", "cs2.exe")
	in.GameCfgDir = filepath.Join(in.CS2Dir, "game", "csgo", "cfg")
	if !fileExists(in.CS2Exe) {
		return in, fmt.Errorf("%w (manifest found but %s is missing — verify game files in Steam)", ErrCS2NotFound, in.CS2Exe)
	}
	return in, nil
}

// Users lists Steam accounts from config\loginusers.vdf plus any userdata
// folders, most recent first.
func Users(steamPath string) []User {
	byID := map[string]*User{}
	if b, err := os.ReadFile(filepath.Join(steamPath, "config", "loginusers.vdf")); err == nil {
		if root, err := vdf.ParseString(string(b)); err == nil {
			for _, u := range root.Get("users").Objects() {
				acc, ok := AccountID(u.Key)
				if !ok {
					continue
				}
				byID[acc] = &User{SteamID64: u.Key, AccountID: acc,
					Persona: u.String("PersonaName"), MostRecent: u.String("MostRecent") == "1"}
			}
		}
	}
	entries, _ := os.ReadDir(filepath.Join(steamPath, "userdata"))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n, err := strconv.ParseUint(e.Name(), 10, 32)
		if err != nil || n == 0 {
			continue
		}
		if _, ok := byID[e.Name()]; !ok {
			byID[e.Name()] = &User{AccountID: e.Name(), SteamID64: strconv.FormatUint(n+steamID64Base, 10)}
		}
	}
	var out []User
	for _, u := range byID {
		u.CfgDir = filepath.Join(steamPath, "userdata", u.AccountID, CS2AppID, "local", "cfg")
		u.CfgExists = fileExists(u.CfgDir)
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MostRecent != out[j].MostRecent {
			return out[i].MostRecent
		}
		if out[i].CfgExists != out[j].CfgExists {
			return out[i].CfgExists
		}
		return out[i].AccountID < out[j].AccountID
	})
	return out
}

// AccountID converts a SteamID64 string to the 32-bit account id string.
func AccountID(steamID64 string) (string, bool) {
	n, err := strconv.ParseUint(steamID64, 10, 64)
	if err != nil || n <= steamID64Base {
		return "", false
	}
	return strconv.FormatUint(n-steamID64Base, 10), true
}

// PrimaryUser picks the user to operate on: explicit id, else most recent
// with a CS2 cfg dir.
func (in *Install) PrimaryUser(account string) (*User, error) {
	for i := range in.Users {
		u := &in.Users[i]
		if account != "" && (u.AccountID == account || u.SteamID64 == account) {
			return u, nil
		}
	}
	if account != "" {
		return nil, fmt.Errorf("Steam user %s not found on this PC", account)
	}
	for i := range in.Users {
		if in.Users[i].CfgExists {
			return &in.Users[i], nil
		}
	}
	if len(in.Users) > 0 {
		return &in.Users[0], nil
	}
	return nil, errors.New("no Steam user has logged in on this PC")
}

// LocalConfigPath is userdata\<id>\config\localconfig.vdf (launch options).
func (in *Install) LocalConfigPath(u *User) string {
	return filepath.Join(in.SteamPath, "userdata", u.AccountID, "config", "localconfig.vdf")
}

// IsManagedFile reports whether path is a CS2/Steam config file cs2opt may
// back up and restore (used for the journal allowlist).
func IsManagedFile(path string) bool {
	p := strings.ToLower(filepath.Clean(path))
	base := filepath.Base(p)
	switch {
	case base == "localconfig.vdf" && strings.Contains(p, `\userdata\`) && strings.HasSuffix(filepath.Dir(p), `\config`):
		return true
	case strings.Contains(p, `\userdata\`) && strings.Contains(p, `\730\local\cfg\`) &&
		(strings.HasPrefix(base, "cs2_") && (strings.HasSuffix(base, ".txt") || strings.HasSuffix(base, ".vcfg"))):
		return true
	case strings.Contains(p, `\game\csgo\cfg\`) &&
		(base == "autoexec.cfg" || (strings.HasPrefix(base, "gamestate_integration_") && strings.HasSuffix(base, ".cfg"))):
		return true
	}
	return false
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func containsFold(list []string, s string) bool {
	for _, l := range list {
		if strings.EqualFold(l, s) {
			return true
		}
	}
	return false
}
