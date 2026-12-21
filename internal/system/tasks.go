package system

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const kindTask = "schtask"

// Task is one scheduled task (read through the Schedule.Service COM API,
// whose properties are locale independent — unlike schtasks.exe output).
type Task struct {
	Path       string   `json:"Path"`
	Enabled    bool     `json:"Enabled"`
	State      int      `json:"State"` // 0 unknown,1 disabled,2 queued,3 ready,4 running
	LastRun    string   `json:"LastRun"`
	LastResult int64    `json:"LastResult"`
	Author     string   `json:"Author"`
	Actions    []string `json:"Actions"`
	Triggers   []int    `json:"Triggers"`
	Curated    string   `json:"curated,omitempty"` // safe:<profile>, leave on, or never-touch
	Note       string   `json:"note,omitempty"`
}

// TriggerName maps TASK_TRIGGER_TYPE2 values.
func TriggerName(t int) string {
	switch t {
	case 0:
		return "event"
	case 1:
		return "time"
	case 2:
		return "daily"
	case 3:
		return "weekly"
	case 4, 5:
		return "monthly"
	case 6:
		return "idle"
	case 7:
		return "registration"
	case 8:
		return "boot"
	case 9:
		return "logon"
	case 11:
		return "session"
	}
	return fmt.Sprintf("type%d", t)
}

type curatedTask struct {
	Path, Profile, Why string
}

// Safe-to-disable tasks (privacy/telemetry; honest effect: background noise only, no FPS).
var safeTasks = []curatedTask{
	{`\Microsoft\Windows\Customer Experience Improvement Program\Consolidator`, "safe", "CEIP/SQM telemetry"},
	{`\Microsoft\Windows\Customer Experience Improvement Program\UsbCeip`, "safe", "CEIP USB telemetry"},
	{`\Microsoft\Windows\Application Experience\ProgramDataUpdater`, "safe", "telemetry program inventory"},
	{`\Microsoft\Windows\Application Experience\PcaPatchDbTask`, "safe", "compatibility database telemetry"},
	{`\Microsoft\Windows\Application Experience\MareBackup`, "safe", "compatibility telemetry backup"},
	{`\Microsoft\Windows\DiskDiagnostic\Microsoft-Windows-DiskDiagnosticDataCollector`, "safe", "disk diagnostic telemetry upload"},
	{`\Microsoft\Windows\Feedback\Siuf\DmClient`, "safe", "feedback"},
	{`\Microsoft\Windows\Feedback\Siuf\DmClientOnScenarioDownload`, "safe", "feedback"},
	{`\Microsoft\Windows\Maps\MapsToastTask`, "safe", "Maps"},
	{`\Microsoft\Windows\Maps\MapsUpdateTask`, "safe", "Maps"},
	{`\Microsoft\Windows\Autochk\Proxy`, "safe", "SQM data upload"},
	{`\Microsoft\Windows\Power Efficiency Diagnostics\AnalyzeSystem`, "safe", "power diagnostics"},
	{`\Microsoft\Windows\RetailDemo\CleanupOfflineContent`, "safe", "retail demo"},
	{`\Microsoft\Windows\Application Experience\StartupAppTask`, "moderate", "Task Manager 'Startup impact' becomes 'Not measured'"},
	{`\Microsoft\Windows\Device Information\Device`, "moderate", "device telemetry inventory"},
	{`\Microsoft\Windows\Device Information\Device User`, "moderate", "device telemetry inventory"},
	{`\Microsoft\Windows\Windows Error Reporting\QueueReporting`, "advanced", "loses crash reporting"},
}

const appraiserWhy = "checks whether this PC can take the next Windows version. With it off, Windows Update may stop offering that version, and FACEIT needs a current Windows"

// retiredTasks were on the list above in older versions. They can no longer be
// disabled, but rollback and --enable still accept them.
var retiredTasks = []curatedTask{
	{`\Microsoft\Windows\Application Experience\Microsoft Compatibility Appraiser`, "", appraiserWhy},
	{`\Microsoft\Windows\Application Experience\Microsoft Compatibility Appraiser Exp`, "", appraiserWhy},
}

// RetiredTask returns the retired entry for path.
func RetiredTask(path string) (curatedTask, bool) {
	for _, t := range retiredTasks {
		if strings.EqualFold(t.Path, path) {
			return t, true
		}
	}
	return curatedTask{}, false
}

// taskChangeable reports a task that rollback may set.
func taskChangeable(path string) bool {
	_, cur := CuratedTask(path)
	_, old := RetiredTask(path)
	return (cur || old) && !TaskProtected(path)
}

