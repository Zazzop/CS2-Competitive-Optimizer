package journal

import (
	"golang.org/x/sys/windows"
)

// Quarantined is set to the renamed path when Open quarantined an
// untrusted state root (reported to the user by the CLI).
var Quarantined string

// OwnerTrusted reports whether path is owned by an account allowed to own
// the rollback state. It is a variable so tests can substitute it.
var OwnerTrusted = ownerTrustedWin

func ownerTrustedWin(path string) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	if owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) || owner.IsWellKnown(windows.WinLocalSystemSid) {
		return true, nil
	}
	// With the "object creator is owner" UAC policy, a folder created by an
	// elevated admin is owned by that admin's own SID. Trust the account this
	// elevated process runs as; a different account (e.g. a standard user who
	// pre-created the folder) is not trusted.
	tok := windows.GetCurrentProcessToken()
	if tok.IsElevated() {
		if tu, err := tok.GetTokenUser(); err == nil && windows.EqualSid(owner, tu.User.Sid) {
			return true, nil
		}
	}
	return false, nil
}
