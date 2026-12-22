package win

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const kindAppx = "appx-remove"

// AppxEntry is a curated removable package.
type AppxEntry struct {
	Name    string `json:"name"`
	Profile string `json:"profile"` // safe, moderate, advanced
	StoreID string `json:"storeId,omitempty"`
	Retired bool   `json:"retired,omitempty"` // app discontinued: no reinstall path
	Note    string `json:"note,omitempty"`
}

// Store IDs verified with winget (msstore source) on 2026-12-16; "" = none found.
var appxCatalog = []AppxEntry{
	{Name: "Microsoft.BingNews", Profile: "safe", StoreID: "9WZDNCRFHVFW"},
	{Name: "Microsoft.BingWeather", Profile: "safe", StoreID: "9WZDNCRFJ3Q2"},
	{Name: "Microsoft.BingSearch", Profile: "safe", StoreID: "9NZBF4GT040C"},
	{Name: "Microsoft.GetHelp", Profile: "moderate", StoreID: "9PKDZBMV1H3T", Note: "Windows 11 opens its troubleshooters in this app"},
	{Name: "Microsoft.WindowsFeedbackHub", Profile: "safe", StoreID: "9NBLGGH4R32N"},
	{Name: "Microsoft.ZuneVideo", Profile: "safe", StoreID: "9WZDNCRFJ3P2", Note: "Movies & TV"},
	{Name: "Clipchamp.Clipchamp", Profile: "safe", StoreID: "9P1J8S7CCWWT"},
	{Name: "Microsoft.549981C3F5F10", Profile: "safe", Retired: true, Note: "Cortana (discontinued)"},
	{Name: "Microsoft.People", Profile: "safe", Retired: true},
	{Name: "Microsoft.WindowsMaps", Profile: "safe", Retired: true},
	{Name: "Microsoft.MixedReality.Portal", Profile: "safe", Retired: true},
	{Name: "MicrosoftTeams", Profile: "safe", Retired: true, Note: "old Teams personal/chat"},
	{Name: "Microsoft.SkypeApp", Profile: "safe", Retired: true},
	{Name: "Microsoft.Windows.DevHome", Profile: "safe", Retired: true},
	{Name: "microsoft.windowscommunicationsapps", Profile: "safe", Retired: true, Note: "Mail & Calendar (discontinued)"},
	{Name: "Microsoft.MicrosoftOfficeHub", Profile: "moderate", StoreID: "9WZDNCRD29V9", Note: "Microsoft 365 Copilot app"},
	{Name: "Microsoft.Copilot", Profile: "moderate", StoreID: "9NHT9RB2F4HD"},
	{Name: "Microsoft.Todos", Profile: "moderate", StoreID: "9NBLGGH5R558"},
	{Name: "Microsoft.PowerAutomateDesktop", Profile: "moderate", StoreID: "9NFTCH6J7FHV"},
	{Name: "MSTeams", Profile: "moderate", StoreID: "XP8BT8DW290MPQ", Note: "new Teams"},
	{Name: "Microsoft.OutlookForWindows", Profile: "advanced", StoreID: "9NRX63209R7B", Note: "your mail app, if you use it"},
	{Name: "Microsoft.YourPhone", Profile: "moderate", StoreID: "9NMPJ99VJBWV", Note: "Phone Link"},
	{Name: "Microsoft.ZuneMusic", Profile: "moderate", StoreID: "9WZDNCRFJ3PT", Note: "Media Player"},
	{Name: "Microsoft.WindowsSoundRecorder", Profile: "advanced", StoreID: "9WZDNCRFHWKN", Note: "may hold your recordings"},
	{Name: "Microsoft.WindowsAlarms", Profile: "moderate", StoreID: "9WZDNCRFJ3PR", Note: "Clock, with your alarms"},
	{Name: "MicrosoftCorporationII.QuickAssist", Profile: "moderate", StoreID: "9P7BP5VNWKX5"},
	{Name: "Microsoft.MicrosoftStickyNotes", Profile: "advanced", StoreID: "9NBLGGH4QGHW", Note: "holds your notes; without sync they are lost"},
	{Name: "Microsoft.MicrosoftSolitaireCollection", Profile: "advanced", StoreID: "9WZDNCRFHWD2", Note: "Store ID UNVERIFIED in some regions"},
	{Name: "Microsoft.Getstarted", Profile: "advanced", Note: "Tips — no Store listing found"},
	{Name: "Microsoft.WindowsCamera", Profile: "advanced", StoreID: "9WZDNCRFJBBG"},
	{Name: "Microsoft.XboxSpeechToTextOverlay", Profile: "advanced", Note: "Game Bar accessibility — no Store listing"},
}

