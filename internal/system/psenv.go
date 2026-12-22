package system

import (
	"context"

	"github.com/Zazzop/cs2opt/internal/core"
)

// ps runs a script that changes something. It gets the long time limit: a
// change must not be cut off halfway because the PC is slow.
func ps(ctx context.Context, r core.Runner, script string) ([]byte, error) {
	return core.PowerShell(core.WithTimeout(ctx, core.TimeoutChange), r, script)
}

// psJSON runs a read-only query.
func psJSON(ctx context.Context, r core.Runner, script string, v any) error {
	return core.PowerShellJSON(ctx, r, script, v)
}
