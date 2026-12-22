package win

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const (
	srKey    = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\SystemRestore`
	srFreq   = "SystemRestorePointCreationFrequency"
	kindRP   = "restorepoint"
	rpPrefix = "cs2opt "
)

// RestorePoint is one System Restore point.
type RestorePoint struct {
	Seq         int    `json:"SequenceNumber"`
	Description string `json:"Description"`
	Created     string `json:"Created"`
	Type        int    `json:"RestorePointType"`
}

// RestorePoints is the list result.
type RestorePoints struct {
	Protection string         `json:"systemProtection"`
	Note       string         `json:"note"`
	Points     []RestorePoint `json:"points"`
}

func (r RestorePoints) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, p := range r.Points {
		rows = append(rows, []string{fmt.Sprint(p.Seq), p.Created, p.Description, fmt.Sprint(p.Type)})
	}
	return []string{"seq", "created", "description", "type"}, rows
}

const listRPScript = `Get-ComputerRestorePoint | Select-Object SequenceNumber,Description,RestorePointType,@{n='Created';e={$_.ConvertToDateTime($_.CreationTime).ToString('o')}}`

func listRestorePoints(c *cli.Ctx) ([]RestorePoint, error) {
	var ps []RestorePoint
	err := psJSON(c, c.Run, listRPScript, &ps)
	return ps, err
}

type rpHandler struct{}

func (rpHandler) Validate(e *journal.Entry) error {
	if !strings.HasPrefix(e.Target, "restore point ") {
		return errors.New("not a restore point entry")
	}
	return nil
}

func (rpHandler) Revert(_ context.Context, _ journal.Env, e *journal.Entry) error {
	if failedApply(e) {
		return nil
	}
	return journal.CannotUndo("restore points are not removed by rollback; delete them in System Properties > System Protection > Configure > Delete if needed")
}

func restoreCommands() []*cli.Command {
	return []*cli.Command{
		{Path: "windows restorepoint list", Summary: "List System Restore points and System Protection state (admin)", Run: runRPList},
		{Path: "windows restorepoint create", Summary: "Create a restore point (handles the 24 h frequency limit, verifies)", Mutates: true, Run: runRPCreate},
	}
}

func runRPList(c *cli.Ctx, args []string) error {
	fs := c.Flags("windows restorepoint list", "")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	res := RestorePoints{}
	res.Protection, res.Note = SystemProtection(c.Reg, systemDrive())
	if err := c.RequireAdmin("listing restore points (Get-ComputerRestorePoint) needs administrator rights"); err != nil {
		return err
	}
	ps, err := listRestorePoints(c)
	if err != nil {
		return fmt.Errorf("list restore points: %w", err)
	}
	res.Points = ps
	return c.Emit(res, func() {
		c.UI.Header("System Restore")
		c.UI.KV([][2]string{{"System Protection", res.Protection + " — " + res.Note}})
		var rows [][]string
		for _, p := range res.Points {
			rows = append(rows, []string{fmt.Sprint(p.Seq), p.Created, p.Description})
		}
		if len(rows) == 0 {
			c.UI.Warn("no restore points")
			return
		}
		c.UI.Table([]string{"SEQ", "CREATED", "DESCRIPTION"}, rows)
	})
}

func runRPCreate(c *cli.Ctx, args []string) error {
	fs := c.Flags("windows restorepoint create", "Creates a MODIFY_SETTINGS restore point. The 24-hour creation limit is lifted temporarily and restored immediately.")
	desc := fs.String("description", "", "description (default: cs2opt <timestamp>)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	d := *desc
	if d == "" {
		d = rpPrefix + time.Now().Format("2006-01-02 15:04")
	}
	d = sanitizeDesc(d)
	if v, _ := c.Reg.Get("HKLM", `SOFTWARE\Policies\Microsoft\Windows NT\SystemRestore`, "DisableSR"); v.Exists && v.Num == 1 {
		return fmt.Errorf("System Restore is disabled by policy (DisableSR=1) — cs2opt does not change it")
	}
	if prot, note := SystemProtection(c.Reg, systemDrive()); prot != "on" {
		// Best-effort heuristic only: try anyway and verify by listing afterwards.
		c.UI.Warn("System Protection state: %s (%s). If it is off, enable it in SystemPropertiesProtection.exe for %s — cs2opt never enables it silently.", prot, note, systemDrive())
	}
	cur, err := c.Reg.Get("HKLM", srKey, srFreq)
	if err != nil {
		return err
	}
	plan := cli.Plan{Title: "Create a System Restore point", Changes: []cli.Change{
		{Target: `HKLM\` + srKey + `\` + srFreq, From: cur.String(), To: "0 (temporary)", Note: "lifts the 24 h limit; restored right after"},
		{Target: "restore point", From: "-", To: d, Note: "MODIFY_SETTINGS via Checkpoint-Computer"},
	}}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	if _, err := journal.SetRegistry(c, ss, c.Reg, "HKLM", srKey, srFreq, core.Dword(0)); err != nil {
		return err
	}
	createErr := ss.Do(c, kindRP, "restore point "+d, map[string]string{"description": d}, map[string]string{"description": d}, func() error {
		sp := c.UI.Spin("creating restore point (can take a minute)")
		defer sp.Stop()
		_, err := ps(c, c.Run, "Checkpoint-Computer -Description '"+d+"' -RestorePointType MODIFY_SETTINGS")
		return err
	})
	// Always put the frequency value back, even if creation failed.
	if _, err := journal.SetRegistry(c, ss, c.Reg, "HKLM", srKey, srFreq, cur); err != nil {
		c.UI.Warn("could not restore %s: %v (cs2opt rollback restores it)", srFreq, err)
	}
	if createErr != nil {
		return fmt.Errorf("restore point creation failed: %w", createErr)
	}
	ps, err := listRestorePoints(c)
	if err != nil {
		c.UI.Warn("created, but could not verify by listing: %v", err)
		return nil
	}
	for _, p := range ps {
		if p.Description == d {
			c.UI.OK("restore point #%d %q verified", p.Seq, d)
			return nil
		}
	}
	return fmt.Errorf("Checkpoint-Computer returned but no restore point %q is listed — System Protection is probably off for %s: enable it in SystemPropertiesProtection.exe (cs2opt does not enable it silently)", d, systemDrive())
}

// sanitizeDesc keeps the description safe inside a single-quoted PS string.
func sanitizeDesc(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\'' || r == '`' || r == '\u2018' || r == '\u2019' || r == '\u201A' || r == '\u201B' || r < 0x20 {
			continue
		}
		b.WriteRune(r)
	}
	out := b.String()
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}