// Protected packages (prefix match, case-insensitive) are never removed.
var protectedAppx = []string{
	"Microsoft.WindowsStore", "Microsoft.StorePurchaseApp", "Microsoft.DesktopAppInstaller", "Microsoft.Services.Store",
	"Microsoft.VCLibs", "Microsoft.UI.Xaml", "Microsoft.NET.", "Microsoft.WindowsAppRuntime",
	"Microsoft.XboxIdentityProvider", "Microsoft.GamingServices", "Microsoft.GamingApp", "Microsoft.XboxGamingOverlay",
	"Microsoft.Xbox.TCUI", "Microsoft.WindowsTerminal", "Microsoft.SecHealthUI", "Microsoft.Windows.", "MicrosoftWindows.",
	"Microsoft.AAD.", "Microsoft.AccountsControl", "Microsoft.LockApp", "Microsoft.Win32WebViewHost", "Microsoft.WindowsNotepad",
	"Microsoft.ApplicationCompatibilityEnhancements", "Microsoft.OneDriveSync", "Microsoft.MicrosoftEdge", "Microsoft.Edge",
	"Microsoft.HEIFImageExtension", "Microsoft.HEVCVideoExtension", "Microsoft.VP9VideoExtensions", "Microsoft.WebMediaExtensions",
	"Microsoft.WebpImageExtension", "Microsoft.AV1VideoExtension", "Microsoft.RawImageExtension", "Microsoft.MPEG2VideoExtension",
	"Microsoft.DolbyAudioExtensions", "Microsoft.Paint", "Microsoft.MSPaint", "Microsoft.ScreenSketch", "Microsoft.WindowsCalculator",
	"NVIDIACorp.", "AdvancedMicroDevicesInc", "AppUp.Intel", "RealtekSemiconductorCorp.", "DolbyLaboratories.", "WavesAudio.",
}

// Retired entries named "Microsoft.Windows.DevHome" must not be caught by
// the broad "Microsoft.Windows." protection, so exact catalog names win
// only for entries explicitly listed above as retired.
func isProtectedAppx(name string) bool {
	for _, e := range appxCatalog {
		if strings.EqualFold(e.Name, name) && e.Retired {
			return false
		}
	}
	for _, p := range protectedAppx {
		if len(name) >= len(p) && strings.EqualFold(name[:len(p)], p) {
			return true
		}
	}
	return false
}

func catalogAppx(name string) (AppxEntry, bool) {
	for _, e := range appxCatalog {
		if strings.EqualFold(e.Name, name) {
			return e, true
		}
	}
	return AppxEntry{}, false
}

// InstalledAppx is one Get-AppxPackage row.
type InstalledAppx struct {
	Name              string `json:"Name"`
	PackageFullName   string `json:"PackageFullName"`
	PackageFamilyName string `json:"PackageFamilyName"`
	Version           string `json:"Version"`
	NonRemovable      bool   `json:"NonRemovable"`
	IsFramework       bool   `json:"IsFramework"`
}

// AppxCandidate is a removable package found on this PC.
type AppxCandidate struct {
	InstalledAppx
	AppxEntry
	Reinstall string `json:"reinstall"`
}

// DebloatReport is the `windows debloat` result.
type DebloatReport struct {
	Profile    string          `json:"profile"`
	Candidates []AppxCandidate `json:"candidates"`
	Removed    []string        `json:"removed,omitempty"`
	Warnings   []string        `json:"warnings"`
}

