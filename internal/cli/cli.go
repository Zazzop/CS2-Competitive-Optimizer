// Package cli is the command framework: global flags, routing, help,
// the preview/apply/confirm safety gate and the interactive menu.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

// Options are the global flags accepted by every command.
type Options struct {
	JSON    bool   // machine-readable output on stdout
	Yes     bool   // answer "yes" to confirmations
	Apply   bool   // actually perform changes (default: preview only)
	NoColor bool   // disable ANSI colours
	Verbose bool   // debug logging
	Quiet   bool   // suppress human output
	Out     string // export result to this file (.json or .csv)
}

// Ctx is passed to every command.
type Ctx struct {
	context.Context
	UI    *core.UI
	Run   core.Runner
	Reg   core.Registry
	Paths core.Paths
	Cfg   core.Config
	Log   *slog.Logger
	Opts  Options
	// Elevated reports admin rights (overridable in tests).
	Elevated bool
	// ForeignUserSID is set when the elevated account differs from the
	// desktop user (HKCU is redirected to this SID).
	ForeignUserSID string
	// Argv is the original command line (for elevation relaunch and journal).
	Argv []string

	store   *journal.Store
	session *journal.Session
	// approved is the plan Gate let through for the running command.
	approved *Plan
}

// Command is one CLI leaf command.
type Command struct {
	Path    string // space separated, e.g. "network dns test"
	Summary string
	Usage   string // optional extra help text
	// Mutates marks commands that can change the system (they are
	// preview-only unless --apply is given, and need admin to apply).
	Mutates bool
	Run     func(c *Ctx, args []string) error
	Hidden  bool
}

// Errors with well-defined exit codes.
var (
	ErrUsage     = errors.New("usage error")
	ErrNeedAdmin = errors.New("administrator rights required")
	ErrCancelled = errors.New("cancelled by user")
)

// Exit codes.
const (
	ExitOK        = 0
	ExitError     = 1
	ExitUsage     = 2
	ExitNeedAdmin = 3
	ExitCancelled = 4
)

// App holds the command table.
type App struct {
	cmds   map[string]*Command
	groups map[string]string // group -> description
	Menu   []MenuItem
	Banner func(c *Ctx) [][2]string
}

// NewApp creates an empty application.
func NewApp() *App {
	return &App{cmds: map[string]*Command{}, groups: map[string]string{}}
}

// Group documents a top-level command group.
func (a *App) Group(name, desc string) { a.groups[name] = desc }

// Add registers commands. Duplicate paths panic (programming error).
func (a *App) Add(cmds ...*Command) {
	for _, c := range cmds {
		key := normPath(c.Path)
		if _, dup := a.cmds[key]; dup {
			panic("duplicate command " + key)
		}
		a.cmds[key] = c
	}
}

// Commands returns all commands sorted by path.
func (a *App) Commands() []*Command {
	var out []*Command
	for _, c := range a.cmds {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Lookup finds a command by exact path.
func (a *App) Lookup(path string) (*Command, bool) {
	c, ok := a.cmds[normPath(path)]
	return c, ok
}

func normPath(p string) string { return strings.Join(strings.Fields(strings.ToLower(p)), " ") }

// ParseGlobal extracts global flags from anywhere in argv.
func ParseGlobal(argv []string) (Options, []string, error) {
	var o Options
	var rest []string
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--json":
			o.JSON = true
		case a == "--yes" || a == "-y":
			o.Yes = true
		case a == "--apply":
			o.Apply = true
		case a == "--no-color":
			o.NoColor = true
		case a == "--verbose" || a == "-v":
			o.Verbose = true
		case a == "--quiet" || a == "-q":
			o.Quiet = true
		case a == "--out" || a == "-o":
			if i+1 >= len(argv) {
				return o, nil, fmt.Errorf("%w: %s needs a file path", ErrUsage, a)
			}
			i++
			o.Out = argv[i]
		case strings.HasPrefix(a, "--out="):
			o.Out = strings.TrimPrefix(a, "--out=")
		case a == "--":
			rest = append(rest, argv[i+1:]...)
			i = len(argv)
		default:
			rest = append(rest, a)
		}
	}
	if o.Out != "" {
		ext := strings.ToLower(filepath.Ext(o.Out))
		if ext != ".json" && ext != ".csv" {
			return o, nil, fmt.Errorf("%w: --out must end in .json or .csv", ErrUsage)
		}
	}
	return o, rest, nil
}

