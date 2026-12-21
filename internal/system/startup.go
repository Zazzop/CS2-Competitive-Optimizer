package system

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const approvedBase = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved`

type startupSource struct {
	ID       string
	Hive     string
	Path     string // registry Run key ("" for folders)
	Folder   func() string
	Approved string // StartupApproved subkey ("" = read-only, e.g. RunOnce)
}

var startupSources = []startupSource{
	{ID: "hkcu-run", Hive: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Run`, Approved: "Run"},
	{ID: "hklm-run", Hive: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`, Approved: "Run"},
	{ID: "hklm-run32", Hive: "HKLM", Path: `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Run`, Approved: "Run32"},
	{ID: "hkcu-runonce", Hive: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\RunOnce`},
	{ID: "hklm-runonce", Hive: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\RunOnce`},
	{ID: "hklm-runonce32", Hive: "HKLM", Path: `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\RunOnce`},
	{ID: "user-folder", Hive: "HKCU", Approved: "StartupFolder", Folder: func() string {
		return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs\Startup`)
	}},
	{ID: "common-folder", Hive: "HKLM", Approved: "StartupFolder", Folder: func() string {
		pd := os.Getenv("ProgramData")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		return filepath.Join(pd, `Microsoft\Windows\Start Menu\Programs\StartUp`)
	}},
}

// StartupEntry is one autostart item.
type StartupEntry struct {
	Source     string    `json:"source"`
	Name       string    `json:"name"`
	Command    string    `json:"command"`
	Target     string    `json:"target"`
	Enabled    bool      `json:"enabled"`
	ReadOnly   bool      `json:"readOnly"` // RunOnce: managed by installers
	DisabledAt time.Time `json:"disabledAt,omitempty"`
	Publisher  string    `json:"publisher"`
	Signature  string    `json:"signature"` // Valid, NotSigned, FileMissing, ...
	hive       string
	approved   string
}

// StartupList is the `system startup` result.
type StartupList struct {
	Entries []StartupEntry `json:"entries"`
	Enabled int            `json:"enabled"`
}

func (l StartupList) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, e := range l.Entries {
		rows = append(rows, []string{e.Source, e.Name, fmt.Sprint(e.Enabled), e.Publisher, e.Signature, e.Target, e.Command})
	}
	return []string{"source", "name", "enabled", "publisher", "signature", "target", "command"}, rows
}

// ApprovedBytes encodes a StartupApproved value: 0x02 + zeros = enabled,
// 0x03 + FILETIME(UTC) of disabling = disabled (Task Manager format).
func ApprovedBytes(enabled bool, t time.Time) []byte {
	b := make([]byte, 12)
	if enabled {
		b[0] = 0x02
		return b
	}
	b[0] = 0x03
	ft := uint64(t.UnixNano()/100) + 116444736000000000
	binary.LittleEndian.PutUint64(b[4:], ft)
	return b
}

// ParseApproved decodes a StartupApproved value. A missing value means
// enabled; an odd first byte (0x03, 0x07) means disabled. The FILETIME may
// legitimately be all zero (installers write 03 00..00).
func ParseApproved(v core.RegValue) (bool, time.Time) {
	if !v.Exists || len(v.Bin) < 4 {
		return true, time.Time{}
	}
	if v.Bin[0]&0x01 == 0 {
		return true, time.Time{}
	}
	var t time.Time
	if len(v.Bin) >= 12 {
		if ft := binary.LittleEndian.Uint64(v.Bin[4:12]); ft > 116444736000000000 {
			t = time.Unix(0, int64(ft-116444736000000000)*100).UTC()
		}
	}
	return false, t
}

var envRe = regexp.MustCompile(`%([A-Za-z0-9_()]+)%`)

