package netx

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

// Network repair actions (docs/research/network.md §9). They are repairs,
// not optimisations. winsock/IP resets cannot be undone automatically.

const kindReset = "netx-reset"

// ResetAction is the journaled description of one repair action.
type ResetAction struct {
	Action string `json:"action"` // dns | dhcp | adapter | winsock | ip
	GUID   string `json:"guid,omitempty"`
	Backup string `json:"backup,omitempty"` // file with the pre-reset IP configuration
}

var resetActions = map[string]bool{"dns": true, "dhcp": true, "adapter": true, "winsock": true, "ip": true}

type resetHandler struct{}

func (resetHandler) Validate(e *journal.Entry) error {
	var b ResetAction
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if !resetActions[b.Action] {
		return fmt.Errorf("unknown reset action %q", b.Action)
	}
	if b.GUID != "" && !reGUID.MatchString(b.GUID) {
		return fmt.Errorf("invalid adapter GUID")
	}
	return nil
}

// Revert: cache flush, DHCP renew and adapter restart leave no state to
// restore (no-op). winsock/IP resets are not reversible: explain how to
// recover manually.
func (resetHandler) Revert(_ context.Context, _ journal.Env, e *journal.Entry) error {
	var b ResetAction
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	switch b.Action {
	case "winsock":
		return journal.CannotUndo("a Winsock reset cannot be undone automatically: reinstall the VPN/security software whose network components (LSPs) stopped working")
	case "ip":
		msg := "a TCP/IP reset cannot be undone automatically: re-enter static IP/DNS settings manually"
		if b.Backup != "" {
			msg += " using the backup in " + b.Backup
		}
		return journal.CannotUndo("%s", msg)
	}
	return nil
}

const psIPBackup = `$o = [ordered]@{}; $o.Time = (Get-Date).ToString('o'); ` +
	`$o.Addresses = @(Get-NetIPAddress -ErrorAction SilentlyContinue | Select-Object InterfaceIndex,InterfaceAlias,IPAddress,PrefixLength,@{n='Family';e={[int]$_.AddressFamily}},@{n='Origin';e={[int]$_.PrefixOrigin}}); ` +
	`$o.Routes = @(Get-NetRoute -ErrorAction SilentlyContinue | Where-Object { $_.DestinationPrefix -in '0.0.0.0/0','::/0' } | Select-Object InterfaceIndex,DestinationPrefix,NextHop,RouteMetric); ` +
	`$o.Dns = @(Get-DnsClientServerAddress -ErrorAction SilentlyContinue | Select-Object InterfaceIndex,InterfaceAlias,@{n='Family';e={[int]$_.AddressFamily}},@{n='Servers';e={$_.ServerAddresses -join ','}}); ` +
	`$o.Interfaces = @(Get-NetIPInterface -ErrorAction SilentlyContinue | Select-Object InterfaceIndex,InterfaceAlias,@{n='Family';e={[int]$_.AddressFamily}},@{n='Dhcp';e={[int]$_.Dhcp}},NlMtu,InterfaceMetric); ` +
	`[pscustomobject]$o`

type resetStep struct {
	ResetAction
	Title  string
	Reboot bool
	Drops  bool
	Run    func() error
}

