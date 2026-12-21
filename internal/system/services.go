package system

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
	"github.com/Zazzop/cs2opt/internal/win/winsvc"
)

const kindService = "service-start"

// CuratedService is a service this tool may change.
type CuratedService struct {
	Name     string   `json:"name"`
	Class    string   `json:"class"` // tweak class (A-D, see windows tweaks)
	Profile  string   `json:"profile"`
	Proposed string   `json:"proposed"`
	Allowed  []string `json:"allowed"` // start types the tool may set
	Why      string   `json:"why"`
	Template bool     `json:"perUserTemplate,omitempty"`
}

// Honest: these give ~0 FPS; value is privacy and less background noise.
var curatedServices = []CuratedService{
	{Name: "DiagTrack", Class: "D", Profile: "moderate", Proposed: "disabled", Allowed: []string{"manual", "disabled"}, Why: "Connected User Experiences and Telemetry — privacy only; Microsoft's managed rollout of the 2023 Secure Boot certificates needs diagnostic data (monthly updates do not)"},
	{Name: "dmwappushservice", Class: "D", Profile: "moderate", Proposed: "disabled", Allowed: []string{"manual", "disabled"}, Why: "WAP push routing — skip on MDM/Intune-enrolled (work) PCs"},
	{Name: "MapsBroker", Class: "D", Profile: "safe", Proposed: "disabled", Allowed: []string{"manual", "disabled"}, Why: "Downloaded Maps Manager"},
	{Name: "RetailDemo", Class: "D", Profile: "safe", Proposed: "disabled", Allowed: []string{"manual", "disabled"}, Why: "retail demo mode"},
	{Name: "Fax", Class: "D", Profile: "moderate", Proposed: "disabled", Allowed: []string{"manual", "disabled"}, Why: "fax — opt-in printing group"},
	{Name: "Spooler", Class: "D", Profile: "advanced", Proposed: "disabled", Allowed: []string{"auto", "manual", "disabled"}, Why: "Print Spooler — ONLY if you have no printers/PDF printer; security plus (PrintNightmare class)"},
	{Name: "TrkWks", Class: "D", Profile: "advanced", Proposed: "manual", Allowed: []string{"auto", "manual"}, Why: "Distributed Link Tracking Client — tiny"},
	{Name: "SysMain", Class: "C", Profile: "advanced", Proposed: "manual", Allowed: []string{"auto", "manual"}, Why: "leave it on: no game evidence, Microsoft advises against disabling it, and some apps start slower without it — not recommended"},
	{Name: "WSearch", Class: "C", Profile: "advanced", Proposed: "manual", Allowed: []string{"delayed", "manual"}, Why: "breaks search in Start, Explorer and Outlook; Windows already pauses indexing in Game Mode — not recommended"},
	{Name: "MessagingService", Class: "D", Profile: "advanced", Proposed: "disabled", Allowed: []string{"manual", "disabled"}, Why: "per-user text-messaging sync (template)", Template: true},
	{Name: "PimIndexMaintenanceSvc", Class: "D", Profile: "advanced", Proposed: "disabled", Allowed: []string{"manual", "disabled"}, Why: "per-user contacts indexing (template)", Template: true},
}

// Never-touch services (security, WU, networking incl. PPPoE, audio,
// Bluetooth, Xbox/gaming, anti-cheat, core OS).
var neverTouchServices = map[string]string{}

func init() {
	groups := map[string][]string{
		"security":             {"WinDefend", "WdNisSvc", "Sense", "SecurityHealthService", "wscsvc", "SgrmBroker", "webthreatdefsvc", "MpsSvc", "BFE", "KeyIso", "VaultSvc", "EFS", "CryptSvc", "Appinfo", "mpssvc"},
		"virtualization (VBS)": {"HvHost", "vmcompute", "vmms", "vmicheartbeat"},
		"Windows Update/Store": {"wuauserv", "UsoSvc", "BITS", "WaaSMedicSvc", "TrustedInstaller", "msiserver", "InstallService", "AppXSvc", "ClipSVC", "StateRepository", "TokenBroker", "wlidsvc", "DoSvc", "LicenseManager"},
		"networking":           {"Dhcp", "Dnscache", "NlaSvc", "nsi", "netprofm", "Netman", "Wcmsvc", "WlanSvc", "dot3svc", "iphlpsvc", "WinHttpAutoProxySvc", "LanmanWorkstation", "LanmanServer", "lmhosts", "PolicyAgent", "SharedAccess", "RasMan", "RasAuto", "SstpSvc", "TapiSrv", "NcbService", "NetSetupSvc"},
		"core OS":              {"RpcSs", "RpcEptMapper", "DcomLaunch", "BrokerInfrastructure", "CoreMessagingRegistrar", "Power", "PlugPlay", "LSM", "SamSs", "gpsvc", "UserManager", "ProfSvc", "EventLog", "EventSystem", "SENS", "SystemEventsBroker", "TimeBrokerSvc", "Schedule", "Winmgmt", "Themes", "FontCache", "W32Time", "DispBrokerDesktopSvc", "DisplayEnhancementService", "TextInputManagementService", "hidserv", "DeviceInstall", "DsmSvc", "camsvc", "AudioEndpointBuilder"},
		"audio/Bluetooth":      {"Audiosrv", "AudioEndpointBuilder", "bthserv", "BTAGService", "BthAvctpSvc", "DeviceAssociationService", "BluetoothUserService"},
		"gaming/anti-cheat":    {"XboxGipSvc", "XblAuthManager", "XblGameSave", "XboxNetApiSvc", "GamingServices", "GamingServicesNet", "GameInputSvc", "BcastDVRUserService", "FACEIT", "FACEITService", "vgc", "vgk", "EasyAntiCheat", "EasyAntiCheat_EOS", "BEService", "Steam Client Service", "ESEADriver2"},
	}
	for g, names := range groups {
		for _, n := range names {
			neverTouchServices[strings.ToUpper(n)] = g
		}
	}
}

