package core

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ANSI colour codes. Disabled automatically when NoColor is set.
const (
	cReset  = "\x1b[0m"
	cBold   = "\x1b[1m"
	cDim    = "\x1b[2m"
	cRed    = "\x1b[31m"
	cGreen  = "\x1b[32m"
	cYellow = "\x1b[33m"
	cBlue   = "\x1b[34m"
	cCyan   = "\x1b[36m"
)

// UI writes human-readable output. Status lines go to Err (stderr) so that
// --json output on Out (stdout) stays machine-parseable.
type UI struct {
	Out     io.Writer
	Err     io.Writer
	In      *bufio.Reader
	NoColor bool
	JSON    bool
	Quiet   bool
	// Interactive is true when stdin is a console; confirmations are refused
	// otherwise unless --yes was given.
	Interactive bool
	// JSONDocs counts the documents EmitJSON wrote, so the framework can
	// tell whether a command already produced its --json result.
	JSONDocs int
	mu       sync.Mutex
}

// NewUI builds a UI on the process's standard streams.
func NewUI(noColor, jsonOut bool) *UI {
	return &UI{
		Out: os.Stdout, Err: os.Stderr, In: bufio.NewReader(os.Stdin),
		NoColor: noColor || os.Getenv("NO_COLOR") != "" || !IsTerminal(os.Stdout), JSON: jsonOut,
		Interactive: IsTerminal(os.Stdin),
	}
}

func (u *UI) c(code, s string) string {
	if u.NoColor {
		return s
	}
	return code + s + cReset
}

func (u *UI) Bold(s string) string   { return u.c(cBold, s) }
func (u *UI) Dim(s string) string    { return u.c(cDim, s) }
func (u *UI) Red(s string) string    { return u.c(cRed, s) }
func (u *UI) Green(s string) string  { return u.c(cGreen, s) }
func (u *UI) Yellow(s string) string { return u.c(cYellow, s) }
func (u *UI) Cyan(s string) string   { return u.c(cCyan, s) }
func (u *UI) Blue(s string) string   { return u.c(cBlue, s) }

// human returns the writer for human text: stdout normally, stderr in JSON mode.
func (u *UI) human() io.Writer {
	if u.JSON {
		return u.Err
	}
	return u.Out
}

