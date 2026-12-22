package netx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

// Server blocker: outbound Windows Firewall rules (UDP only) for the exact
// relay IPv4 addresses of POPs the user chooses, so CS2's relay ping to
// them fails and matchmaking avoids those regions. Safety rules
// (docs/research/network.md §10.3):
//  1. only addresses verbatim from a freshly fetched GetSDRConfig;
//  2. exact /32s, never CIDR/ranges (Steam CMs sit between relay IPs);
//  3. UDP only (defence in depth);
//  4. refuse any address that appears in either Steam CM list;
//  5. at least minUnblockedPOPs worldwide relay POPs must stay unblocked;
//  6. one rule per POP named CS2OPT-Block-<pop> in group "CS2 Optimizer".

const (
	kindFirewall     = "netx-firewall"
	fwRulePrefix     = "CS2OPT-Block-"
	fwGroup          = "CS2 Optimizer"
	minUnblockedPOPs = 2
	maxIPsPerRule    = 64
)

var rePOPCode = regexp.MustCompile(`^[a-z0-9]{2,8}$`)

// FWRule is the journaled state of one CS2OPT-Block rule.
type FWRule struct {
	Name     string   `json:"name"`
	Exists   bool     `json:"exists"`
	Remote   []string `json:"remote,omitempty"`
	Revision uint64   `json:"revision,omitempty"`
}

func (r FWRule) validate() error {
	if !strings.HasPrefix(r.Name, fwRulePrefix) || !rePOPCode.MatchString(strings.TrimPrefix(r.Name, fwRulePrefix)) {
		return fmt.Errorf("firewall rule %q is not a cs2opt blocker rule", r.Name)
	}
	if !r.Exists {
		return nil
	}
	if len(r.Remote) == 0 || len(r.Remote) > maxIPsPerRule {
		return fmt.Errorf("firewall rule %s: invalid address count %d", r.Name, len(r.Remote))
	}
	for _, s := range r.Remote {
		a, err := netip.ParseAddr(s)
		if err != nil || !a.Is4() || strings.Contains(s, "/") || !isPublic(a) {
			return fmt.Errorf("firewall rule %s: %q is not a single public IPv4 address", r.Name, s)
		}
	}
	return nil
}

func isPublic(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast()
}

// fwScript returns the PowerShell that makes the rule match state r.
func fwScript(r FWRule) (string, error) {
	if err := r.validate(); err != nil {
		return "", err
	}
	s := "Get-NetFirewallRule -Name " + psQuote(r.Name) + " -ErrorAction SilentlyContinue | Remove-NetFirewallRule;"
	if !r.Exists {
		return s, nil
	}
	quoted := make([]string, len(r.Remote))
	for i, a := range r.Remote {
		quoted[i] = psQuote(a)
	}
	desc := fmt.Sprintf("CS2 Competitive Optimizer server blocker (SDR config revision %d). Remove with: cs2opt network blocker unblock", r.Revision)
	s += "New-NetFirewallRule -Name " + psQuote(r.Name) + " -DisplayName " + psQuote(r.Name) + " -Group " + psQuote(fwGroup) +
		" -Description " + psQuote(desc) + " -Direction Outbound -Action Block -Protocol UDP -Profile Any -Enabled True" +
		" -RemoteAddress @(" + strings.Join(quoted, ",") + ") | Out-Null"
	return s, nil
}

func applyFW(ctx context.Context, run core.Runner, r FWRule) error {
	s, err := fwScript(r)
	if err != nil {
		return err
	}
	_, err = core.PowerShell(core.WithTimeout(ctx, core.TimeoutChange), run, s)
	return err
}

type fwHandler struct{}

func (fwHandler) Validate(e *journal.Entry) error {
	var b, a FWRule
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if err := json.Unmarshal(e.After, &a); err != nil {
		return err
	}
	if b.Name != a.Name {
		return errors.New("firewall entry names differ")
	}
	if err := b.validate(); err != nil {
		return err
	}
	return a.validate()
}

func (fwHandler) Revert(ctx context.Context, env journal.Env, e *journal.Entry) error {
	var b FWRule
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	return applyFW(ctx, env.Run, b)
}