func runReset(c *cli.Ctx, args []string) error {
	fs := c.Flags("network reset", "Repair actions (preview unless --apply). These are repairs for broken networking, not optimisations.\n"+
		"  --dns      flush the DNS client cache (Clear-DnsClientCache)\n"+
		"  --dhcp     release and renew the DHCP lease of the adapter (disconnects briefly)\n"+
		"  --adapter  restart the adapter (disconnects 2-10 s)\n"+
		"  --winsock  netsh winsock reset (REBOOT required; removes LSPs; NOT reversible)\n"+
		"  --ip       netsh int ip reset (REBOOT required; WIPES static IP/DNS; NOT reversible; config is backed up first)")
	dns := fs.Bool("dns", false, "flush the DNS cache")
	dhcp := fs.Bool("dhcp", false, "release + renew DHCP on the adapter")
	restart := fs.Bool("adapter", false, "restart the adapter")
	winsock := fs.Bool("winsock", false, "Winsock catalog reset (reboot required)")
	ip := fs.Bool("ip", false, "TCP/IP stack reset (reboot required, wipes static settings)")
	ifIndex := fs.Int("if", 0, "ifIndex for --dhcp/--adapter (default: default-route adapter)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if !*dns && !*dhcp && !*restart && !*winsock && !*ip {
		return fmt.Errorf("%w: choose at least one of --dns --dhcp --adapter --winsock --ip", cli.ErrUsage)
	}
	var a Adapter
	if *dhcp || *restart {
		var err error
		a, _, err = selectAdapter(c, *ifIndex, false)
		if err != nil {
			return err
		}
	}
	var steps []resetStep
	if *dns {
		steps = append(steps, resetStep{ResetAction: ResetAction{Action: "dns"}, Title: "DNS client cache", Run: func() error {
			_, err := core.PowerShell(c, c.Run, "Clear-DnsClientCache")
			return err
		}})
	}
	if *dhcp {
		guid := a.GUID
		steps = append(steps, resetStep{ResetAction: ResetAction{Action: "dhcp", GUID: guid}, Title: "DHCP lease of " + a.Name, Drops: true, Run: func() error {
			// ipconfig takes the adapter alias; it is passed as an argument, not parsed.
			if _, err := c.Run.Run(core.WithTimeout(c, core.TimeoutChange), "ipconfig.exe", "/release", a.Name); err != nil {
				return err
			}
			_, err := c.Run.Run(core.WithTimeout(c, core.TimeoutChange), "ipconfig.exe", "/renew", a.Name)
			return err
		}})
	}
	if *restart {
		steps = append(steps, resetStep{ResetAction: ResetAction{Action: "adapter", GUID: a.GUID}, Title: "adapter " + a.Name, Drops: true, Run: func() error {
			_, err := core.PowerShell(core.WithTimeout(c, core.TimeoutChange), c.Run, "$a = @(Get-NetAdapter | Where-Object { $_.InterfaceGuid -eq "+psQuote(a.GUID)+" }); if ($a.Count -ne 1) { throw 'adapter not found' }; Restart-NetAdapter -Name $a[0].Name -Confirm:$false")
			return err
		}})
	}
	if *winsock {
		steps = append(steps, resetStep{ResetAction: ResetAction{Action: "winsock"}, Title: "Winsock catalog", Reboot: true, Drops: true, Run: func() error {
			_, err := c.Run.Run(core.WithTimeout(c, core.TimeoutChange), "netsh.exe", "winsock", "reset")
			return err
		}})
	}
	if *ip {
		steps = append(steps, resetStep{ResetAction: ResetAction{Action: "ip"}, Title: "TCP/IP stack", Reboot: true, Drops: true})
	}
	plan := cli.Plan{Title: "Network repair"}
	var warn []string
	for _, s := range steps {
		ch := cli.Change{Target: s.Title, From: "current", To: "reset"}
		switch {
		case s.Action == "ip":
			ch.Note = "NOT reversible; reboot; static IP/DNS wiped (backup saved)"
		case s.Reboot:
			ch.Note = "NOT reversible; reboot required"
		case s.Drops:
			ch.Note = "brief disconnect"
		}
		plan.Changes = append(plan.Changes, ch)
		if s.Drops {
			warn = append(warn, s.Title)
		}
	}
	if len(warn) > 0 {
		plan.Warning = "This DISCONNECTS the network (" + strings.Join(warn, ", ") + "): Steam, a running CS2 match and voice will drop. Never run during a match."
	}
	if *winsock || *ip {
		plan.Warning += " Winsock/IP resets need a reboot and cannot be rolled back automatically."
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	reboot := false
	for _, s := range steps {
		s := s
		if s.Action == "ip" {
			dir, err := ss.BlobDir()
			if err != nil {
				return err
			}
			backup := filepath.Join(dir, "ip-config-before-reset.json")
			out, err := core.PowerShell(c, c.Run, psIPBackup+" | ConvertTo-Json -Depth 5")
			if err != nil {
				return fmt.Errorf("refusing TCP/IP reset: could not back up the current IP configuration: %w", err)
			}
			if err := os.WriteFile(backup, out, 0o600); err != nil {
				return fmt.Errorf("refusing TCP/IP reset: backup not written: %w", err)
			}
			c.UI.Info("IP configuration backed up to %s", backup)
			s.Backup = backup
			s.Run = func() error {
				if _, err := c.Run.Run(core.WithTimeout(c, core.TimeoutChange), "netsh.exe", "int", "ip", "reset"); err != nil {
					return err
				}
				_, err := c.Run.Run(core.WithTimeout(c, core.TimeoutChange), "netsh.exe", "int", "ipv6", "reset")
				return err
			}
		}
		if err := ss.Do(c, kindReset, s.Title, s.ResetAction, map[string]string{"state": "reset"}, s.Run); err != nil {
			return fmt.Errorf("%s: %w", s.Title, err)
		}
		reboot = reboot || s.Reboot
		c.UI.OK("%s reset", s.Title)
	}
	if reboot {
		c.UI.Warn("restart Windows to complete the Winsock/TCP/IP reset")
	}
	return nil
}
