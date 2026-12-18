// Package pnp enumerates Plug and Play devices through SetupAPI (no
// PowerShell: Get-PnpDevice over all devices takes minutes on some PCs) and
// provides pure helpers to walk the device tree. It is shared by
// `windows devices` (ghost devices) and `system usb` (USB topology).
package pnp

import (
	"regexp"
	"strings"
	"time"
)

// Device is one device node.
type Device struct {
	InstanceID    string    `json:"instanceId"`
	Class         string    `json:"class"`
	Name          string    `json:"name"`
	Service       string    `json:"service,omitempty"`
	Parent        string    `json:"parent,omitempty"`
	HardwareIDs   []string  `json:"hardwareIds,omitempty"`
	CompatibleIDs []string  `json:"compatibleIds,omitempty"`
	Present       bool      `json:"present"`
	LastRemoval   time.Time `json:"lastRemoval,omitempty"`
}

// Lister enumerates devices; all=false returns only present devices.
type Lister func(all bool) ([]Device, error)

// Enumerate is the real implementation (SetupAPI on Windows); tests swap it.
var Enumerate Lister = enumerate

// Index maps upper-cased instance IDs to devices.
type Index map[string]Device

// NewIndex builds an index.
func NewIndex(ds []Device) Index {
	ix := Index{}
	for _, d := range ds {
		ix[strings.ToUpper(d.InstanceID)] = d
	}
	return ix
}

// Get looks up a device by instance ID (case-insensitive).
func (ix Index) Get(id string) (Device, bool) {
	d, ok := ix[strings.ToUpper(id)]
	return d, ok
}

// Ancestors returns the parent chain of id, nearest first (max 32 levels).
func (ix Index) Ancestors(id string) []Device {
	var out []Device
	cur, ok := ix.Get(id)
	for i := 0; ok && cur.Parent != "" && i < 32; i++ {
		p, found := ix.Get(cur.Parent)
		if !found {
			break
		}
		out = append(out, p)
		cur = p
	}
	return out
}

var venRe = regexp.MustCompile(`(?i)VEN_([0-9A-F]{4})`)
var vidRe = regexp.MustCompile(`(?i)VID_([0-9A-F]{4})`)
var pidRe = regexp.MustCompile(`(?i)PID_([0-9A-F]{4})`)

// PCIVendor extracts VEN_xxxx from a PCI instance ID.
func PCIVendor(id string) string {
	if m := venRe.FindStringSubmatch(id); m != nil {
		return strings.ToUpper(m[1])
	}
	return ""
}

// VIDPID extracts USB VID/PID.
func VIDPID(id string) (vid, pid string) {
	if m := vidRe.FindStringSubmatch(id); m != nil {
		vid = strings.ToUpper(m[1])
	}
	if m := pidRe.FindStringSubmatch(id); m != nil {
		pid = strings.ToUpper(m[1])
	}
	return
}

// VendorName maps common USB host controller PCI vendor IDs.
func VendorName(ven string) string {
	switch strings.ToUpper(ven) {
	case "8086":
		return "Intel"
	case "1022":
		return "AMD"
	case "1B21":
		return "ASMedia"
	case "1912":
		return "Renesas"
	case "1106":
		return "VIA"
	case "1B73":
		return "Fresco Logic"
	case "10DE":
		return "NVIDIA"
	case "1002":
		return "AMD/ATI"
	case "":
		return "unknown"
	}
	return "vendor 0x" + strings.ToUpper(ven)
}

// HasPrefixFold reports whether s starts with prefix, ignoring case.
func HasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}
