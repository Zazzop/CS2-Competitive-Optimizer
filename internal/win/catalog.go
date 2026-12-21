package win

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Zazzop/cs2opt/internal/core"
)

//go:embed catalog/tweaks.json
var catalogJSON []byte

// RegEntry is one registry value of a tweak.
type RegEntry struct {
	Hive  string          `json:"hive"`
	Path  string          `json:"path"`
	Name  string          `json:"name"`
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
}

// Desired converts the catalog value to a core.RegValue.
func (r RegEntry) Desired() (core.RegValue, error) {
	switch r.Type {
	case "DWORD":
		var n uint32
		if err := json.Unmarshal(r.Value, &n); err != nil {
			return core.RegValue{}, fmt.Errorf("%s: DWORD value: %w", r.Name, err)
		}
		return core.Dword(n), nil
	case "SZ":
		var s string
		if err := json.Unmarshal(r.Value, &s); err != nil {
			return core.RegValue{}, fmt.Errorf("%s: SZ value: %w", r.Name, err)
		}
		return core.String(s), nil
	}
	return core.RegValue{}, fmt.Errorf("%s: unsupported type %q", r.Name, r.Type)
}

// Tweak is one catalog entry (schema of docs/research/tweaks.json).
type Tweak struct {
	ID             string     `json:"id"`
	Title          string     `json:"title"`
	Category       string     `json:"category"`
	Class          string     `json:"class"`
	Profile        string     `json:"profile"`
	Description    string     `json:"description"`
	Reason         string     `json:"reason"`
	Impact         string     `json:"impact"`
	Risks          string     `json:"risks"`
	HardwareDep    bool       `json:"hardwareDependent"`
	RequiresAdmin  bool       `json:"requiresAdmin"`
	RequiresReboot bool       `json:"requiresReboot"`
	Sources        []string   `json:"sources"`
	Confidence     string     `json:"confidence"`
	Registry       []RegEntry `json:"registry"`
	// Retired says why a tweak is no longer offered. It is never listed or
	// applied, but a rollback of an older change still works.
	Retired          string `json:"retired,omitempty"`
	computedFlagsDef string // default Flags string for COMPUTED bitmask tweaks
	computedMerge    bool   // COMPUTED string-merge tweak
}

// Computed reports whether the tweak is not a literal write.
func (t Tweak) Computed() bool { return strings.HasPrefix(t.Description, "COMPUTED:") }

