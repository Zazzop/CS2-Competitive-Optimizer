//go:build integration

package pnp

import (
	"testing"
	"time"
)

// Read-only: enumerates devices on the real machine.
func TestEnumerateReal(t *testing.T) {
	start := time.Now()
	all, err := Enumerate(true)
	if err != nil {
		t.Fatal(err)
	}
	present := 0
	ghosts := 0
	for _, d := range all {
		if d.Present {
			present++
		} else {
			ghosts++
			t.Logf("ghost: %s | %s | %s | removed %v", d.Class, d.Name, d.InstanceID, d.LastRemoval)
		}
	}
	t.Logf("%d devices (%d present, %d ghost) in %v", len(all), present, ghosts, time.Since(start))
	ix := NewIndex(all)
	for _, d := range all {
		if d.Class == "Mouse" && d.Present {
			chain := ix.Ancestors(d.InstanceID)
			s := d.InstanceID
			for _, a := range chain {
				s += " -> " + a.InstanceID
			}
			t.Log(s)
		}
	}
	if present == 0 {
		t.Fatal("no present devices")
	}
}