// existingRule is one installed blocker rule (Get-NetFirewallRule JSON).
type existingRule struct {
	Name    string   `json:"Name"`
	Enabled string   `json:"Enabled"`
	Action  string   `json:"Action"`
	Joined  string   `json:"Remote"` // comma-joined addresses
	Remote  []string `json:"-"`
}

func (e existingRule) POP() string { return strings.TrimPrefix(e.Name, fwRulePrefix) }

const psListRules = `Get-NetFirewallRule -Name 'CS2OPT-Block-*' -ErrorAction SilentlyContinue | ForEach-Object { ` +
	`$a = $_ | Get-NetFirewallAddressFilter; [pscustomobject]@{Name=$_.Name; Enabled=[string]$_.Enabled; Action=[string]$_.Action; Remote=(@($a.RemoteAddress) -join ',')} }`

func listRules(c *cli.Ctx) ([]existingRule, error) {
	var out []existingRule
	if err := core.PowerShellJSON(c, c.Run, psListRules, &out); err != nil {
		return nil, fmt.Errorf("enumerate firewall rules: %w", err)
	}
	return validRules(out), nil
}

func validRules(out []existingRule) []existingRule {
	var valid []existingRule
	for _, r := range out {
		r.Remote = splitList(r.Joined)
		if strings.HasPrefix(r.Name, fwRulePrefix) {
			valid = append(valid, r)
		}
	}
	sort.Slice(valid, func(i, j int) bool { return valid[i].Name < valid[j].Name })
	return valid
}

type fwProfile struct {
	Name    string `json:"Name"`
	Enabled bool   `json:"Enabled"`
}

const psProfiles = "Get-NetFirewallProfile | Select-Object Name,@{n='Enabled';e={[bool]$_.Enabled}}"

// firewallProfilesOff returns profiles whose firewall is disabled.
func firewallProfilesOff(c *cli.Ctx) []string {
	var ps []fwProfile
	if err := core.PowerShellJSON(c, c.Run, psProfiles, &ps); err != nil {
		return nil
	}
	return profilesOff(ps)
}

func profilesOff(ps []fwProfile) []string {
	var off []string
	for _, p := range ps {
		if !p.Enabled {
			off = append(off, p.Name)
		}
	}
	return off
}

// BlockPlan is the validated outcome of a block request.
type BlockPlan struct {
	Rules   []FWRule `json:"rules"`
	Befores []FWRule `json:"-"`
	Skipped []string `json:"skipped,omitempty"` // addresses refused (CM overlap)
	Remain  []string `json:"remainingPops"`
}

// planBlock validates a block request. It never trusts the caller: every
// address comes from cfg, CM addresses are refused, and the minimum of
// unblocked worldwide POPs is enforced.
func planBlock(cfg *SDRConfig, pops []string, existing []existingRule, cm map[netip.Addr]string) (BlockPlan, error) {
	var bp BlockPlan
	if len(cm) == 0 {
		return bp, errors.New("Steam CM safety list is empty; refusing to create rules")
	}
	blocked := map[string]bool{}
	for _, r := range existing {
		blocked[r.POP()] = true
	}
	var want []string
	for _, p := range pops {
		k, ok := cfg.Resolve(p)
		if !ok {
			return bp, fmt.Errorf("%w: unknown POP %q", cli.ErrUsage, p)
		}
		if !rePOPCode.MatchString(k) {
			return bp, fmt.Errorf("POP code %q has unexpected characters", k)
		}
		if len(cfg.Pops[k].RelayAddrs()) == 0 {
			return bp, fmt.Errorf("POP %s (%s) lists no relays: it is reached through other POPs and cannot be blocked", k, cfg.Pops[k].Desc)
		}
		want = append(want, k)
		blocked[k] = true
	}
	for _, k := range cfg.RelayCodes() {
		if !blocked[k] && !cfg.Pops[k].ChinaOnly() {
			bp.Remain = append(bp.Remain, k)
		}
	}
	if len(bp.Remain) < minUnblockedPOPs {
		return bp, fmt.Errorf("refusing: only %d worldwide relay POP(s) would remain unblocked (minimum %d) — CS2 would fail to reach any official server", len(bp.Remain), minUnblockedPOPs)
	}
	have := map[string]existingRule{}
	for _, r := range existing {
		have[r.Name] = r
	}
	for _, k := range want {
		r := FWRule{Name: fwRulePrefix + k, Exists: true, Revision: cfg.Revision}
		for _, a := range cfg.Pops[k].RelayAddrs() {
			if host, bad := cm[a]; bad {
				bp.Skipped = append(bp.Skipped, fmt.Sprintf("%s (%s is also Steam CM %s)", a, k, host))
				continue
			}
			r.Remote = append(r.Remote, a.String())
		}
		sort.Strings(r.Remote)
		if len(r.Remote) == 0 {
			return bp, fmt.Errorf("POP %s: every relay address is also a Steam login server; refusing", k)
		}
		if err := r.validate(); err != nil {
			return bp, err
		}
		before := FWRule{Name: r.Name}
		if e, ok := have[r.Name]; ok {
			before = FWRule{Name: r.Name, Exists: true, Remote: e.Remote}
			cur := append([]string(nil), e.Remote...)
			sort.Strings(cur)
			if equalStrings(cur, r.Remote) {
				continue // already up to date
			}
		}
		bp.Rules = append(bp.Rules, r)
		bp.Befores = append(bp.Befores, before)
	}
	return bp, nil
}

