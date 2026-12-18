package bench

import "golang.org/x/sys/windows"

// isPerfLogUser reports membership in BUILTIN\Performance Log Users
// (S-1-5-32-559) via the well-known SID — locale independent.
func isPerfLogUser() bool {
	sid, err := windows.CreateWellKnownSid(windows.WinBuiltinPerfLoggingUsersSid)
	if err != nil {
		return false
	}
	// A zero token means "the effective token of the calling thread".
	ok, err := windows.Token(0).IsMember(sid)
	return err == nil && ok
}
