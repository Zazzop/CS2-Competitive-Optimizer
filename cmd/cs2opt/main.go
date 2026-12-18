// Command cs2opt is the CS2 Competitive Optimizer CLI.
package main

import (
	"context"
	"os"
	"os/signal"
	"time"

	"github.com/Zazzop/cs2opt/internal/app"
	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

func main() {
	os.Exit(run())
}

func run() int {
	vtOK := core.InitConsole()
	opts, rest, err := cli.ParseGlobal(os.Args[1:])
	ui := core.NewUI(opts.NoColor || !vtOK, opts.JSON)
	ui.Quiet = opts.Quiet
	if err != nil {
		ui.Fail("%v", err)
		return cli.ExitUsage
	}
	paths := core.DefaultPaths()
	log, closeLog := core.OpenLog(paths, opts.Verbose)
	defer closeLog()
	cfg, cfgPath, cfgErr := core.LoadConfig(paths)
	if cfgErr != nil {
		ui.Warn("config %s unreadable (%v) — using defaults", cfgPath, cfgErr)
	}

	// Ctrl+C cancels the context; commands stop gracefully and the journal
	// guarantees no unrecorded partial change.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	elevated := core.IsElevated()
	reg := core.WinRegistry{}
	foreign := ""
	if elevated {
		if sid, differs := core.InteractiveUserSID(); differs {
			// Elevated with another account's credentials: per-user settings
			// must still go to the person sitting at the desktop.
			reg.UserSID = sid
			foreign = sid
			ui.Warn("running as a different administrator account — per-user (HKCU) settings will be applied to the desktop user %s", sid)
		}
	}
	c := &cli.Ctx{
		Context: ctx, UI: ui,
		Run:   core.ExecRunner{Timeout: 4 * time.Hour}, // DISM RestoreHealth can take ~1 h; this only reaps hung processes
		Reg:   reg,
		Paths: paths, Cfg: cfg, Log: log, Opts: opts,
		Elevated: elevated, Argv: os.Args, ForeignUserSID: foreign,
	}
	return app.Build().Execute(c, rest)
}
