package pnp

import "testing"

func TestIndexAncestorsAndIDs(t *testing.T) {
	ds := []Device{
		{InstanceID: `PCI\VEN_1B21&DEV_2142\4&1`},
		{InstanceID: `USB\ROOT_HUB30\5&2`, Parent: `PCI\VEN_1B21&DEV_2142\4&1`},
		{InstanceID: `USB\VID_046D&PID_C547\7&3`, Parent: `usb\root_hub30\5&2`},
	}
	ix := NewIndex(ds)
	a := ix.Ancestors(`USB\VID_046D&PID_C547\7&3`)
	if len(a) != 2 || a[1].InstanceID != `PCI\VEN_1B21&DEV_2142\4&1` {
		t.Fatalf("ancestors = %+v", a)
	}
	if v := VendorName(PCIVendor(a[1].InstanceID)); v != "ASMedia" {
		t.Fatalf("vendor = %s", v)
	}
	if vid, pid := VIDPID(`\\?\HID#VID_046d&PID_c547&MI_00#8`); vid != "046D" || pid != "C547" {
		t.Fatalf("vid/pid = %s %s", vid, pid)
	}
	if !HasPrefixFold("usb\\vid_1", `USB\VID_`) || HasPrefixFold("US", `USB\`) {
		t.Fatal("HasPrefixFold")
	}
	// A cycle or missing parent must terminate.
	loop := NewIndex([]Device{{InstanceID: "A", Parent: "B"}, {InstanceID: "B", Parent: "A"}})
	if n := len(loop.Ancestors("A")); n != 32 {
		t.Fatalf("cycle guard = %d", n)
	}
}
