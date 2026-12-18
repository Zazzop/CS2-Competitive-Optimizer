package netx

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

func cmSet(addrs ...string) map[netip.Addr]string {
	m := map[netip.Addr]string{}
	for _, a := range addrs {
		m[netip.MustParseAddr(a)] = "cm"
	}
	return m
}

func TestPlanBlockUsesExactRelayIPsOnly(t *testing.T) {
	cfg := fixtureCfg(t)
	// The real netfilter CM 155.133.248.38 sits between ams relays .37 and .40.
	bp, err := planBlock(cfg, []string{"AMS"}, nil, cmSet("155.133.248.38", "155.133.248.39"))
	if err != nil {
		t.Fatal(err)
	}
	if len(bp.Rules) != 1 || bp.Rules[0].Name != "CS2OPT-Block-ams" {
		t.Fatalf("rules = %+v", bp.Rules)
	}
	got := strings.Join(bp.Rules[0].Remote, ",")
	if got != "155.133.248.36,155.133.248.37,155.133.248.40,155.133.248.41" {
		t.Errorf("remote = %s", got)
	}
	for _, r := range bp.Rules[0].Remote {
		if strings.Contains(r, "/") || r == "155.133.248.38" {
			t.Errorf("non-/32 or CM address in rule: %s", r)
		}
	}
	if bp.Rules[0].Revision != cfg.Revision {
		t.Error("revision not recorded")
	}
}

func TestPlanBlockRefusesCMAddresses(t *testing.T) {
	cfg := fixtureCfg(t)
	bp, err := planBlock(cfg, []string{"dxb"}, nil, cmSet("185.25.183.163"))
	if err != nil {
		t.Fatal(err)
	}
	if len(bp.Skipped) != 1 || !strings.Contains(bp.Skipped[0], "185.25.183.163") {
		t.Errorf("CM overlap not skipped: %v", bp.Skipped)
	}
	if strings.Join(bp.Rules[0].Remote, ",") != "185.25.183.179" {
		t.Errorf("remote = %v", bp.Rules[0].Remote)
	}
	if _, err := planBlock(cfg, []string{"dxb"}, nil, cmSet("185.25.183.163", "185.25.183.179")); err == nil {
		t.Error("a POP whose relays are all CMs must be refused")
	}
	if _, err := planBlock(cfg, []string{"dxb"}, nil, nil); err == nil {
		t.Error("empty CM safety list must be refused")
	}
}

func TestPlanBlockMinimumRemainingPOPs(t *testing.T) {
	cfg := fixtureCfg(t)
	var world []string
	for _, k := range cfg.RelayCodes() {
		if !cfg.Pops[k].ChinaOnly() {
			world = append(world, k)
		}
	}
	cm := cmSet("192.0.2.1")
	if _, err := planBlock(cfg, world[:len(world)-1], nil, cm); err == nil || !strings.Contains(err.Error(), "remain") {
		t.Errorf("leaving 1 POP must be refused, got %v", err)
	}
	if _, err := planBlock(cfg, world[:len(world)-2], nil, cm); err != nil {
		t.Errorf("leaving 2 POPs must be allowed: %v", err)
	}
	// Already-blocked POPs count too.
	var existing []existingRule
	for _, k := range world[:len(world)-2] {
		existing = append(existing, existingRule{Name: fwRulePrefix + k})
	}
	if _, err := planBlock(cfg, []string{world[len(world)-1]}, existing, cm); err == nil {
		t.Error("existing rules must count toward the minimum")
	}
}

func TestPlanBlockErrorsAndNoOp(t *testing.T) {
	cfg := fixtureCfg(t)
	cm := cmSet("192.0.2.1")
	if _, err := planBlock(cfg, []string{"nope"}, nil, cm); !errors.Is(err, cli.ErrUsage) {
		t.Errorf("unknown POP: %v", err)
	}
	if _, err := planBlock(cfg, []string{"fsn"}, nil, cm); err == nil || !strings.Contains(err.Error(), "no relays") {
		t.Errorf("relay-less POP: %v", err)
	}
	existing := []existingRule{{Name: "CS2OPT-Block-dxb", Remote: []string{"185.25.183.179", "185.25.183.163"}}}
	bp, err := planBlock(cfg, []string{"dxb"}, existing, cm)
	if err != nil || len(bp.Rules) != 0 {
		t.Errorf("up-to-date rule must be a no-op: %+v %v", bp.Rules, err)
	}
	existing[0].Remote = []string{"185.25.183.1"}
	bp, _ = planBlock(cfg, []string{"dxb"}, existing, cm)
	if len(bp.Rules) != 1 || !bp.Befores[0].Exists {
		t.Errorf("stale rule must be replaced with journaled before: %+v", bp)
	}
}

