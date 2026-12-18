package winsvc

import "testing"

func TestClassifyAndDependents(t *testing.T) {
	f := &Fake{Services: []Service{
		{Name: "RasMan", Type: 0x20, Dependencies: []string{"SstpSvc", "+NetworkProvider"}},
		{Name: "SstpSvc", Type: 0x20},
		{Name: "CDPUserSvc", Type: 0x60},
		{Name: "CDPUserSvc_1ad548", Type: 0xE0},
	}}
	ss, _ := f.List()
	s, _ := Find(ss, "sstpsvc")
	if len(s.Dependents) != 1 || s.Dependents[0] != "RasMan" {
		t.Fatalf("dependents = %v", s.Dependents)
	}
	tpl, _ := Find(ss, "CDPUserSvc")
	inst, _ := Find(ss, "CDPUserSvc_1ad548")
	if !tpl.PerUserTemplate || tpl.PerUserInstance || !inst.PerUserInstance || inst.Template != "CDPUserSvc" {
		t.Fatalf("classify: %+v %+v", tpl, inst)
	}
	if err := f.SetStart("SstpSvc", "boot"); err == nil {
		t.Fatal("boot start must be rejected")
	}
	if err := f.SetStart("SstpSvc", StartDisabled); err != nil || f.Services[1].Start != StartDisabled {
		t.Fatal("SetStart failed")
	}
}