// ExtractExe pulls the executable path out of a Run command line.
func ExtractExe(cmd string) string {
	cmd = strings.TrimSpace(envRe.ReplaceAllStringFunc(cmd, func(m string) string {
		if v := os.Getenv(strings.Trim(m, "%")); v != "" {
			return v
		}
		return m
	}))
	if strings.HasPrefix(cmd, `"`) {
		if i := strings.Index(cmd[1:], `"`); i >= 0 {
			return cmd[1 : i+1]
		}
		return strings.Trim(cmd, `"`)
	}
	low := strings.ToLower(cmd)
	if i := strings.Index(low, ".exe"); i >= 0 {
		return cmd[:i+4]
	}
	if f := strings.Fields(cmd); len(f) > 0 {
		return f[0]
	}
	return ""
}

// ReadStartup enumerates autostart entries (no publisher lookup).
func ReadStartup(reg core.Registry) []StartupEntry {
	var out []StartupEntry
	for _, s := range startupSources {
		var items []StartupEntry
		if s.Folder != nil {
			dir := s.Folder()
			ents, _ := os.ReadDir(dir)
			for _, e := range ents {
				if e.IsDir() || strings.EqualFold(e.Name(), "desktop.ini") {
					continue
				}
				p := filepath.Join(dir, e.Name())
				items = append(items, StartupEntry{Name: e.Name(), Command: p, Target: p})
			}
		} else {
			names, _ := reg.Values(s.Hive, s.Path)
			for _, n := range names {
				if n == "" {
					continue
				}
				v, err := reg.Get(s.Hive, s.Path, n)
				if err != nil || !v.Exists {
					continue
				}
				items = append(items, StartupEntry{Name: n, Command: v.Str, Target: ExtractExe(v.Str)})
			}
		}
		for _, it := range items {
			it.Source, it.hive, it.Enabled = s.ID, s.Hive, true
			if s.Approved == "" {
				it.ReadOnly = true
			} else {
				it.approved = approvedBase + `\` + s.Approved
				av, _ := reg.Get(s.Hive, it.approved, it.Name)
				it.Enabled, it.DisabledAt = ParseApproved(av)
			}
			out = append(out, it)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

type sigInfo struct {
	Path    string `json:"Path"`
	Target  string `json:"Target"`
	Status  string `json:"Status"`
	Signer  string `json:"Signer"`
	Company string `json:"Company"`
}

const sigScript = `$in=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s'))|ConvertFrom-Json;` +
	`foreach($p in @($in)){$t=[string]$p;if($t -like '*.lnk'){try{$t=(New-Object -ComObject WScript.Shell).CreateShortcut($t).TargetPath}catch{}};` +
	`$o=[ordered]@{Path=[string]$p;Target=$t;Status='FileMissing';Signer='';Company=''};` +
	`if($t -and (Test-Path -LiteralPath $t -PathType Leaf)){try{$s=Get-AuthenticodeSignature -LiteralPath $t;$o.Status=[string]$s.Status;` +
	`if($s.SignerCertificate){$o.Signer=$s.SignerCertificate.GetNameInfo('SimpleName',$false)}}catch{$o.Status='Unknown'};` +
	`try{$o.Company=[string](Get-Item -LiteralPath $t).VersionInfo.CompanyName}catch{}};[pscustomobject]$o}`

// FillPublishers resolves .lnk targets and Authenticode signers in one
// PowerShell call (handles catalog-signed Windows binaries too).
func FillPublishers(c *cli.Ctx, es []StartupEntry) error {
	var paths []string
	for _, e := range es {
		if e.Target != "" {
			paths = append(paths, e.Target)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	js, _ := json.Marshal(paths)
	var infos []sigInfo
	if err := psJSON(core.WithTimeout(c, core.TimeoutSlow), c.Run, fmt.Sprintf(sigScript, base64.StdEncoding.EncodeToString(js)), &infos); err != nil {
		return err
	}
	by := map[string]sigInfo{}
	for _, i := range infos {
		by[strings.ToLower(i.Path)] = i
	}
	for k := range es {
		i, ok := by[strings.ToLower(es[k].Target)]
		if !ok {
			continue
		}
		if i.Target != "" {
			es[k].Target = i.Target
		}
		es[k].Signature = i.Status
		es[k].Publisher = i.Signer
		if es[k].Publisher == "" && i.Company != "" {
			es[k].Publisher = i.Company + " (unsigned version info)"
		}
	}
	return nil
}

func runStartup(c *cli.Ctx, args []string) error {
	fs := c.Flags("system startup", "Lists Run/RunOnce/WOW6432Node keys and Startup folders with Task Manager's enabled state and publisher.\n"+
		"Disable/enable uses StartupApproved (exactly what Task Manager does): reversible, the Run entry itself is never deleted.")
	disable := fs.String("disable", "", "disable the entry with this name")
	enable := fs.String("enable", "", "re-enable the entry with this name")
	source := fs.String("source", "", "restrict --disable/--enable to a source id (hkcu-run, hklm-run, hklm-run32, user-folder, common-folder)")
	noPub := fs.Bool("no-publisher", false, "skip the Authenticode lookup (faster)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	es := ReadStartup(c.Reg)
	if *disable != "" || *enable != "" {
		if *disable != "" && *enable != "" {
			return fmt.Errorf("%w: use either --disable or --enable", cli.ErrUsage)
		}
		return toggleStartup(c, es, *disable+*enable, *source, *disable != "")
	}
	if !*noPub {
		sp := c.UI.Spin("checking publishers (Authenticode)")
		err := FillPublishers(c, es)
		sp.Stop()
		if err != nil {
			c.UI.Warn("publisher lookup failed: %v", err)
		}
	}
	res := StartupList{Entries: es}
	for _, e := range es {
		if e.Enabled && !e.ReadOnly {
			res.Enabled++
		}
	}
	return c.Emit(res, func() {
		u := c.UI
		u.Header(fmt.Sprintf("Startup apps — %d enabled", res.Enabled))
		var rows [][]string
		for _, e := range es {
			st := u.Green("enabled")
			switch {
			case e.ReadOnly:
				st = "run-once"
			case !e.Enabled:
				st = u.Dim("disabled")
			}
			rows = append(rows, []string{e.Name, st, e.Source, e.Publisher, e.Signature, e.Target})
		}
		u.Table([]string{"NAME", "STATE", "SOURCE", "PUBLISHER", "SIGNATURE", "TARGET"}, rows)
		u.Info("disable with: cs2opt system startup --disable \"NAME\" --apply   (RunOnce entries are installer-managed and read-only)")
		u.Info("apps from the Microsoft Store are not in this list: see Settings > Apps > Startup")
	})
}

func toggleStartup(c *cli.Ctx, es []StartupEntry, name, source string, disable bool) error {
	var m []StartupEntry
	for _, e := range es {
		if strings.EqualFold(e.Name, name) && (source == "" || strings.EqualFold(e.Source, source)) {
			m = append(m, e)
		}
	}
	switch {
	case len(m) == 0:
		return fmt.Errorf("%w: no startup entry named %q (see: cs2opt system startup)", cli.ErrUsage, name)
	case len(m) > 1:
		var srcs []string
		for _, e := range m {
			srcs = append(srcs, e.Source)
		}
		return fmt.Errorf("%w: %q exists in several sources (%s) — add --source", cli.ErrUsage, name, strings.Join(srcs, ", "))
	case m[0].ReadOnly:
		return fmt.Errorf("%q is a RunOnce entry (installer-managed, runs once) — not changed", name)
	}
	e := m[0]
	plan := cli.Plan{Title: "Startup app", PerUserProfile: true}
	if e.Enabled == !disable {
		return c.Emit(plan, func() {
			c.UI.OK("%s is already %s", e.Name, map[bool]string{true: "disabled", false: "enabled"}[disable])
		})
	}
	nv := core.RegValue{Exists: true, Type: "BINARY", Bin: ApprovedBytes(!disable, time.Now())}
	from, to := "enabled", "disabled"
	if !disable {
		from, to = to, from
	}
	plan.Changes = []cli.Change{{Target: e.Name + " (" + e.Source + ")", From: from, To: to,
		Note: `StartupApproved ` + e.hive + `\` + e.approved + "; takes effect at next sign-in"}}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	if _, err := journal.SetRegistry(c, ss, c.Reg, e.hive, e.approved, e.Name, nv); err != nil {
		return err
	}
	c.UI.OK("%s %s (running instances are not closed)", e.Name, to)
	return nil
}