// Resolve finds the longest command path matching the leading words of args.
func (a *App) Resolve(args []string) (*Command, []string) {
	var words []string
	for _, w := range args {
		if strings.HasPrefix(w, "-") {
			break
		}
		words = append(words, strings.ToLower(w))
	}
	for n := len(words); n > 0; n-- {
		if c, ok := a.cmds[strings.Join(words[:n], " ")]; ok {
			return c, args[n:]
		}
	}
	return nil, args
}

// Execute runs argv (without the program name) and returns an exit code.
func (a *App) Execute(c *Ctx, args []string) int {
	if len(args) == 0 {
		return a.RunMenu(c)
	}
	if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		a.PrintHelp(c.UI.Out, args[1:])
		return ExitOK
	}
	cmd, rest := a.Resolve(args)
	if cmd == nil {
		// A bare group name prints the group's help.
		if _, ok := a.groups[strings.ToLower(args[0])]; ok {
			a.PrintHelp(c.UI.Out, args[:1])
			return ExitOK
		}
		c.UI.Fail("unknown command %q — run 'cs2opt help'", strings.Join(args, " "))
		return ExitUsage
	}
	return a.runCommand(c, cmd, rest)
}

func (a *App) runCommand(c *Ctx, cmd *Command, rest []string) (code int) {
	c.Log.Info("command", "path", cmd.Path, "args", rest, "apply", c.Opts.Apply, "elevated", c.Elevated)
	defer func() {
		if r := recover(); r != nil {
			c.Log.Error("panic", "path", cmd.Path, "panic", fmt.Sprint(r))
			c.UI.Fail("internal error in %s: %v (see log in %s)", cmd.Path, r, filepath.Join(c.Paths.Data, "logs"))
			code = ExitError
		}
	}()
	err := run(c, cmd, rest)
	if c.session != nil && c.session.Changed() {
		c.UI.Info("changes recorded in rollback session %s — undo with: cs2opt rollback %s --apply",
			c.session.ID, c.session.ID)
	}
	return ExitCode(c, cmd, err)
}

// run executes one command. With --json --apply a command that has no result
// of its own reports the plan it applied, so stdout is never empty.
func run(c *Ctx, cmd *Command, rest []string) error {
	docs := c.UI.JSONDocs
	c.approved = nil
	err := cmd.Run(c, rest)
	p := c.approved
	c.approved = nil
	if err != nil || p == nil || !c.Opts.JSON || c.UI.JSONDocs != docs {
		return err
	}
	p.Applied = true
	if c.session != nil && c.session.Changed() {
		p.Session = c.session.ID
	}
	return c.UI.EmitJSON(p)
}

// RunPath runs another command by its argv (e.g. {"pro","apply","balanced"})
// with the caller's context and options, returning its error. Used by
// orchestration commands such as `optimize`.
func (a *App) RunPath(c *Ctx, argv []string) error {
	cmd, rest := a.Resolve(argv)
	if cmd == nil {
		return fmt.Errorf("internal: no command for %q", strings.Join(argv, " "))
	}
	c.Log.Info("sub-command", "path", cmd.Path, "args", rest)
	return run(c, cmd, rest)
}

// ExitCode maps an error to an exit code and prints it.
func ExitCode(c *Ctx, cmd *Command, err error) int {
	switch {
	case err == nil:
		return ExitOK
	case errors.Is(err, flag.ErrHelp):
		return ExitOK
	case errors.Is(err, ErrUsage):
		c.UI.Fail("%v", err)
		if cmd != nil {
			c.UI.Info("see: cs2opt %s --help", cmd.Path)
		}
		return ExitUsage
	case errors.Is(err, ErrNeedAdmin):
		c.UI.Fail("%v — open an elevated terminal (Run as administrator) and retry", err)
		return ExitNeedAdmin
	case errors.Is(err, ErrCancelled):
		c.UI.Warn("cancelled — nothing was changed")
		return ExitCancelled
	default:
		c.Log.Error("command failed", "err", err.Error())
		c.UI.Fail("%v", err)
		return ExitError
	}
}

// Flags returns a FlagSet for a command whose help goes to stderr.
func (c *Ctx) Flags(cmd string, usage string) *flag.FlagSet {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(c.UI.Err)
	fs.Usage = func() {
		fmt.Fprintf(c.UI.Err, "Usage: cs2opt %s [flags]\n", cmd)
		if usage != "" {
			fmt.Fprintln(c.UI.Err, usage)
		}
		fmt.Fprintln(c.UI.Err, "\nFlags:")
		fs.PrintDefaults()
		fmt.Fprintln(c.UI.Err, "\nGlobal flags: --json --out FILE(.json|.csv) --apply --yes --no-color --verbose --quiet")
	}
	return fs
}