func runBlockerList(c *cli.Ctx, args []string) error {
	fs := c.Flags("network blocker list", "Shows relay POPs and the CS2OPT-Block firewall rules currently installed.")
	offline := fs.Bool("offline", false, "use the cached SDR config")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	var cfg *SDRConfig
	var err error
	if *offline {
		cfg, _, err = loadSDRCache(c)
	} else {
		cfg, _, err = loadSDR(c, true)
	}
	if err != nil {
		return err
	}
	rules, rerr := listRules(c)
	if rerr != nil {
		c.UI.Warn("%v", rerr)
	}
	type row struct {
		Code    string `json:"code"`
		Desc    string `json:"desc"`
		Relays  int    `json:"relays"`
		Blocked bool   `json:"blocked"`
		Stale   bool   `json:"stale,omitempty"`
	}
	ruleBy := map[string]existingRule{}
	for _, r := range rules {
		ruleBy[r.POP()] = r
	}
	var rows []row
	for _, k := range cfg.RelayCodes() {
		r := row{Code: k, Desc: cfg.Pops[k].Desc, Relays: len(cfg.Pops[k].RelayAddrs())}
		if e, ok := ruleBy[k]; ok {
			r.Blocked = true
			cur := map[string]bool{}
			for _, a := range e.Remote {
				cur[a] = true
			}
			for _, a := range cfg.Pops[k].RelayAddrs() {
				if !cur[a.String()] {
					r.Stale = true
				}
			}
		}
		rows = append(rows, r)
	}
	off := firewallProfilesOff(c)
	out := struct {
		Pops        []row          `json:"pops"`
		Rules       []existingRule `json:"rules"`
		ProfilesOff []string       `json:"firewallProfilesOff,omitempty"`
	}{rows, rules, off}
	return c.Emit(out, func() {
		c.UI.Header("Server blocker")
		var tr [][]string
		for _, r := range rows {
			st := ""
			if r.Blocked {
				st = c.UI.Red("BLOCKED")
				if r.Stale {
					st += c.UI.Yellow(" (stale: relays changed, re-run block)")
				}
			}
			tr = append(tr, []string{r.Code, r.Desc, fmt.Sprint(r.Relays), st})
		}
		c.UI.Table([]string{"POP", "LOCATION", "RELAYS", "STATUS"}, tr)
		if len(off) > 0 {
			c.UI.Warn("Windows Firewall is OFF for profile(s) %s: blocker rules have no effect there", strings.Join(off, ", "))
		}
		c.UI.Info("Block with: cs2opt network blocker block --pop <code> --apply   ·   undo: cs2opt network blocker unblock --all --apply")
	})
}

