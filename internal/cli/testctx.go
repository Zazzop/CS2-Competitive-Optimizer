package cli

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

// TestCtx is a fully isolated context for unit tests: fake runner, fake
// registry, in-memory output, temp directories. Nothing touches the system.
type TestCtx struct {
	*Ctx
	Stdout *bytes.Buffer
	Stderr *bytes.Buffer
	Runner *core.FakeRunner
	FReg   *core.FakeRegistry
}

// NewTestCtx builds a test context rooted at dir (use t.TempDir()).
// input is fed to confirmation prompts; interactive controls whether the
// UI behaves as if attached to a console.
func NewTestCtx(dir, input string, interactive bool) *TestCtx {
	// Test state dirs are user-owned temp dirs, never Administrators-owned:
	// trust them so the journal is not quarantined between opens. The real
	// owner check is covered by the journal package's own tests.
	journal.OwnerTrusted = func(string) (bool, error) { return true, nil }
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	ui := &core.UI{Out: out, Err: errb, In: bufio.NewReader(strings.NewReader(input)),
		NoColor: true, Interactive: interactive}
	fr := &core.FakeRunner{Responses: map[string]core.FakeResponse{}}
	reg := core.NewFakeRegistry()
	c := &Ctx{
		Context: context.Background(), UI: ui, Run: fr, Reg: reg,
		Paths: core.Paths{Data: filepath.Join(dir, "data"), State: filepath.Join(dir, "state")},
		Cfg:   core.DefaultConfig(),
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Argv:  []string{"test"},
	}
	return &TestCtx{Ctx: c, Stdout: out, Stderr: errb, Runner: fr, FReg: reg}
}

// SetJSON toggles JSON mode on both options and UI.
func (t *TestCtx) SetJSON(on bool) {
	t.Opts.JSON = on
	t.UI.JSON = on
}
