package core

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// IsElevated reports whether the process runs with an elevated admin token.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// IsTerminal reports whether f is attached to a console.
func IsTerminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

var (
	kernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procSetConsoleOutputCP = kernel32.NewProc("SetConsoleOutputCP")
	procSetConsoleCP       = kernel32.NewProc("SetConsoleCP")
)

// InitConsole enables ANSI escape processing and UTF-8 on the console so
// colours and box-drawing characters work in conhost (CMD), PowerShell and
// Windows Terminal alike. It returns false if VT could not be enabled, in
// which case the caller should disable colours.
func InitConsole() bool {
	_, _, _ = procSetConsoleOutputCP.Call(65001)
	_, _, _ = procSetConsoleCP.Call(65001)
	ok := true
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		h := windows.Handle(f.Fd())
		var mode uint32
		if err := windows.GetConsoleMode(h, &mode); err != nil {
			continue // redirected: colours are harmless but we keep them off below
		}
		if err := windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
			ok = false
		}
	}
	return ok
}

// RelaunchElevated restarts the current executable with the same arguments
// through the UAC "runas" verb. The current process should exit afterwards.
func RelaunchElevated(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = windows.EscapeArg(a)
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	params, _ := windows.UTF16PtrFromString(strings.Join(quoted, " "))
	dir, _ := windows.UTF16PtrFromString(cwd)
	return windows.ShellExecute(0, verb, file, params, dir, windows.SW_NORMAL)
}

// Paths groups the application's directories.
type Paths struct {
	// Data is per-user, non-privileged: benchmarks, reports, logs, config.
	Data string
	// State is machine-wide and admin-only: rollback journal + file backups.
	State string
}

// DefaultPaths resolves %LOCALAPPDATA%\CS2Optimizer and %ProgramData%\CS2Optimizer.
// CS2OPT_HOME overrides both (used by tests and portable mode).
func DefaultPaths() Paths {
	if h := os.Getenv("CS2OPT_HOME"); h != "" {
		return Paths{Data: filepath.Join(h, "data"), State: filepath.Join(h, "state")}
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		local, _ = os.UserConfigDir()
	}
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return Paths{
		Data:  filepath.Join(local, "CS2Optimizer"),
		State: filepath.Join(pd, "CS2Optimizer"),
	}
}

// Sub returns a sub-directory of Data, creating it.
func (p Paths) Sub(parts ...string) (string, error) {
	d := filepath.Join(append([]string{p.Data}, parts...)...)
	return d, os.MkdirAll(d, 0o755)
}

// InteractiveUserSID returns the SID of the user who owns the desktop
// (explorer.exe in this session) and whether it differs from the user this
// process runs as. It differs when a standard user elevated with another
// account's credentials ("over-the-shoulder" UAC): then HKCU would be the
// admin's hive, not the player's, so registry writes must go to HKU\<SID>.
func InteractiveUserSID() (sid string, differs bool) {
	self, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", false
	}
	selfSID := self.User.Sid.String()
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return selfSID, false
	}
	procs, err := ListProcesses()
	if err != nil {
		return selfSID, false
	}
	for _, p := range procs {
		if !strings.EqualFold(p.Name, "explorer.exe") {
			continue
		}
		var ps uint32
		if windows.ProcessIdToSessionId(p.PID, &ps) != nil || ps != session {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, p.PID)
		if err != nil {
			continue
		}
		var tok windows.Token
		err = windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok)
		windows.CloseHandle(h)
		if err != nil {
			continue
		}
		tu, err := tok.GetTokenUser()
		tok.Close()
		if err != nil {
			continue
		}
		s := tu.User.Sid.String()
		return s, !strings.EqualFold(s, selfSID)
	}
	return selfSID, false
}
