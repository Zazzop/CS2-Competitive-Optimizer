package netx

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// snapshot is everything the network check asks PowerShell for. One process
// answers all of it: starting PowerShell and loading its network modules six
// times took longer than the queries.
type snapshot map[string]struct {
	JSON string `json:"json"`
	Err  string `json:"err"`
}

// snapshotScript builds the script. Every part has its own try/catch, so one
// failure stays one failure, and carries its answer as JSON text, exactly as
// the single commands get it (Windows PowerShell 5.1 can spoil nested arrays).
// ifIndex 0 (no route) leaves out the parts about that adapter.
func snapshotScript(ifIndex uint32) string {
	var b strings.Builder
	b.WriteString("$o = [ordered]@{}; ")
	part := func(name, script string) {
		fmt.Fprintf(&b, "try { $o['%s'] = @{ json = [string](@(%s) | ConvertTo-Json -Depth 6 -Compress) } } catch { $o['%s'] = @{ err = [string]$_ } }; ", name, script, name)
	}
	part("adapters", psAdapters)
	if ifIndex != 0 {
		part("dns", psDNS(ifIndex))
		part("props", psNICProps(ifIndex))
		part("power", fmt.Sprintf("$id = [string](Get-NetAdapter -InterfaceIndex %d).PnPDeviceID; if ($id) { %s }", ifIndex, psPower))
	}
	part("rules", psListRules)
	b.WriteString("if ($o['rules'].json) { ")
	part("profiles", psProfiles)
	b.WriteString("}; [pscustomobject]$o")
	return b.String()
}

func readSnapshot(c *cli.Ctx, ifIndex uint32) (snapshot, error) {
	var s snapshot
	// One process now does the work of six, so it gets more time than one read.
	err := core.PowerShellJSON(core.WithTimeout(c, core.TimeoutSlow), c.Run, snapshotScript(ifIndex), &s)
	return s, err
}

// part decodes one answer into v.
func (s snapshot) part(name string, v any) error {
	p, ok := s[name]
	switch {
	case !ok:
		return errors.New("no answer")
	case p.Err != "":
		return errors.New(strings.TrimSpace(p.Err))
	}
	return core.DecodeJSONList([]byte(p.JSON), v)
}
