//go:build integration

package system

import "testing"

func TestRenderReal(t *testing.T) {
	c := realCtx(t)
	for name, f := range map[string]func() error{
		"services": func() error { return runServices(c, nil) },
		"usb":      func() error { return runUSB(c, nil) },
		"startup":  func() error { return runStartup(c, []string{"--no-publisher"}) },
		"procs":    func() error { return runProcesses(c, []string{"--top", "5"}) },
		"tasks":    func() error { return runTasks(c, []string{"--recommended"}) },
	} {
		if err := f(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
