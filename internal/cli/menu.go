package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Zazzop/cs2opt/internal/core"
)

// MenuItem is one entry of the interactive main menu. It lists commands
// whose path starts with one of Prefixes.
type MenuItem struct {
	Title    string
	Prefixes []string
}

func (a *App) menuCommands(m MenuItem) []*Command {
	var out []*Command
	for _, c := range a.Commands() {
		if c.Hidden {
			continue
		}
		for _, p := range m.Prefixes {
			if c.Path == p || strings.HasPrefix(c.Path, p+" ") {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// RunMenu is the interactive terminal UI. It only dispatches to the same
// commands available on the command line, so behaviour is identical.
func (a *App) RunMenu(c *Ctx) int {
	if !c.UI.Interactive {
		a.PrintHelp(c.UI.Out, nil)
		return ExitOK
	}
	u := c.UI
	for {
		fmt.Fprintln(u.Out)
		fmt.Fprintln(u.Out, u.Bold(u.Cyan("CS2 COMPETITIVE OPTIMIZER")))
		fmt.Fprintf(u.Out, "%s %s\n", u.Dim("Version:"), core.Version)
		if a.Banner != nil {
			for _, kv := range a.Banner(c) {
				fmt.Fprintf(u.Out, "%s %s\n", u.Dim(kv[0]+":"), kv[1])
			}
		}
		adm := u.Yellow("no (read-only analysis; changes need an elevated terminal)")
		if c.Elevated {
			adm = u.Green("yes")
		}
		fmt.Fprintf(u.Out, "%s %s\n\n", u.Dim("Administrator:"), adm)
		for i, m := range a.Menu {
			fmt.Fprintf(u.Out, "  [%d] %s\n", i+1, m.Title)
		}
		fmt.Fprintln(u.Out, "  [0] Exit")
		choice := u.Ask("\nSelect: ")
		n, err := strconv.Atoi(choice)
		if err != nil || n < 0 || n > len(a.Menu) {
			u.Warn("invalid choice %q", choice)
			continue
		}
		if n == 0 {
			return ExitOK
		}
		a.subMenu(c, a.Menu[n-1])
	}
}

func (a *App) subMenu(c *Ctx, m MenuItem) {
	u := c.UI
	cmds := a.menuCommands(m)
	for {
		u.Header(m.Title)
		for i, cmd := range cmds {
			mark := ""
			if cmd.Mutates {
				mark = u.Yellow(" *")
			}
			fmt.Fprintf(u.Out, "  [%2d] %-30s %s%s\n", i+1, cmd.Path, u.Dim(cmd.Summary), mark)
		}
		fmt.Fprintf(u.Out, "  [ 0] Back\n  %s\n", u.Dim("* = changes the system: runs as a preview first, then asks before applying"))
		choice := u.Ask("\nSelect: ")
		n, err := strconv.Atoi(choice)
		if err != nil || n < 0 || n > len(cmds) {
			u.Warn("invalid choice %q", choice)
			continue
		}
		if n == 0 {
			return
		}
		cmd := cmds[n-1]
		extra := u.Ask(fmt.Sprintf("Arguments for '%s' (Enter for none, --help for options): ", cmd.Path))
		args := strings.Fields(extra)
		opts, rest, err := ParseGlobal(args)
		if err != nil {
			u.Fail("%v", err)
			continue
		}
		saved := c.Opts
		c.Opts.Out, c.Opts.JSON = opts.Out, false
		c.Opts.Yes = opts.Yes
		c.Opts.Apply = opts.Apply
		code := a.runCommand(c, cmd, rest)
		// Menu flow for mutating commands: preview first, then offer to apply.
		if code == ExitOK && cmd.Mutates && !c.Opts.Apply && c.Elevated &&
			u.Confirm("Apply the previewed changes now?", false) {
			c.Opts.Apply, c.Opts.Yes = true, true // the user just confirmed
			a.runCommand(c, cmd, rest)
		}
		c.Opts = saved
		c.session = nil
		u.Ask(u.Dim("\nPress Enter to continue..."))
	}
}