func runBlockerBlock(c *cli.Ctx, args []string) error {
	fs := c.Flags("network blocker block", "Blocks outbound UDP to the exact relay IPs of the given POPs (fresh config only).\n"+
		"Matchmaking then avoids those regions; it does not guarantee a server and can produce worse routes or longer queues.\n"+
		"Steam login servers are never blocked; at least 2 worldwide POPs always stay reachable.")
	pops := fs.String("pop", "", "comma list of POP codes to block, e.g. dxb,jnb")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	list := splitList(strings.ToLower(*pops))
	if len(list) == 0 {
		return fmt.Errorf("%w: --pop is required", cli.ErrUsage)
	}
	sp := c.UI.Spin("fetching fresh SDR config and Steam CM lists")
	cfg, _, err := loadSDR(c, false)
	var cm map[netip.Addr]string
	if err == nil {
		ctx, cancel := context.WithTimeout(c, 30*time.Second)
		cm, err = fetchCMAddrs(ctx)
		cancel()
		if err != nil {
			err = fmt.Errorf("cannot fetch Steam CM lists (safety check): %w", err)
		}
	}
	sp.Stop()
	if err != nil {
		return err
	}
	existing, err := listRules(c)
	if err != nil {
		return err
	}
	bp, err := planBlock(cfg, list, existing, cm)
	if err != nil {
		return err
	}
	for _, s := range bp.Skipped {
		c.UI.Warn("not blocking %s", s)
	}
	if off := firewallProfilesOff(c); len(off) > 0 {
		c.UI.Warn("Windows Firewall is OFF for profile(s) %s: rules will have no effect there", strings.Join(off, ", "))
	}
	plan := cli.Plan{Title: "Server blocker (outbound UDP firewall rules)",
		Warning: "Blocking regions can cause longer queues, match-confirm timeouts or indirect routes. Undo anytime: cs2opt network blocker unblock --all --apply"}
	for i, r := range bp.Rules {
		from := "no rule"
		if bp.Befores[i].Exists {
			from = fmt.Sprintf("rule with %d IPs (outdated)", len(bp.Befores[i].Remote))
		}
		plan.Changes = append(plan.Changes, cli.Change{Target: r.Name, From: from, To: fmt.Sprintf("block UDP to %d relay IPs", len(r.Remote)),
			Note: cfg.Pops[strings.TrimPrefix(r.Name, fwRulePrefix)].Desc})
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for i, r := range bp.Rules {
		if err := ss.Do(c, kindFirewall, r.Name, bp.Befores[i], r, func() error { return applyFW(c, c.Run, r) }); err != nil {
			return err
		}
	}
	c.UI.OK("blocked %d POP(s); %d worldwide POPs remain reachable. Restart CS2 matchmaking search to apply.", len(bp.Rules), len(bp.Remain))
	c.UI.Info("Verify in CS2 with `net_print_sdr_ping_times`: blocked POPs should show no ping.")
	return nil
}

func runBlockerUnblock(c *cli.Ctx, args []string) error {
	fs := c.Flags("network blocker unblock", "Removes CS2OPT-Block rules (only rules created by this tool).")
	pops := fs.String("pop", "", "comma list of POP codes to unblock")
	all := fs.Bool("all", false, "remove every CS2OPT-Block rule")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	want := map[string]bool{}
	for _, p := range splitList(strings.ToLower(*pops)) {
		want[p] = true
	}
	if !*all && len(want) == 0 {
		return fmt.Errorf("%w: give --pop <codes> or --all", cli.ErrUsage)
	}
	existing, err := listRules(c)
	if err != nil {
		return err
	}
	plan, befores := planUnblock(existing, want, *all)
	if len(plan.Changes) == 0 && !c.Opts.JSON {
		c.UI.OK("no matching CS2OPT-Block rules are installed")
		return nil
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	for _, b := range befores {
		after := FWRule{Name: b.Name}
		if err := ss.Do(c, kindFirewall, b.Name, b, after, func() error { return applyFW(c, c.Run, after) }); err != nil {
			return err
		}
	}
	c.UI.OK("removed %d rule(s)", len(befores))
	return nil
}

func planUnblock(existing []existingRule, want map[string]bool, all bool) (cli.Plan, []FWRule) {
	plan := cli.Plan{Title: "Remove server blocker rules"}
	var befores []FWRule
	for _, r := range existing {
		if !all && !want[r.POP()] {
			continue
		}
		b := FWRule{Name: r.Name, Exists: true, Remote: r.Remote}
		if b.validate() != nil {
			// Not something we would have written (edited by hand): still
			// removable by exact name, but journal it as "existed, no data".
			b = FWRule{Name: r.Name}
			if !rePOPCode.MatchString(r.POP()) {
				continue
			}
		}
		befores = append(befores, b)
		plan.Changes = append(plan.Changes, cli.Change{Target: r.Name, From: fmt.Sprintf("blocking %d IPs", len(r.Remote)), To: "removed"})
	}
	return plan, befores
}