func (r DebloatReport) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, c := range r.Candidates {
		rows = append(rows, []string{c.InstalledAppx.Name, c.Profile, c.Version, c.StoreID, c.Reinstall})
	}
	return []string{"package", "profile", "version", "storeId", "reinstall"}, rows
}

var pkgNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{2,200}$`)

func reinstallHint(e AppxEntry, family string) string {
	switch {
	case e.Retired:
		return "discontinued by Microsoft — no reinstall needed/possible"
	case e.StoreID != "":
		return "winget install --id " + e.StoreID + " --source msstore"
	}
	return "Add-AppxPackage -RegisterByFamilyName -MainPackage " + family + " (only while still staged); otherwise Microsoft Store search"
}

// Candidates returns removable installed packages for a profile (cumulative).
func Candidates(installed []InstalledAppx, profile string) []AppxCandidate {
	var out []AppxCandidate
	for _, p := range installed {
		e, ok := catalogAppx(p.Name)
		if !ok || p.NonRemovable || p.IsFramework || isProtectedAppx(p.Name) {
			continue
		}
		if profileRank(e.Profile) > profileRank(profile) {
			continue
		}
		out = append(out, AppxCandidate{InstalledAppx: p, AppxEntry: e, Reinstall: reinstallHint(e, p.PackageFamilyName)})
	}
	return out
}

// appxState is the journal payload.
type appxState struct {
	Name     string `json:"name"`
	FullName string `json:"fullName"`
	Family   string `json:"family"`
	StoreID  string `json:"storeId,omitempty"`
	Retired  bool   `json:"retired,omitempty"`
}

type appxHandler struct{}

func (appxHandler) Validate(e *journal.Entry) error {
	var s appxState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	if _, ok := catalogAppx(s.Name); !ok || isProtectedAppx(s.Name) {
		return fmt.Errorf("package %s is not on the debloat list", s.Name)
	}
	for _, v := range []string{s.Name, s.FullName, s.Family} {
		if v != "" && !pkgNameRe.MatchString(v) {
			return fmt.Errorf("invalid package identifier %q", v)
		}
	}
	if s.StoreID != "" && !regexp.MustCompile(`^[A-Z0-9]{12,14}$`).MatchString(s.StoreID) {
		return fmt.Errorf("invalid store id %q", s.StoreID)
	}
	return nil
}

func (appxHandler) Revert(ctx context.Context, env journal.Env, e *journal.Entry) error {
	var s appxState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	if failedApply(e) {
		// A removal that was cut off (Ctrl+C, time limit) may still be finished
		// by Windows: only an app that is still there needs nothing.
		out, err := ps(ctx, env.Run, "Get-AppxPackage -Name '"+s.Name+"' | Select-Object -ExpandProperty PackageFullName")
		if err != nil {
			return fmt.Errorf("cannot tell whether %s is still installed: %w", s.Name, err)
		}
		if strings.TrimSpace(string(out)) != "" {
			return nil
		}
	}
	if s.Retired {
		return journal.CannotUndo("%s was discontinued by Microsoft — it cannot be reinstalled", s.Name)
	}
	// 1. Still staged (provisioned or installed for another user): re-register offline.
	if s.Family != "" {
		if _, err := ps(ctx, env.Run, "Add-AppxPackage -RegisterByFamilyName -MainPackage '"+s.Family+"'"); err == nil {
			return nil
		}
	}
	// 2. Microsoft Store via winget.
	if s.StoreID != "" {
		_, err := env.Run.Run(core.WithTimeout(ctx, core.TimeoutSearch), "winget.exe", "install", "--id", s.StoreID, "--source", "msstore",
			"--accept-package-agreements", "--accept-source-agreements", "--disable-interactivity")
		if err == nil {
			return nil
		}
		return fmt.Errorf("reinstall %s failed (%v) — install it from the Microsoft Store (ID %s) or run: winget install --id %s --source msstore", s.Name, err, s.StoreID, s.StoreID)
	}
	return fmt.Errorf("reinstall %s manually: search the Microsoft Store for it (no verified Store ID)", s.Name)
}

func runDebloat(c *cli.Ctx, args []string) error {
	fs := c.Flags("windows debloat", "Removes optional Microsoft Store apps for the CURRENT USER only (never provisioned packages, never Store/winget/Xbox/codec/driver apps).\n"+
		"Removal needs --apply plus --confirm-removal (or typing REMOVE at the prompt). Rollback reinstalls via re-registration or winget when possible.")
	profile := fs.String("profile", "safe", "safe | moderate | advanced (cumulative)")
	confirm := fs.Bool("confirm-removal", false, "explicitly confirm app removal (required with --apply in non-interactive use)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if profileRank(*profile) == 0 {
		return fmt.Errorf("%w: --profile must be safe, moderate or advanced", cli.ErrUsage)
	}
	var installed []InstalledAppx
	if err := psJSON(c, c.Run, "Get-AppxPackage | Select-Object Name,PackageFullName,PackageFamilyName,@{n='Version';e={[string]$_.Version}},NonRemovable,IsFramework", &installed); err != nil {
		return fmt.Errorf("Get-AppxPackage failed: %w", err)
	}
	rep := DebloatReport{Profile: *profile, Candidates: Candidates(installed, *profile)}
	rep.Warnings = append(rep.Warnings,
		"Store dependencies are protected: Microsoft Store, App Installer (winget), frameworks, Xbox Identity/Gaming Services/Game Bar (needed by Game Pass and AMD X3D core parking), codecs and driver control panels.",
		"Removal is per-user; feature updates may bring some apps back.")
	plan := cli.Plan{Title: "Remove optional apps (current user)", PerUserProfile: true, Warning: strings.Join(rep.Warnings, "\n")}
	for _, cd := range rep.Candidates {
		plan.Changes = append(plan.Changes, cli.Change{Target: cd.InstalledAppx.Name, From: "installed " + cd.Version, To: "removed", Note: cd.Reinstall})
	}
	if !c.Opts.Apply {
		_ = c.Emit(rep, func() {
			c.UI.Header(fmt.Sprintf("Debloat candidates (%s profile) — %d installed", *profile, len(rep.Candidates)))
			var rows [][]string
			for _, cd := range rep.Candidates {
				rows = append(rows, []string{cd.InstalledAppx.Name, cd.Profile, cd.Note, cd.Reinstall})
			}
			c.UI.Table([]string{"PACKAGE", "PROFILE", "NOTE", "REINSTALL"}, rows)
			for _, w := range rep.Warnings {
				c.UI.Warn("%s", w)
			}
			c.UI.Info("preview only. Remove with: cs2opt windows debloat --profile %s --apply --confirm-removal", *profile)
		})
		return nil
	}
	if len(plan.Changes) > 0 && !*confirm {
		if !c.UI.Interactive {
			return fmt.Errorf("%w: app removal needs --confirm-removal in addition to --apply", cli.ErrUsage)
		}
		c.UI.Header(plan.Title)
		if !strings.EqualFold(strings.TrimSpace(c.UI.Ask(fmt.Sprintf("Type REMOVE to uninstall %d app(s) for this user: ", len(plan.Changes)))), "REMOVE") {
			return cli.ErrCancelled
		}
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for _, cd := range rep.Candidates {
		cd := cd
		if !pkgNameRe.MatchString(cd.PackageFullName) {
			c.UI.Warn("skipping %s: unexpected package name", cd.PackageFullName)
			continue
		}
		st := appxState{Name: cd.InstalledAppx.Name, FullName: cd.PackageFullName, Family: cd.PackageFamilyName, StoreID: cd.StoreID, Retired: cd.Retired}
		err := ss.Do(c, kindAppx, "appx "+cd.InstalledAppx.Name, st, map[string]string{"state": "removed"}, func() error {
			_, err := ps(c, c.Run, "Remove-AppxPackage -Package '"+cd.PackageFullName+"'")
			return err
		})
		if err != nil {
			c.UI.Warn("%s: %v", cd.InstalledAppx.Name, err)
			continue
		}
		rep.Removed = append(rep.Removed, cd.InstalledAppx.Name)
	}
	c.UI.OK("%d app(s) removed for this user", len(rep.Removed))
	if c.Opts.JSON {
		return c.UI.EmitJSON(rep)
	}
	return nil
}