// staticAllow is the hard-coded set of registry key prefixes the catalog may
// touch. A catalog edit can never widen it: Validate rejects anything else.
var staticAllow = []string{
	`HKCU\Software\Microsoft\GameBar`,
	`HKCU\System\GameConfigStore`,
	`HKCU\Software\Microsoft\Windows\CurrentVersion\GameDVR`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\GameDVR`,
	`HKCU\Software\Microsoft\DirectX\UserGpuPreferences`,
	`HKCU\Control Panel\Mouse`,
	`HKCU\Control Panel\Accessibility\StickyKeys`,
	`HKCU\Control Panel\Accessibility\Keyboard Response`,
	`HKCU\Control Panel\Accessibility\ToggleKeys`,
	`HKCU\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\AppPrivacy`,
	`HKLM\SOFTWARE\Policies\Microsoft\Edge`,
	`HKLM\SOFTWARE\Policies\Microsoft\Dsh`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\Windows Feeds`,
	`HKCU\Software\Policies\Microsoft\Windows\WindowsCopilot`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\WindowsAI`,
	`HKCU\Software\Policies\Microsoft\Windows\WindowsAI`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\DataCollection`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\AdvertisingInfo`,
	`HKCU\Software\Policies\Microsoft\Windows\CloudContent`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\System`,
	`HKLM\SOFTWARE\Policies\Microsoft\SQMClient\Windows`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\AppCompat`,
	`HKCU\Software\Policies\Microsoft\Windows\Explorer`,
	`HKCU\Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`,
	`HKCU\Software\Microsoft\Windows\CurrentVersion\PushNotifications`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\DeliveryOptimization`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate`,
	`HKLM\SYSTEM\CurrentControlSet\Control\Power\PowerThrottling`,
	`HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile`,
	`HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\kernel`,
	`HKLM\SOFTWARE\Policies\Microsoft\Windows\Windows Error Reporting`,
}

// forbidden substrings: hard rules (never touch security/WU disable/etc).
var forbidden = []string{`DEFENDER`, `DEVICEGUARD`, `SECUREBOOT`, `TPM`, `SMARTSCREEN`, `HYPERVISORENFORCED`,
	`WINDOWSUPDATE\AU`, `CI\CONFIG`, `IMAGE FILE EXECUTION OPTIONS`, `\RUN`, `WINLOGON`}

func staticAllowed(hive, path string) bool {
	full := strings.ToUpper(hive + `\` + strings.Trim(path, `\`))
	for _, f := range forbidden {
		if strings.Contains(full, f) {
			return false
		}
	}
	for _, p := range staticAllow {
		p = strings.ToUpper(p)
		if full == p || strings.HasPrefix(full, p+`\`) {
			return true
		}
	}
	return false
}

var (
	idRe         = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	validCat     = map[string]bool{"gaming": true, "input": true, "background": true, "privacy-telemetry": true, "ui": true, "network": true, "power": true}
	validClass   = map[string]bool{"A": true, "B": true, "C": true, "D": true, "E": true}
	validProfile = map[string]bool{"safe": true, "moderate": true, "advanced": true}
	validConf    = map[string]bool{"high": true, "medium": true, "low": true}
)

// Windows default values of the accessibility Flags strings (COMPUTED).
var flagsDefaults = map[string]string{
	"sticky-keys-hotkey-off": "510",
	"filter-keys-hotkey-off": "126",
	"toggle-keys-hotkey-off": "62",
}

// ParseCatalog decodes and validates a catalog.
func ParseCatalog(b []byte) ([]Tweak, error) {
	var ts []Tweak
	if err := json.Unmarshal(b, &ts); err != nil {
		return nil, fmt.Errorf("tweak catalog: %w", err)
	}
	seen := map[string]bool{}
	for i := range ts {
		t := &ts[i]
		switch {
		case !idRe.MatchString(t.ID):
			return nil, fmt.Errorf("tweak %q: invalid id", t.ID)
		case seen[t.ID]:
			return nil, fmt.Errorf("tweak %q: duplicate id", t.ID)
		case !validCat[t.Category] || !validClass[t.Class] || !validProfile[t.Profile] || !validConf[t.Confidence]:
			return nil, fmt.Errorf("tweak %q: invalid category/class/profile/confidence", t.ID)
		case t.Class == "E" && t.Profile != "advanced":
			return nil, fmt.Errorf("tweak %q: class E (experimental) tweaks are only allowed in the advanced profile", t.ID)
		case len(t.Registry) == 0 || len(t.Sources) == 0:
			return nil, fmt.Errorf("tweak %q: needs registry entries and sources", t.ID)
		}
		seen[t.ID] = true
		for _, s := range t.Sources {
			if !strings.HasPrefix(s, "https://") {
				return nil, fmt.Errorf("tweak %q: source %q is not https", t.ID, s)
			}
		}
		for _, r := range t.Registry {
			if r.Hive != "HKCU" && r.Hive != "HKLM" {
				return nil, fmt.Errorf("tweak %q: hive %q not allowed", t.ID, r.Hive)
			}
			if r.Hive == "HKLM" && !t.RequiresAdmin {
				return nil, fmt.Errorf("tweak %q: HKLM entry must set requiresAdmin", t.ID)
			}
			if !staticAllowed(r.Hive, r.Path) {
				return nil, fmt.Errorf("tweak %q: %s\\%s is outside the static allowlist", t.ID, r.Hive, r.Path)
			}
			if _, err := r.Desired(); err != nil {
				return nil, fmt.Errorf("tweak %q: %w", t.ID, err)
			}
		}
		if t.Computed() {
			if def, ok := flagsDefaults[t.ID]; ok {
				t.computedFlagsDef = def
			} else if t.ID == "windowed-game-optimizations-on" {
				t.computedMerge = true
			} else {
				return nil, fmt.Errorf("tweak %q: COMPUTED tweak without an implementation", t.ID)
			}
		}
	}
	return ts, nil
}

var catalog, retiredTweaks []Tweak

// Catalog returns the embedded, validated catalog without retired entries.
func Catalog() []Tweak { return catalog }

func init() {
	ts, err := ParseCatalog(catalogJSON)
	if err != nil {
		panic(err) // programming error: covered by unit tests
	}
	for _, t := range ts {
		if t.Retired == "" {
			catalog = append(catalog, t)
		} else {
			retiredTweaks = append(retiredTweaks, t)
		}
	}
}

// ---------------------------------------------------------- COMPUTED math

// ClearFlagBit returns the new Flags string for an accessibility COMPUTED
// tweak: bit 0x4 (hot-key active) is cleared only when the current value is
// absent or the Windows default; a customised value is left alone.
func ClearFlagBit(cur core.RegValue, def string) (core.RegValue, string, bool) {
	defN, _ := strconv.Atoi(def)
	want := core.String(strconv.Itoa(defN &^ 0x4))
	if !cur.Exists {
		return want, "", true
	}
	n, err := strconv.Atoi(strings.TrimSpace(cur.Str))
	if err != nil || (cur.Type != "SZ" && cur.Type != "EXPAND_SZ") {
		return cur, "current value is not a number; left unchanged", false
	}
	if n&0x4 == 0 {
		return cur, "", true // already off (keep user's other bits)
	}
	if strconv.Itoa(n) != def {
		return cur, fmt.Sprintf("customised value %d (default %s) — left unchanged to keep your accessibility settings", n, def), false
	}
	return want, "", true
}

// MergeToken sets key=val inside a "k=v;k2=v2;" string, keeping all other
// tokens and their order.
func MergeToken(cur, key, val string) string {
	parts := strings.Split(cur, ";")
	var out []string
	found := false
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		k := p
		if i := strings.Index(p, "="); i >= 0 {
			k = p[:i]
		}
		if strings.EqualFold(strings.TrimSpace(k), key) {
			if !found {
				out = append(out, key+"="+val)
				found = true
			}
			continue
		}
		out = append(out, p)
	}
	if !found {
		out = append(out, key+"="+val)
	}
	return strings.Join(out, ";") + ";"
}
