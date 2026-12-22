package netx

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Zazzop/cs2opt/internal/core"
)

type fakePart struct {
	JSON string `json:"json,omitempty"`
	Err  string `json:"err,omitempty"`
}

func TestNetworkCheckStartsPowerShellOnce(t *testing.T) {
	withSys(t, nil)
	rt, err := defaultRoute()
	if err != nil || rt.IfIndex != 4 {
		t.Fatalf("fixture route = %+v %v", rt, err)
	}
	b, _ := json.Marshal(map[string]fakePart{
		"adapters": {JSON: adaptersJSON},
		"dns":      {JSON: `{"InterfaceIndex":4,"Family":2,"Servers":"192.168.1.1"}`}, // one object, not a list
		"props":    {Err: "access denied\r\n"},
		"power":    {JSON: `{"InstanceName":"x","Enable":true}`},
		"rules":    {JSON: `{"Name":"CS2OPT-Block-ams","Enabled":"True","Action":"Block","Remote":"1.2.3.4,1.2.3.5"}`},
		"profiles": {JSON: `[{"Name":"Domain","Enabled":true},{"Name":"Public","Enabled":false}]`},
	})
	tc := testCtx(t, false)
	tc.Runner.Responses["ps:$o['adapters']"] = core.FakeResponse{Out: string(b)}
	an := collect(tc.Ctx, false)
	if n := len(callsContaining(tc, "ps:")); n != 1 {
		t.Errorf("%d PowerShell starts, want 1", n)
	}
	if an.Adapter == nil || an.Adapter.Name != "Ethernet" || len(an.Others) != 1 {
		t.Fatalf("adapter = %+v, others %+v", an.Adapter, an.Others)
	}
	if strings.Join(an.DNSEffective, ",") != "192.168.1.1" || an.PowerOff == nil || !*an.PowerOff {
		t.Errorf("dns %v, power %v", an.DNSEffective, an.PowerOff)
	}
	if len(an.BlockRules) != 1 || len(an.BlockRules[0].Remote) != 2 || strings.Join(an.FirewallOff, ",") != "Public" {
		t.Errorf("rules %+v, off %v", an.BlockRules, an.FirewallOff)
	}
	if len(an.Errors) != 1 || an.Errors[0] != "nic properties: access denied" {
		t.Errorf("one failed part must be one error, got %q", an.Errors)
	}
}

func TestNetworkCheckPowerShellFails(t *testing.T) {
	withSys(t, nil)
	tc := testCtx(t, false)
	tc.Runner.Responses["ps:$o['adapters']"] = core.FakeResponse{Err: errors.New("boom")}
	an := collect(tc.Ctx, false)
	if len(an.Errors) != 1 || an.Adapter != nil {
		t.Errorf("errors %q adapter %+v", an.Errors, an.Adapter)
	}
}

func TestSnapshotScript(t *testing.T) {
	s := snapshotScript(7)
	for _, want := range []string{"-InterfaceIndex 7", psAdapters, psListRules, psProfiles} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	for _, pair := range []string{"()", "{}"} {
		if strings.Count(s, pair[:1]) != strings.Count(s, pair[1:]) {
			t.Errorf("unbalanced %s", pair)
		}
	}
	if strings.Contains(snapshotScript(0), "-InterfaceIndex") {
		t.Error("no route: nothing about an adapter may be asked")
	}
	// Windows limits a command line to 32767 characters.
	if n := len(core.EncodePS(s)); n > 20000 {
		t.Errorf("encoded script is %d characters", n)
	}
}