// Prefixes never touched (Windows Update, security, licensing, time, SSD TRIM...).
var neverTouchTasks = []string{
	`\Microsoft\Windows\UpdateOrchestrator\`, `\Microsoft\Windows\WindowsUpdate\`, `\Microsoft\Windows\WaaSMedic\`,
	`\Microsoft\Windows\InstallService\`, `\Microsoft\Windows\Windows Defender\`, `\Microsoft\Windows\ExploitGuard\`,
	`\Microsoft\Windows\TPM\`, `\Microsoft\Windows\BitLocker\`, `\Microsoft\Windows\Time Synchronization\`,
	`\Microsoft\Windows\SoftwareProtectionPlatform\`, `\Microsoft\Windows\Defrag\`, `\Microsoft\Windows\Clip\`,
	`\Microsoft\Windows\Subscription\`, `\Microsoft\Windows\WindowsColorSystem\`, `\Microsoft\Windows\Registry\`,
	`\Microsoft\Windows\Chkdsk\`, `\Microsoft\Windows\Data Integrity Scan\`, `\Microsoft\Windows\Servicing\`,
	`\Microsoft\Windows\Plug and Play\`, `\Microsoft\Windows\TaskScheduler\`, `\Microsoft\Windows\AppxDeploymentClient\`,
	`\Microsoft\Windows\XblGameSave\`, `\Microsoft\XblGameSave\`,
}

// Never-touch name fragments for third-party tasks (anti-cheat, GPU vendors).
var neverTouchFragments = []string{"faceit", "vanguard", "riot", "easyanticheat", "battleye", "nvidia", "amd", "radeon", "intel", "steam"}

// CuratedTask returns the curated safe entry for path.
func CuratedTask(path string) (curatedTask, bool) {
	for _, t := range safeTasks {
		if strings.EqualFold(t.Path, path) {
			return t, true
		}
	}
	return curatedTask{}, false
}

// TaskProtected reports whether a task must never be changed.
func TaskProtected(path string) bool {
	up := strings.ToUpper(path)
	for _, p := range neverTouchTasks {
		if strings.HasPrefix(up, strings.ToUpper(p)) {
			return true
		}
	}
	low := strings.ToLower(path)
	for _, f := range neverTouchFragments {
		if strings.Contains(low, f) {
			return true
		}
	}
	return false
}

const tasksScript = `$s=New-Object -ComObject Schedule.Service;$s.Connect();$out=New-Object System.Collections.ArrayList;` +
	`function W($f){try{$ts=$f.GetTasks(1)}catch{$ts=@()};foreach($t in $ts){$a=@();$tr=@();$au='';` +
	`try{$d=$t.Definition;$au=[string]$d.RegistrationInfo.Author;foreach($x in $d.Actions){if($x.Type -eq 0){$a+=([string]$x.Path+' '+[string]$x.Arguments).Trim()}else{$a+=('com/other type '+$x.Type)}};foreach($x in $d.Triggers){$tr+=[int]$x.Type}}catch{};` +
	`$lr='';try{if($t.LastRunTime.Year -gt 1999){$lr=$t.LastRunTime.ToString('o')}}catch{};` +
	`[void]$out.Add([pscustomobject]@{Path=[string]$t.Path;Enabled=[bool]$t.Enabled;State=[int]$t.State;LastRun=$lr;LastResult=[int64]$t.LastTaskResult;Author=$au;Actions=@($a);Triggers=@($tr)})};` +
	`try{$fs=$f.GetFolders(0)}catch{$fs=@()};foreach($sub in $fs){W $sub}};W ($s.GetFolder('\'));$out`

// ListTasks enumerates all scheduled tasks.
func ListTasks(c *cli.Ctx) ([]Task, error) {
	var ts []Task
	if err := psJSON(c, c.Run, tasksScript, &ts); err != nil {
		return nil, err
	}
	for i := range ts {
		if ct, ok := CuratedTask(ts[i].Path); ok {
			ts[i].Curated, ts[i].Note = "safe:"+ct.Profile, ct.Why
		} else if rt, ok := RetiredTask(ts[i].Path); ok {
			ts[i].Curated = "leave on"
			if !ts[i].Enabled {
				ts[i].Note = "DISABLED: " + rt.Why + ". Turn it on again: cs2opt system tasks --enable \"" + rt.Path + "\" --apply"
			} else {
				ts[i].Note = rt.Why
			}
		} else if TaskProtected(ts[i].Path) {
			ts[i].Curated = "never-touch"
		}
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].Path < ts[j].Path })
	return ts, nil
}

// TaskList is the `system tasks` result.
type TaskList struct {
	Tasks []Task `json:"tasks"`
}

func (l TaskList) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, t := range l.Tasks {
		var tr []string
		for _, x := range t.Triggers {
			tr = append(tr, TriggerName(x))
		}
		rows = append(rows, []string{t.Path, fmt.Sprint(t.Enabled), fmt.Sprint(t.State), t.LastRun, fmt.Sprintf("0x%X", uint32(t.LastResult)),
			t.Author, strings.Join(tr, " "), strings.Join(t.Actions, " | "), t.Curated})
	}
	return []string{"path", "enabled", "state", "lastRun", "lastResult", "author", "triggers", "actions", "curated"}, rows
}