var protectPattern = regexp.MustCompile(`(?i)faceit|vanguard|\bvgc\b|\bvgk\b|easyanticheat|battleye|beservice|eaanticheat|steam|nvidia|\bnv|amd|radeon|intel|realtek|dolby|waves`)

func curatedService(name string) (CuratedService, bool) {
	for _, s := range curatedServices {
		if strings.EqualFold(s.Name, name) {
			return s, true
		}
	}
	return CuratedService{}, false
}

// ServiceProtection returns why a service must not be changed ("" = not protected).
func ServiceProtection(s winsvc.Service, all []winsvc.Service) string {
	if g, ok := neverTouchServices[strings.ToUpper(s.Name)]; ok {
		return "never-touch (" + g + ")"
	}
	if s.PerUserInstance {
		if g, ok := neverTouchServices[strings.ToUpper(s.Template)]; ok {
			return "never-touch (" + g + ")"
		}
	}
	if _, cur := curatedService(s.Name); !cur && protectPattern.MatchString(s.Name+" "+s.DisplayName+" "+s.ImagePath) {
		return "never-touch (vendor/anti-cheat/driver service)"
	}
	// Required by a protected service (e.g. SstpSvc -> RasMan for PPPoE).
	for _, d := range s.Dependents {
		if g, ok := neverTouchServices[strings.ToUpper(d)]; ok {
			return "required by " + d + " (" + g + ")"
		}
	}
	return ""
}

// ServiceRow is one row of `system services`.
type ServiceRow struct {
	winsvc.Service
	Protected string          `json:"protected,omitempty"`
	Curated   *CuratedService `json:"curated,omitempty"`
}

// ServiceList is the `system services` result.
type ServiceList struct {
	Services []ServiceRow `json:"services"`
}

func (l ServiceList) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, s := range l.Services {
		cur := ""
		if s.Curated != nil {
			cur = s.Curated.Class + "/" + s.Curated.Profile + " → " + s.Curated.Proposed
		}
		rows = append(rows, []string{s.Name, s.DisplayName, s.Start, s.State, fmt.Sprint(s.Trigger), strings.Join(s.Dependents, " "), s.Protected, cur})
	}
	return []string{"name", "displayName", "start", "state", "triggerStart", "dependents", "protected", "curated"}, rows
}

type svcState struct {
	Name     string `json:"name"`
	Start    string `json:"start"`
	Template bool   `json:"template,omitempty"`
}

type svcHandler struct{}

func (svcHandler) Validate(e *journal.Entry) error {
	var s svcState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	if _, ok := curatedService(s.Name); !ok {
		return fmt.Errorf("service %s is not on the curated list", s.Name)
	}
	if _, bad := neverTouchServices[strings.ToUpper(s.Name)]; bad {
		return fmt.Errorf("service %s is protected", s.Name)
	}
	if !winsvc.Valid(s.Start) {
		return fmt.Errorf("invalid start type %q", s.Start)
	}
	return nil
}

func (svcHandler) Revert(_ context.Context, env journal.Env, e *journal.Entry) error {
	var s svcState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	if s.Template {
		return setTemplateStart(env.Reg, s.Name, s.Start)
	}
	return winsvc.Default.SetStart(s.Name, s.Start)
}

