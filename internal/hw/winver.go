package hw

import (
	"fmt"
	"strings"
	"time"
)

// Update states of a Windows version.
const (
	SupportOK      = "supported"
	SupportEnding  = "ending"  // less than 90 days left
	SupportEnded   = "ended"   // no more security updates
	SupportESU     = "esu"     // only with Extended Security Updates
	SupportUnknown = "unknown" // not in the table
)

// WindowsSupport is what is known about security updates for this version.
type WindowsSupport struct {
	State   string    `json:"state"`
	Version string    `json:"version,omitempty"`
	End     time.Time `json:"end,omitzero"`
	Text    string    `json:"text"`
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// win11Versions: end of updates by servicing channel. Source, read on
// 2026-12-22 (Microsoft's revision of 2026-12-11):
// https://learn.microsoft.com/en-us/windows/release-health/windows11-release-information
// A zero date means that updates have already ended. Build numbers do not grow
// with the version: 26H1 (28000) exists only on new devices, 26H2 is 26300.
var win11Versions = []struct {
	build            int
	version          string
	home, enterprise time.Time
}{
	{26300, "26H2", day(2028, 10, 10), day(2029, 10, 9)},
	{28000, "26H1", day(2028, 3, 14), day(2029, 3, 13)},
	{26200, "25H2", day(2027, 10, 12), day(2028, 10, 10)},
	{26100, "24H2", time.Time{}, day(2027, 10, 12)},
}

// SupportOf looks up a client version of Windows (EditionID as in the
// registry). ok is false for Windows Server, which has other rules.
func SupportOf(build int, edition string, now time.Time) (WindowsSupport, bool) {
	ed := strings.ToUpper(edition)
	if build == 0 || strings.HasPrefix(ed, "SERVER") && ed != "SERVERRDSH" { // ServerRdsh = Enterprise multi-session
		return WindowsSupport{}, false
	}
	if strings.HasSuffix(ed, "ENTERPRISES") || strings.HasSuffix(ed, "ENTERPRISESN") {
		return WindowsSupport{State: SupportUnknown, Text: "LTSC edition: it has its own support dates, look them up at Microsoft"}, true
	}
	home := strings.HasPrefix(ed, "CORE") || strings.HasPrefix(ed, "PROFESSIONAL")
	if !home && !strings.Contains(ed, "ENTERPRISE") && !strings.Contains(ed, "EDUCATION") && ed != "SERVERRDSH" {
		return WindowsSupport{State: SupportUnknown, Text: fmt.Sprintf("edition %q is not in this tool's table", edition)}, true
	}
	switch {
	case build == 19045:
		return WindowsSupport{State: SupportESU, Version: "10 22H2",
			Text: "Windows 10 22H2 gets security updates only with Extended Security Updates (ESU). FACEIT allows it until October 2027, but only with ESU enabled; after that it requires Windows 11"}, true
	case build < 19045:
		return WindowsSupport{State: SupportEnded, Text: "this Windows 10 build gets no more security updates, and FACEIT needs at least Windows 10 22H2 with ESU"}, true
	case build < 22000:
		return WindowsSupport{State: SupportUnknown, Text: fmt.Sprintf("build %d is not in this tool's table", build)}, true
	}
	for _, v := range win11Versions {
		if v.build != build {
			continue
		}
		s := WindowsSupport{State: SupportOK, Version: v.version, End: v.enterprise}
		who := "Enterprise and Education"
		if home {
			s.End, who = v.home, "Home and Pro"
		}
		switch {
		case s.End.IsZero() || now.After(s.End):
			s.State = SupportEnded
			s.Text = fmt.Sprintf("%s %s gets no more security updates. FACEIT refuses Windows without current updates", v.version, who)
		case s.End.Sub(now) < 90*24*time.Hour:
			s.State = SupportEnding
			s.Text = fmt.Sprintf("%s %s gets security updates only until %s", v.version, who, s.End.Format("2 January 2006"))
		default:
			s.Text = fmt.Sprintf("%s %s gets security updates until %s", v.version, who, s.End.Format("2 January 2006"))
		}
		return s, true
	}
	if build < 26100 {
		return WindowsSupport{State: SupportEnded, Text: "this Windows 11 version gets no more security updates. FACEIT refuses Windows without current updates"}, true
	}
	return WindowsSupport{State: SupportUnknown, Text: fmt.Sprintf("build %d is not in this tool's table (newer than this version, or an Insider build; FACEIT does not support Insider builds)", build)}, true
}