type taskState struct {
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
}

type taskHandler struct{}

func (taskHandler) Validate(e *journal.Entry) error {
	var s taskState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	if !taskChangeable(s.Path) {
		return fmt.Errorf("task %s is not on the curated list", s.Path)
	}
	return nil
}

func (taskHandler) Revert(ctx context.Context, env journal.Env, e *journal.Entry) error {
	var s taskState
	if err := json.Unmarshal(e.Before, &s); err != nil {
		return err
	}
	return setTask(ctx, env.Run, s.Path, s.Enabled)
}

func splitTaskPath(p string) (folder, name string) {
	i := strings.LastIndex(p, `\`)
	return p[:i+1], p[i+1:]
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func setTask(ctx context.Context, r core.Runner, path string, enabled bool) error {
	if !taskChangeable(path) {
		return errors.New("refusing: task not curated")
	}
	folder, name := splitTaskPath(path)
	verb := "Disable-ScheduledTask"
	if enabled {
		verb = "Enable-ScheduledTask"
	}
	_, err := ps(ctx, r, verb+" -TaskPath "+psQuote(folder)+" -TaskName "+psQuote(name)+" | Out-Null")
	return err
}

func runTasks(c *cli.Ctx, args []string) error {
	fs := c.Flags("system tasks", "Scheduled tasks via the Task Scheduler COM API (locale independent). Only curated telemetry tasks can be disabled.")
	rec := fs.Bool("recommended", false, "show only the curated safe-to-disable tasks")
	disable := fs.String("disable", "", `disable a curated task (full path, e.g. "\Microsoft\Windows\Customer Experience Improvement Program\Consolidator")`)
	enable := fs.String("enable", "", "re-enable a curated task")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	sp := c.UI.Spin("reading scheduled tasks")
	ts, err := ListTasks(c)
	sp.Stop()
	if err != nil {
		return fmt.Errorf("task enumeration failed: %w", err)
	}
	if *disable != "" || *enable != "" {
		path, en := *disable, false
		if *enable != "" {
			path, en = *enable, true
		}
		if TaskProtected(path) {
			return fmt.Errorf("%s is on the never-touch list (Windows Update/security/licensing/time/TRIM/anti-cheat)", path)
		}
		ct, ok := CuratedTask(path)
		if rt, retired := RetiredTask(path); retired {
			if !en {
				return fmt.Errorf("%w: %s stays on: it %s", cli.ErrUsage, rt.Path, rt.Why)
			}
			ct, ok = rt, true
		}
		if !ok {
			return fmt.Errorf("%w: %s is not on the curated list (see: cs2opt system tasks --recommended)", cli.ErrUsage, path)
		}
		var cur *Task
		for i := range ts {
			if strings.EqualFold(ts[i].Path, ct.Path) {
				cur = &ts[i]
			}
		}
		if cur == nil {
			return fmt.Errorf("task %s does not exist on this Windows build", ct.Path)
		}
		plan := cli.Plan{Title: "Scheduled task"}
		if cur.Enabled != en {
			plan.Changes = []cli.Change{{Target: cur.Path, From: enabledWord(cur.Enabled), To: enabledWord(en), Note: ct.Why}}
		}
		ss, err := c.Gate(plan)
		if err != nil || ss == nil {
			return err
		}
		return ss.Do(c, kindTask, cur.Path, taskState{cur.Path, cur.Enabled}, taskState{cur.Path, en}, func() error {
			return setTask(c, c.Run, cur.Path, en)
		})
	}
	res := TaskList{}
	for _, t := range ts {
		if *rec && !strings.HasPrefix(t.Curated, "safe") {
			continue
		}
		res.Tasks = append(res.Tasks, t)
	}
	return c.Emit(res, func() {
		u := c.UI
		u.Header(fmt.Sprintf("Scheduled tasks — %d shown", len(res.Tasks)))
		var rows [][]string
		for _, t := range res.Tasks {
			var tr []string
			for _, x := range t.Triggers {
				tr = append(tr, TriggerName(x))
			}
			rows = append(rows, []string{t.Path, enabledWord(t.Enabled), t.LastRun, strings.Join(tr, ","), t.Curated, t.Note})
		}
		u.Table([]string{"TASK", "STATE", "LAST RUN", "TRIGGERS", "CURATED", "NOTE"}, rows)
		u.Info("honest note: disabling telemetry tasks reduces background noise; it does not raise FPS")
	})
}

func enabledWord(b bool) string {
	if b {
		return "enabled"
	}
	return "disabled"
}
