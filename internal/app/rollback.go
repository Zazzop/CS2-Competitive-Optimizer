package app

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/journal"
)

type sessionView struct {
	ID      string           `json:"id"`
	Command string           `json:"command"`
	Created string           `json:"created"`
	Pending int              `json:"pendingReverts"`
	Entries []*journal.Entry `json:"entries,omitempty"`
}

func rollbackCommands() []*cli.Command {
	return []*cli.Command{
		{
			Path:    "rollback",
			Summary: "Undo recorded changes: a session id, --last, or --all",
			Usage: "Without --apply this only shows what would be reverted.\n" +
				"  cs2opt rollback                 list sessions\n" +
				"  cs2opt rollback --last --apply  undo the most recent session\n" +
				"  cs2opt rollback <id> --apply    undo one session\n" +
				"  cs2opt rollback --all --apply   undo everything, newest first",
			Mutates: true,
			Run:     runRollback,
		},
		{
			Path:    "rollback list",
			Summary: "List rollback sessions and their entries",
			Run: func(c *cli.Ctx, args []string) error {
				fs := c.Flags("rollback list", "")
				detail := fs.Bool("detail", false, "show every entry")
				if err := cli.Parse(fs, args, false); err != nil {
					return err
				}
				return listSessions(c, *detail)
			},
		},
	}
}

// readSessions loads all sessions, newest first. It names the journal files
// that cannot be read: without this, "nothing to roll back" would hide changes
// that are still in place.
func readSessions(c *cli.Ctx) (*journal.Store, []*journal.Session, error) {
	st, err := c.Journal()
	if err != nil {
		return nil, nil, err
	}
	ss, err := st.Sessions()
	if errors.Is(err, fs.ErrPermission) {
		return nil, nil, cli.ErrNeedAdmin // the folder is for administrators only
	}
	for _, err := range st.Unreadable {
		c.UI.Warn("a rollback file cannot be read, so its changes cannot be undone automatically: %v", err)
	}
	return st, ss, err
}

func listSessions(c *cli.Ctx, detail bool) error {
	_, ss, err := readSessions(c)
	if err != nil {
		return err
	}
	var views []sessionView
	for _, s := range ss {
		v := sessionView{ID: s.ID, Command: s.Command, Created: s.Created.Format("2006-01-02 15:04:05"), Pending: s.Pending()}
		if detail {
			v.Entries = s.Entries
		}
		views = append(views, v)
	}
	return c.Emit(views, func() {
		c.UI.Header("Rollback sessions")
		if len(views) == 0 {
			c.UI.Info("no changes have been recorded yet")
			return
		}
		var rows [][]string
		for _, v := range views {
			rows = append(rows, []string{v.ID, v.Created, strconv.Itoa(v.Pending), v.Command})
			if detail {
				for _, e := range v.Entries {
					rows = append(rows, []string{"", fmt.Sprintf("  #%d %s", e.Seq, e.Kind), string(e.State), e.Target})
				}
			}
		}
		c.UI.Table([]string{"SESSION", "CREATED", "TO REVERT", "COMMAND"}, rows)
	})
}

func runRollback(c *cli.Ctx, args []string) error {
	flags := c.Flags("rollback", "")
	last := flags.Bool("last", false, "revert the most recent session")
	all := flags.Bool("all", false, "revert every session, newest first")
	if err := cli.Parse(flags, args, true); err != nil {
		return err
	}
	if flags.NArg() == 0 && !*all && !*last {
		return listSessions(c, false)
	}
	st, sessions, err := readSessions(c)
	if err != nil {
		return err
	}
	var targets []*journal.Session
	switch {
	case flags.NArg() > 0:
		s, err := st.Load(flags.Arg(0))
		if err != nil {
			return fmt.Errorf("%w: session %q not found", cli.ErrUsage, flags.Arg(0))
		}
		targets = append(targets, s)
	case *all:
		targets = sessions
	default: // --last
		for _, s := range sessions {
			if s.Pending() > 0 {
				targets = append(targets, s)
				break
			}
		}
	}
	plan := cli.Plan{Title: "Rollback"}
	for _, s := range targets {
		for i := len(s.Entries) - 1; i >= 0; i-- {
			e := s.Entries[i]
			if e.State == journal.Reverted || e.State == journal.NotReversible {
				continue
			}
			plan.Changes = append(plan.Changes, cli.Change{
				Target: e.Target, From: string(e.State), To: "restore previous state",
				Note: fmt.Sprintf("%s #%d (%s)", s.ID, e.Seq, e.Kind)})
		}
	}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return err
	}
	var results []journal.RollbackResult
	reverted, permanent, failed := 0, 0, 0
	for _, s := range targets {
		for _, r := range s.Rollback(c) {
			results = append(results, r)
			switch {
			case r.OK:
				reverted++
				c.UI.OK("reverted %s", r.Target)
			case r.NotReversible:
				permanent++
				c.UI.Warn("not reversible: %s: %s", r.Target, r.Error)
			default:
				failed++
				c.UI.Fail("could not revert %s: %s", r.Target, r.Error)
			}
		}
	}
	if c.Opts.JSON {
		_ = c.UI.EmitJSON(results)
	}
	if failed > 0 {
		return fmt.Errorf("%d change(s) could not be reverted; they remain listed for retry", failed)
	}
	if permanent > 0 {
		c.UI.Info("%d entry(ies) cannot be undone (see above) and will not be listed again", permanent)
	}
	c.UI.OK("rollback complete (%d change(s) reverted); some settings need a reboot or a CS2 restart to take effect", reverted)
	return nil
}
