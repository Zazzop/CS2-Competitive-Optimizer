package system

import (
	"context"

	"github.com/Zazzop/cs2opt/internal/core"
)

// psEnv resets PSModulePath to the machine value. When cs2opt is started
// from PowerShell 7, the inherited PSModulePath makes Windows PowerShell 5.1
// load PS7 copies of built-in modules, which fails ("module could not be
// loaded" for Get-AuthenticodeSignature, Appx, ScheduledTasks...).
// Verified on 2026-12-16; reported as a core.PowerShell change request.
const psEnv = "$env:PSModulePath=[Environment]::GetEnvironmentVariable('PSModulePath','Machine');"

func ps(ctx context.Context, r core.Runner, script string) ([]byte, error) {
	return core.PowerShell(ctx, r, psEnv+script)
}

func psJSON(ctx context.Context, r core.Runner, script string, v any) error {
	return core.PowerShellJSON(ctx, r, psEnv+script, v)
}
