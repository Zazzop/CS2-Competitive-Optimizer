package win

import (
	"fmt"
	"strings"

	"github.com/Zazzop/cs2opt/internal/advice"
	"github.com/Zazzop/cs2opt/internal/core"
)

const (
	srcSBKeys = "https://support.microsoft.com/en-us/servicing/os/secure-boot/2025/09/registry-key-updates-for-secure-boot-windows-devices-with-it-managed-updates"
	srcSBApp  = "https://support.microsoft.com/en-us/servicing/os/secure-boot/2026/03/secure-boot-certificate-update-status-in-the-windows-security-app"
)

// SecureBootCert says how far Windows is with replacing the Secure Boot
// certificates of 2011, which expire from June 2026. Windows does the work;
// cs2opt only reads the two values Microsoft documents for it.
type SecureBootCert struct {
	Status string `json:"status"` // updated, in-progress, not-started, unknown
	Error  uint64 `json:"error,omitempty"`
}

func readSecureBootCert(reg core.Registry) SecureBootCert {
	const key = `SYSTEM\CurrentControlSet\Control\SecureBoot\Servicing`
	s := SecureBootCert{Status: "unknown"}
	if v, err := reg.Get("HKLM", key, "UEFICA2023Status"); err == nil && v.Exists {
		switch strings.ToLower(strings.ReplaceAll(v.Str, " ", "")) {
		case "updated":
			s.Status = "updated"
		case "inprogress":
			s.Status = "in-progress"
		case "notstarted":
			s.Status = "not-started"
		}
	}
	if v, err := reg.Get("HKLM", key, "UEFICA2023Error"); err == nil && v.Exists {
		s.Error = v.Num
	}
	return s
}

func (s SecureBootCert) label() string {
	if s.Error != 0 && s.Status != "updated" {
		return fmt.Sprintf("%s, error 0x%X", s.Status, s.Error)
	}
	return s.Status
}

// finding is nil when there is nothing to say.
func (s SecureBootCert) finding() *advice.Finding {
	if s.Status == "updated" || (s.Status == "unknown" && s.Error == 0) {
		return nil
	}
	f := &advice.Finding{ID: "secure-boot-certificates", Title: "New Secure Boot certificates are not installed yet", Severity: advice.Info,
		Class: advice.ClassNeutral, Current: s.label(), Expected: "updated", Sources: []string{srcSBKeys, srcSBApp},
		Detail: "The certificates from 2011 expire from June 2026. The PC still starts, but may later miss security updates for the start of Windows. " +
			"Windows Update replaces them by itself: keep it on, and see Windows Security > Device security > Secure Boot. This has no effect on FPS."}
	if s.Error != 0 {
		f.Severity = advice.Suggest
		f.Title = "Windows could not install the new Secure Boot certificates"
		f.Detail += " An error was recorded; a BIOS update from the mainboard maker is the usual next step. Keep Secure Boot on, FACEIT needs it."
	}
	return f
}
