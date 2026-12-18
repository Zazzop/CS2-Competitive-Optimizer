//go:build integration

package win

import "testing"

func TestRenderReal(t *testing.T) {
	c := realCtx(t)
	for name, f := range map[string]func() error{
		"tweaks":          func() error { return runTweaksList(c, nil) },
		"analyze":         func() error { return runAnalyze(c, nil) },
		"devices":         func() error { return runDevices(c, nil) },
		"update":          func() error { return runUpdate(c, nil) },
		"cleanup":         func() error { return runCleanup(c, nil) },
		"debloat":         func() error { return runDebloat(c, nil) },
		"placebo-preview": func() error { return runTweaksDefaults(c, []string{"--placebo"}) },
		"apply-preview":   func() error { return runTweaksApply(c, []string{"--profile", "safe"}) },
	} {
		if err := f(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