// Parse parses fs and rejects unexpected positional arguments unless
// allowPositional is true.
//
// Flags and positional arguments may be interleaved ("pro apply x --res 1"):
// the standard flag package stops at the first positional, so parsing is
// repeated on the remainder and positionals are collected, then re-parsed
// so fs.Args()/fs.Arg(i) return them.
func Parse(fs *flag.FlagSet, args []string, allowPositional bool) error {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return err
			}
			return fmt.Errorf("%w: %v", ErrUsage, err)
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		if rest[0] == "--" {
			pos = append(pos, rest[1:]...)
			break
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
	if !allowPositional && len(pos) > 0 {
		return fmt.Errorf("%w: unexpected argument %q", ErrUsage, pos[0])
	}
	// Re-parse just the positionals (after "--") so fs.Args() exposes them.
	return fs.Parse(append([]string{"--"}, pos...))
}

// CSVer lets a result describe itself as CSV for --out file.csv.
type CSVer interface {
	CSV() (header []string, rows [][]string)
}

// Emit outputs a command result: JSON on stdout with --json, otherwise the
// human renderer. With --out the result is also exported to a file.
func (c *Ctx) Emit(v any, human func()) error {
	if c.Opts.JSON {
		if err := c.UI.EmitJSON(v); err != nil {
			return err
		}
	} else if human != nil {
		human()
	}
	if c.Opts.Out != "" {
		return c.Export(c.Opts.Out, v)
	}
	return nil
}

// Export writes v to path as JSON or CSV (by extension).
func (c *Ctx) Export(path string, v any) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".csv":
		cv, ok := v.(CSVer)
		if !ok {
			return fmt.Errorf("%w: this command's result has no CSV form; use .json", ErrUsage)
		}
		h, rows := cv.CSV()
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := core.WriteCSV(f, h, rows); err != nil {
			return err
		}
	default:
		if err := core.WriteJSONFile(path, v); err != nil {
			return err
		}
	}
	c.UI.OK("exported to %s", path)
	return nil
}

// Change is one line of a mutation plan shown before applying.
type Change struct {
	Target string `json:"target"`
	From   string `json:"from"`
	To     string `json:"to"`
	Note   string `json:"note,omitempty"`
}

// Plan is the preview of a mutating command.
type Plan struct {
	Title   string   `json:"title"`
	Changes []Change `json:"changes"`
	Applied bool     `json:"applied"`
	Session string   `json:"rollbackSession,omitempty"`
	Warning string   `json:"warning,omitempty"`
	// PerUserProfile marks plans acting on the user profile beyond HKCU
	// (Appx, %TEMP%, Startup folder). They are refused when the elevated
	// account differs from the desktop user, because only HKCU is redirected.
	PerUserProfile bool `json:"-"`
}

func (p Plan) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, ch := range p.Changes {
		rows = append(rows, []string{ch.Target, ch.From, ch.To, ch.Note})
	}
	return []string{"target", "from", "to", "note"}, rows
}

// Gate is the single safety gate for every mutating command. It shows the
// plan, and returns a journal session only if (1) --apply was given,
// (2) the process is elevated, and (3) the user confirmed (or --yes).
// A nil session with nil error means "preview only, do nothing".
func (c *Ctx) Gate(p Plan) (*journal.Session, error) {
	if !c.Opts.JSON {
		c.UI.Header(p.Title)
		if len(p.Changes) == 0 {
			c.UI.OK("nothing to change — already in the desired state")
		} else {
			rows := make([][]string, 0, len(p.Changes))
			for _, ch := range p.Changes {
				rows = append(rows, []string{ch.Target, c.UI.Dim(ch.From), c.UI.Green(ch.To), ch.Note})
			}
			c.UI.Table([]string{"TARGET", "CURRENT", "NEW", "NOTE"}, rows)
		}
		if p.Warning != "" {
			c.UI.Warn("%s", p.Warning)
		}
	}
	if len(p.Changes) == 0 {
		if c.Opts.JSON {
			_ = c.UI.EmitJSON(p)
		}
		return nil, nil
	}
	if !c.Opts.Apply {
		if c.Opts.JSON {
			_ = c.UI.EmitJSON(p)
		}
		c.UI.Info("preview only — nothing changed. Re-run with --apply to make these %d change(s).", len(p.Changes))
		return nil, nil
	}
	if !c.Elevated {
		return nil, ErrNeedAdmin
	}
	if p.PerUserProfile && c.ForeignUserSID != "" {
		return nil, fmt.Errorf("this change acts on the user profile (apps, %%TEMP%%, Startup folder), but this elevated session runs as a different account than the desktop user %s — run the terminal as administrator from the desktop user's own account", c.ForeignUserSID)
	}
	if !c.UI.Confirm(fmt.Sprintf("Apply %d change(s)? A rollback point is recorded first.", len(p.Changes)), c.Opts.Yes) {
		return nil, ErrCancelled
	}
	c.approved = &p
	return c.Session()
}

