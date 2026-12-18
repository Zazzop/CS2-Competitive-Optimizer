//go:build integration

package winsvc

import (
	"testing"
	"time"
)

// Read-only: lists services on the real machine.
func TestListReal(t *testing.T) {
	s := time.Now()
	ss, err := Default.List()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d services in %v", len(ss), time.Since(s))
	for _, n := range []string{"RasMan", "SstpSvc", "WSearch", "DiagTrack", "Audiosrv"} {
		v, ok := Find(ss, n)
		t.Logf("%s ok=%v start=%s state=%s trig=%v deps=%v dependents=%v", n, ok, v.Start, v.State, v.Trigger, v.Dependencies, v.Dependents)
	}
	for _, v := range ss {
		if v.PerUserInstance {
			t.Logf("instance %s template %s start %s", v.Name, v.Template, v.Start)
			break
		}
	}
}