// Printf prints human text (suppressed in --json mode to keep stdout clean).
func (u *UI) Printf(format string, a ...any) {
	if u.JSON || u.Quiet {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	fmt.Fprintf(u.Out, format, a...)
}

// Println prints a line of human text.
func (u *UI) Println(a ...any) {
	if u.JSON || u.Quiet {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	fmt.Fprintln(u.Out, a...)
}

// Header prints a section title.
func (u *UI) Header(title string) {
	u.Printf("\n%s\n%s\n", u.Bold(u.Cyan(title)), u.Dim(strings.Repeat("─", utf8.RuneCountInString(title))))
}

// Status messages always go to stderr so they never corrupt JSON on stdout.
func (u *UI) status(tag, msg string) {
	if u.Quiet {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	fmt.Fprintf(u.Err, "%s %s\n", tag, msg)
}

func (u *UI) Info(format string, a ...any) { u.status(u.Blue("[i]"), fmt.Sprintf(format, a...)) }
func (u *UI) OK(format string, a ...any)   { u.status(u.Green("[✓]"), fmt.Sprintf(format, a...)) }
func (u *UI) Warn(format string, a ...any) { u.status(u.Yellow("[!]"), fmt.Sprintf(format, a...)) }
func (u *UI) Fail(format string, a ...any) { u.status(u.Red("[✗]"), fmt.Sprintf(format, a...)) }

// KV prints aligned key/value pairs.
func (u *UI) KV(pairs [][2]string) {
	w := 0
	for _, p := range pairs {
		w = max(w, utf8.RuneCountInString(p[0]))
	}
	for _, p := range pairs {
		u.Printf("  %s%s  %s\n", u.Dim(p[0]), strings.Repeat(" ", w-utf8.RuneCountInString(p[0])), p[1])
	}
}

// Table renders rows with a header. Cells may contain ANSI codes.
func (u *UI) Table(header []string, rows [][]string) {
	if u.JSON || u.Quiet {
		return
	}
	widths := make([]int, len(header))
	for i, h := range header {
		widths[i] = visibleLen(h)
	}
	for _, r := range rows {
		for i := 0; i < len(r) && i < len(widths); i++ {
			widths[i] = max(widths[i], min(visibleLen(r[i]), 60))
		}
	}
	line := func(cells []string, bold bool) {
		var b strings.Builder
		b.WriteString("  ")
		for i := range widths {
			cell := ""
			if i < len(cells) {
				cell = cells[i]
			}
			cell = clip(cell, 60)
			pad := widths[i] - visibleLen(cell)
			if bold {
				cell = u.Bold(cell)
			}
			b.WriteString(cell)
			if i < len(widths)-1 {
				b.WriteString(strings.Repeat(" ", max(pad, 0)+2))
			}
		}
		u.Println(b.String())
	}
	line(header, true)
	sep := make([]string, len(widths))
	for i, w := range widths {
		sep[i] = u.Dim(strings.Repeat("─", w))
	}
	line(sep, false)
	for _, r := range rows {
		line(r, false)
	}
}

// visibleLen counts runes excluding ANSI escape sequences.
func visibleLen(s string) int {
	n, esc := 0, false
	for _, r := range s {
		switch {
		case r == 0x1b:
			esc = true
		case esc && r == 'm':
			esc = false
		case !esc:
			n++
		}
	}
	return n
}

func clip(s string, n int) string {
	if visibleLen(s) <= n || strings.ContainsRune(s, 0x1b) {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// Confirm asks a yes/no question. assumeYes short-circuits to true. In a
// non-interactive session without --yes it returns false: we never change
// the system without an explicit answer.
func (u *UI) Confirm(question string, assumeYes bool) bool {
	if assumeYes {
		return true
	}
	if !u.Interactive {
		u.Warn("%s — refusing: no console to confirm on (pass --yes to confirm non-interactively)", question)
		return false
	}
	fmt.Fprintf(u.Err, "%s %s [y/N]: ", u.Yellow("[?]"), question)
	line, _ := u.In.ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes" || line == "e" || line == "evet"
}

// Ask reads a free-form line (used by the interactive menu).
func (u *UI) Ask(prompt string) string {
	fmt.Fprint(u.Err, prompt)
	line, err := u.In.ReadString('\n')
	if err != nil && line == "" {
		return "0"
	}
	return strings.TrimSpace(line)
}

// Spinner shows progress on stderr for long operations.
type Spinner struct {
	u    *UI
	msg  string
	stop chan struct{}
	done chan struct{}
}

// Spin starts a spinner; call Stop when done. It is a no-op when stderr is
// not a terminal.
func (u *UI) Spin(msg string) *Spinner {
	s := &Spinner{u: u, msg: msg, stop: make(chan struct{}), done: make(chan struct{})}
	if u.Quiet || !IsTerminal(os.Stderr) {
		close(s.done)
		return s
	}
	go func() {
		defer close(s.done)
		frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		start := time.Now()
		for i := 0; ; i++ {
			select {
			case <-s.stop:
				fmt.Fprint(u.Err, "\r\x1b[2K")
				return
			case <-t.C:
				fmt.Fprintf(u.Err, "\r%s %s %s", u.Cyan(frames[i%len(frames)]), s.msg,
					u.Dim(fmt.Sprintf("(%ds)", int(time.Since(start).Seconds()))))
			}
		}
	}()
	return s
}

// Stop ends the spinner.
func (s *Spinner) Stop() {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	<-s.done
}

// Progress prints a progress bar line (overwritten in place on terminals).
func (u *UI) Progress(label string, done, total int) {
	if u.Quiet || total <= 0 {
		return
	}
	const width = 30
	filled := min(done*width/total, width)
	bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
	end := ""
	if done >= total {
		end = "\n"
	}
	if IsTerminal(os.Stderr) {
		fmt.Fprintf(u.Err, "\r\x1b[2K%s %s %d/%d%s", label, u.Cyan(bar), done, total, end)
	} else if done >= total {
		fmt.Fprintf(u.Err, "%s %d/%d\n", label, done, total)
	}
}

// EmitJSON writes v as indented JSON to stdout.
func (u *UI) EmitJSON(v any) error {
	u.JSONDocs++
	enc := json.NewEncoder(u.Out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// WriteCSV writes a header and rows as RFC 4180 CSV.
func WriteCSV(w io.Writer, header []string, rows [][]string) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(header); err != nil {
		return err
	}
	if err := cw.WriteAll(rows); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

// WriteJSONFile writes v as indented JSON to path atomically.
func WriteJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWrite(path, b)
}

// AtomicWrite writes data to a temp file, fsyncs, then renames it over path.
func AtomicWrite(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
