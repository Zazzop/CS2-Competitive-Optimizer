package hw

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/Zazzop/cs2opt/internal/core"
)

// X3DLayout says which core complexes (CCDs) of an AMD X3D CPU carry the 3D
// V-Cache. Only the "one of two" layout needs AMD's core parking.
type X3DLayout string

const (
	X3DNone    X3DLayout = ""                // no 3D V-Cache
	X3DSingle  X3DLayout = "single-ccd"      // one CCD, all cores share the cache
	X3DOneOf2  X3DLayout = "one-of-two-ccds" // two CCDs, one with V-Cache
	X3DBoth    X3DLayout = "both-ccds"       // two CCDs, both with V-Cache
	X3DUnknown X3DLayout = "unknown"         // more than 8 cores and not in the table
)

// x3dLayouts lists the X3D models with more than eight cores. Source: AMD's
// product pages, read on 2026-12-22. All "one of two" models have three dies
// (two CCDs and the I/O die) or 16 cores, and 128 MB L3: 32 + 32 MB plus one
// 64 MB V-Cache. The 9950X3D2 has 192 MB, and AMD calls it the first desktop
// processor "with AMD 3D V-Cache on both chiplets".
var x3dLayouts = map[string]X3DLayout{
	"7900X3D":  X3DOneOf2,
	"7950X3D":  X3DOneOf2,
	"9900X3D":  X3DOneOf2,
	"9950X3D":  X3DOneOf2,
	"7945HX3D": X3DOneOf2,
	"9955HX3D": X3DOneOf2,
	"9950X3D2": X3DBoth,
}

var (
	x3dRe   = regexp.MustCompile(`(?i)\b\d{4}H?X3D2?\b`)
	coresRe = regexp.MustCompile(`(?i)\b(\d{1,3})-Core\b`)
)

// LayoutOf finds the V-Cache layout from the CPU name. With cores = 0 the core
// count is taken from the name ("8-Core Processor") where it has one.
func LayoutOf(name string, cores int) X3DLayout {
	if !strings.Contains(strings.ToUpper(name), "X3D") {
		return X3DNone
	}
	if l, ok := x3dLayouts[strings.ToUpper(x3dRe.FindString(name))]; ok {
		return l
	}
	if m := coresRe.FindStringSubmatch(name); cores == 0 && m != nil {
		cores, _ = strconv.Atoi(m[1])
	}
	if cores > 0 && cores <= 8 { // one CCD holds up to eight cores
		return X3DSingle
	}
	return X3DUnknown
}

func (l X3DLayout) note() string {
	switch l {
	case X3DSingle:
		return "single-CCD X3D: all cores share the V-Cache, no CCD parking or special scheduling is needed."
	case X3DOneOf2:
		return "two CCDs, only one with 3D V-Cache. Games belong on that one: keep the AMD chipset driver (3D V-Cache Performance Optimizer), Windows Game Mode on, Xbox Game Bar installed and the Balanced power plan. Do not force all cores unparked."
	case X3DBoth:
		return "both CCDs have 3D V-Cache, so no CCD has to be parked for games."
	case X3DUnknown:
		return "an X3D model with more than 8 cores that this version does not know: which CCD has the V-Cache is not known here. Keep AMD's defaults (chipset driver, Game Mode on, Xbox Game Bar installed, Balanced power plan)."
	}
	return ""
}

// CPUName reads the processor name from the registry (no WMI).
func CPUName(reg core.Registry) string {
	v, _ := reg.Get("HKLM", `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString")
	return strings.Join(strings.Fields(v.Str), " ")
}
