//go:build integration

package system

import (
	"os"
	"testing"
)

// Opens the visible test window for 3 s (no system change). Move the mouse
// over it to get numbers; without input it times out and returns empty.
func TestMouseWindowSmoke(t *testing.T) {
	if os.Getenv("CS2OPT_MOUSETEST") == "" {
		t.Skip("set CS2OPT_MOUSETEST=1 to open the test window (blocks up to ~30 s)")
	}
	rc, err := recordRawInput(3, func(s string) { t.Log(s) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fg seconds=%d devices=%d rates=%+v", len(rc.Foreground), len(rc.Devices), AnalyzeMouse(rc))
}