func TestFWRuleValidation(t *testing.T) {
	bad := []FWRule{
		{Name: "Steam-Block-fra", Exists: true, Remote: []string{"1.2.3.4"}},
		{Name: "CS2OPT-Block-fra; rm", Exists: true, Remote: []string{"1.2.3.4"}},
		{Name: "CS2OPT-Block-fra", Exists: true, Remote: []string{"155.133.248.0/24"}},
		{Name: "CS2OPT-Block-fra", Exists: true, Remote: []string{"10.0.0.1"}},
		{Name: "CS2OPT-Block-fra", Exists: true},
	}
	for _, r := range bad {
		if r.validate() == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	ok := FWRule{Name: "CS2OPT-Block-fra", Exists: true, Remote: []string{"155.133.226.68"}}
	s, err := fwScript(ok)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-Direction Outbound", "-Action Block", "-Protocol UDP", "-Group 'CS2 Optimizer'", "'155.133.226.68'", "Remove-NetFirewallRule"} {
		if !strings.Contains(s, want) {
			t.Errorf("script missing %q: %s", want, s)
		}
	}
	h := fwHandler{}
	e := &journal.Entry{Before: []byte(`{"name":"Other-Rule","exists":false}`), After: []byte(`{"name":"Other-Rule","exists":false}`)}
	if h.Validate(e) == nil {
		t.Error("handler must reject rules without the CS2OPT-Block- prefix")
	}
}

func blockerEnv(t *testing.T) {
	cm := `{"response":{"serverlist":[{"endpoint":"155.133.248.38:27017","type":"netfilter","dc":"ams1"}]}}`
	cmws := `{"response":{"serverlist":[{"endpoint":"cmp1-ams1.steamserver.net:443","type":"websockets","dc":"ams1"}]}}`
	withSys(t, func(e *sysEnv) {
		e.HTTP = &fakeHTTP{bodies: map[string]string{
			sdrConfigURL:        string(fixture(t)),
			cmListNetfilterURL:  cm,
			cmListWebsocketsURL: cmws,
		}}
		e.LookupIP = func(_ context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("155.133.248.42")}, nil
		}
	})
}

func TestBlockerBlockPreviewApplyRollback(t *testing.T) {
	blockerEnv(t)
	// Preview: nothing is created.
	tc := testCtx(t, false)
	tc.Runner.Responses["ps:Get-NetFirewallRule -Name"] = core.FakeResponse{Out: ""}
	tc.Runner.Responses["ps:Get-NetFirewallProfile"] = core.FakeResponse{Out: `[{"Name":"Domain","Enabled":true}]`}
	if err := runBlockerBlock(tc.Ctx, []string{"--pop", "ams"}); err != nil {
		t.Fatal(err)
	}
	if len(callsContaining(tc, "New-NetFirewallRule")) != 0 {
		t.Fatal("preview must not create rules")
	}
	// Not elevated + --apply => ErrNeedAdmin.
	tc2 := testCtx(t, true)
	tc2.Elevated = false
	tc2.Runner.Responses["ps:Get-NetFirewallRule -Name"] = core.FakeResponse{Out: ""}
	tc2.Runner.Responses["ps:Get-NetFirewallProfile"] = core.FakeResponse{Out: `[]`}
	if err := runBlockerBlock(tc2.Ctx, []string{"--pop", "ams"}); !errors.Is(err, cli.ErrNeedAdmin) {
		t.Fatalf("want ErrNeedAdmin, got %v", err)
	}
	// Apply.
	tc3 := testCtx(t, true)
	tc3.Runner.Responses["ps:Get-NetFirewallRule -Name 'CS2OPT-Block-*'"] = core.FakeResponse{Out: ""}
	tc3.Runner.Responses["ps:Get-NetFirewallProfile"] = core.FakeResponse{Out: `[]`}
	tc3.Runner.Responses["ps:New-NetFirewallRule"] = core.FakeResponse{}
	if err := runBlockerBlock(tc3.Ctx, []string{"--pop", "ams"}); err != nil {
		t.Fatal(err)
	}
	created := callsContaining(tc3, "New-NetFirewallRule")
	if len(created) != 1 || strings.Contains(created[0], "155.133.248.38") || !strings.Contains(created[0], "155.133.248.41") {
		t.Fatalf("created = %v", created)
	}
	ss := lastSession(t, tc3)
	tc3.Runner.Responses["ps:Remove-NetFirewallRule"] = core.FakeResponse{}
	n := len(tc3.Runner.Calls)
	for _, r := range ss.Rollback(tc3) {
		if !r.OK {
			t.Fatalf("rollback: %+v", r)
		}
	}
	undo := tc3.Runner.Calls[n:]
	if len(undo) != 1 || !strings.Contains(undo[0], "Remove-NetFirewallRule") || strings.Contains(undo[0], "New-NetFirewallRule") {
		t.Errorf("rollback must only remove the rule: %v", undo)
	}
}

func TestBlockerRefusesWithoutCMList(t *testing.T) {
	withSys(t, func(e *sysEnv) {
		e.HTTP = &fakeHTTP{bodies: map[string]string{sdrConfigURL: string(fixture(t))}}
	})
	tc := testCtx(t, true)
	if err := runBlockerBlock(tc.Ctx, []string{"--pop", "ams"}); err == nil || !strings.Contains(err.Error(), "CM") {
		t.Fatalf("expected CM safety refusal, got %v", err)
	}
}

func TestPlanUnblock(t *testing.T) {
	ex := []existingRule{{Name: "CS2OPT-Block-ams", Remote: []string{"155.133.248.36"}}, {Name: "CS2OPT-Block-fra", Remote: []string{"155.133.226.68"}}}
	p, b := planUnblock(ex, map[string]bool{"fra": true}, false)
	if len(b) != 1 || b[0].Name != "CS2OPT-Block-fra" || !b[0].Exists || len(p.Changes) != 1 {
		t.Errorf("unblock fra: %+v", b)
	}
	_, b = planUnblock(ex, nil, true)
	if len(b) != 2 {
		t.Errorf("unblock all: %+v", b)
	}
}