// Session returns the journal session for this invocation (admin only).
func (c *Ctx) Session() (*journal.Session, error) {
	if c.session != nil {
		return c.session, nil
	}
	if !c.Elevated {
		return nil, ErrNeedAdmin
	}
	st, err := c.Journal()
	if err != nil {
		return nil, err
	}
	c.session = st.Begin(strings.Join(c.Argv, " "))
	return c.session, nil
}

// Journal opens the rollback store.
func (c *Ctx) Journal() (*journal.Store, error) {
	if c.store != nil {
		return c.store, nil
	}
	st, err := journal.Open(filepath.Join(c.Paths.State, "journal"),
		journal.Env{Run: c.Run, Reg: c.Reg}, c.Elevated)
	if err != nil {
		return nil, err
	}
	if journal.Quarantined != "" {
		c.UI.Warn("the state folder was not owned by Administrators and may have been tampered with; it was moved aside to %s and a clean, locked one was created", journal.Quarantined)
		journal.Quarantined = ""
	}
	c.store = st
	return st, nil
}

// RequireAdmin fails fast for commands that need elevation even to read.
func (c *Ctx) RequireAdmin(what string) error {
	if c.Elevated {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrNeedAdmin, what)
}

// PrintHelp prints global help or help for a group.
func (a *App) PrintHelp(w io.Writer, topic []string) {
	if len(topic) > 0 {
		if cmd, _ := a.Resolve(topic); cmd != nil && normPath(cmd.Path) == normPath(strings.Join(topic, " ")) {
			fmt.Fprintf(w, "cs2opt %s — %s\n", cmd.Path, cmd.Summary)
			if cmd.Usage != "" {
				fmt.Fprintln(w, "\n"+cmd.Usage)
			}
			fmt.Fprintf(w, "\nRun 'cs2opt %s --help' for its flags.\n", cmd.Path)
			// A command can also be a group (e.g. "benchmark"): list its subcommands.
			first := true
			for _, sub := range a.Commands() {
				if sub.Hidden || !strings.HasPrefix(sub.Path, cmd.Path+" ") {
					continue
				}
				if first {
					fmt.Fprintln(w, "\nSubcommands:")
					first = false
				}
				fmt.Fprintf(w, "  %-34s %s\n", sub.Path, sub.Summary)
			}
			return
		}
		g := strings.ToLower(topic[0])
		fmt.Fprintf(w, "cs2opt %s — %s\n\n", g, a.groups[g])
		for _, c := range a.Commands() {
			if c.Hidden || (c.Path != g && !strings.HasPrefix(c.Path, g+" ")) {
				continue
			}
			mark := ""
			if c.Mutates {
				mark = " [changes system: preview unless --apply]"
			}
			fmt.Fprintf(w, "  %-34s %s%s\n", c.Path, c.Summary, mark)
		}
		return
	}
	fmt.Fprintf(w, "CS2 Competitive Optimizer %s — measure first, change safely, roll back anything.\n\n", core.Version)
	fmt.Fprintln(w, "Usage: cs2opt <command> [subcommand] [flags]    (no arguments = interactive menu)")
	fmt.Fprintln(w, "\nCommand groups:")
	var gs []string
	for g := range a.groups {
		gs = append(gs, g)
	}
	sort.Strings(gs)
	for _, g := range gs {
		fmt.Fprintf(w, "  %-14s %s\n", g, a.groups[g])
	}
	fmt.Fprintln(w, `
Global flags:
  --json            machine-readable JSON on stdout (status goes to stderr)
  --out FILE        export the result to FILE (.json or .csv)
  --apply           perform changes (without it, every change command is a preview)
  --yes, -y         skip the confirmation prompt (still requires --apply)
  --no-color        disable colours (also honours NO_COLOR)
  --verbose, -v     debug logging      --quiet, -q   minimal output

Exit codes: 0 ok, 1 error, 2 usage, 3 needs administrator, 4 cancelled.
Run 'cs2opt help <group>' for the commands of a group.`)
}