func templateKey(name string) string { return `SYSTEM\CurrentControlSet\Services\` + name }

func templateStartValue(start string) (uint32, bool) {
	switch start {
	case winsvc.StartAuto, winsvc.StartDelayed:
		return 2, true
	case winsvc.StartManual:
		return 3, true
	case winsvc.StartDisabled:
		return 4, true
	}
	return 0, false
}

// Per-user services are configured on the template's registry Start value
// (instances are recreated from it at each sign-in).
func setTemplateStart(reg core.Registry, name, start string) error {
	v, ok := templateStartValue(start)
	if !ok || start == winsvc.StartDelayed {
		return fmt.Errorf("unsupported start %q for per-user template", start)
	}
	return reg.Set("HKLM", templateKey(name), "Start", core.Dword(v))
}

func runServices(c *cli.Ctx, args []string) error {
	fs := c.Flags("system services", "Services with start type (incl. delayed/trigger), state and dependents. Only curated services can be changed;\n"+
		"security, Windows Update, networking (incl. PPPoE), audio, Bluetooth, Xbox and anti-cheat services are never touched.")
	rec := fs.Bool("recommended", false, "show only curated services")
	all := fs.Bool("all", false, "show every service (default: curated + running non-Microsoft)")
	set := fs.String("set", "", "service name to change")
	start := fs.String("start", "", "auto | delayed | manual | disabled (with --set)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	ss, err := winsvc.Default.List()
	if err != nil {
		return fmt.Errorf("service enumeration failed: %w", err)
	}
	if *set != "" {
		return setService(c, ss, *set, strings.ToLower(*start))
	}
	res := ServiceList{}
	for _, s := range ss {
		row := ServiceRow{Service: s, Protected: ServiceProtection(s, ss)}
		if cs, ok := curatedService(s.Name); ok {
			cs := cs
			row.Curated = &cs
		}
		switch {
		case *all:
		case *rec:
			if row.Curated == nil {
				continue
			}
		default:
			if row.Curated == nil {
				continue
			}
		}
		res.Services = append(res.Services, row)
	}
	return c.Emit(res, func() {
		u := c.UI
		u.Header(fmt.Sprintf("Services — %d shown", len(res.Services)))
		var rows [][]string
		for _, s := range res.Services {
			cur := ""
			if s.Curated != nil {
				cur = fmt.Sprintf("class %s/%s → %s: %s", s.Curated.Class, s.Curated.Profile, s.Curated.Proposed, s.Curated.Why)
			}
			st := s.Start
			if s.Trigger {
				st += " (trigger)"
			}
			rows = append(rows, []string{s.Name, st, s.State, s.Protected, cur})
		}
		u.Table([]string{"SERVICE", "START", "STATE", "PROTECTED", "CURATED"}, rows)
		u.Info("honest note: service changes give ~0 FPS; they reduce telemetry/background activity. --all lists every service with its protection.")
	})
}

func setService(c *cli.Ctx, ss []winsvc.Service, name, start string) error {
	if !winsvc.Valid(start) {
		return fmt.Errorf("%w: --start must be auto, delayed, manual or disabled", cli.ErrUsage)
	}
	s, ok := winsvc.Find(ss, name)
	if !ok {
		return fmt.Errorf("%w: service %q not found", cli.ErrUsage, name)
	}
	if s.PerUserInstance {
		return fmt.Errorf("%s is a per-user instance; change its template %s instead (if curated)", s.Name, s.Template)
	}
	if p := ServiceProtection(s, ss); p != "" {
		return fmt.Errorf("refusing to change %s: %s", s.Name, p)
	}
	cs, ok := curatedService(s.Name)
	if !ok {
		return fmt.Errorf("%s is not on the curated list — cs2opt only changes curated services (see --recommended)", s.Name)
	}
	allowed := false
	for _, a := range cs.Allowed {
		if a == start {
			allowed = true
		}
	}
	if !allowed {
		return fmt.Errorf("%w: %s may only be set to %s", cli.ErrUsage, s.Name, strings.Join(cs.Allowed, "/"))
	}
	plan := cli.Plan{Title: "Service start type"}
	if s.Start != start {
		note := cs.Why
		if len(s.Dependents) > 0 {
			note += "; dependents: " + strings.Join(s.Dependents, ",")
		}
		plan.Changes = []cli.Change{{Target: s.Name, From: s.Start, To: start, Note: note}}
		if cs.Class == "C" {
			plan.Warning = "class C: no measurable benefit expected — " + cs.Why
		}
	}
	if !winsvc.Valid(s.Start) {
		return fmt.Errorf("current start type %q of %s cannot be restored by rollback — not changing it", s.Start, s.Name)
	}
	sess, err := c.Gate(plan)
	if err != nil || sess == nil {
		return err
	}
	before := svcState{Name: s.Name, Start: s.Start, Template: cs.Template}
	return sess.Do(c, kindService, "service "+s.Name, before, svcState{Name: s.Name, Start: start, Template: cs.Template}, func() error {
		if cs.Template {
			return setTemplateStart(c.Reg, s.Name, start)
		}
		return winsvc.Default.SetStart(s.Name, start)
	})
}
