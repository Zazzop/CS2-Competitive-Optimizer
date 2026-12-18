//go:build integration

package display

import "testing"

// Read-only: go test -tags integration ./internal/display/
func TestIntegrationDisplays(t *testing.T) {
	ds, err := winAPI{}.Displays()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		a := Analyze(d)
		t.Logf("%s primary=%v monitor=%q id=%s current=%s dpi=%d modes=%d rates=%v maxAny=%d native=%s",
			d.Device, d.Primary, d.MonitorName, d.MonitorID, d.Current, d.DPI, len(d.Modes), a.RatesAtCurrent, a.MaxAnyHz, a.Native)
		if s, err := (winAPI{}).DDCProbe(d); err == nil {
			t.Logf("ddc: %s", s)
		} else {
			t.Logf("ddc error: %v", err)
		}
	}
}
