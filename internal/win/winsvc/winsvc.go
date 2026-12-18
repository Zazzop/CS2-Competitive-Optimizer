// Package winsvc reads and changes Windows service start types through the
// Service Control Manager with least-privilege handles (reading works
// unelevated; golang.org/x/sys/windows/svc/mgr.Connect needs full SCM
// access and its UpdateConfig rewrites description/SID type, so it is not
// used). Shared by `system services` and `windows update`.
package winsvc

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Start types as shown to users.
const (
	StartBoot     = "boot"
	StartSystem   = "system"
	StartAuto     = "auto"
	StartDelayed  = "delayed"
	StartManual   = "manual"
	StartDisabled = "disabled"
)

// Service is one service's configuration and state.
type Service struct {
	Name         string   `json:"name"`
	DisplayName  string   `json:"displayName"`
	State        string   `json:"state"` // running, stopped, ...
	Start        string   `json:"start"` // see Start* constants
	Trigger      bool     `json:"triggerStart,omitempty"`
	Type         uint32   `json:"type"`
	ImagePath    string   `json:"imagePath,omitempty"`
	Dependencies []string `json:"dependencies,omitempty"`
	Dependents   []string `json:"dependents,omitempty"`
	// PerUserTemplate / PerUserInstance describe per-user services
	// (type 0x50/0x60 templates, instances additionally carry 0x80).
	PerUserTemplate bool   `json:"perUserTemplate,omitempty"`
	PerUserInstance bool   `json:"perUserInstance,omitempty"`
	Template        string `json:"template,omitempty"`
}

const (
	typeUserService  = 0x40
	typeUserInstance = 0x80
)

// Classify fills the per-user fields from Type and Name.
func (s *Service) Classify() {
	if s.Type&typeUserInstance != 0 {
		s.PerUserInstance = true
		if i := strings.LastIndex(s.Name, "_"); i > 0 {
			s.Template = s.Name[:i]
		}
	} else if s.Type&typeUserService != 0 {
		s.PerUserTemplate = true
	}
}

// Manager abstracts the SCM for tests.
type Manager interface {
	List() ([]Service, error)
	// SetStart changes the start type (start is one of auto/delayed/manual/disabled).
	SetStart(name, start string) error
}

// Default is the real SCM (swapped by tests).
var Default Manager = scm{}

// Valid reports whether start is a settable start type.
func Valid(start string) bool {
	switch start {
	case StartAuto, StartDelayed, StartManual, StartDisabled:
		return true
	}
	return false
}

// FillDependents computes reverse dependencies from the Dependencies lists.
func FillDependents(ss []Service) {
	rev := map[string][]string{}
	for _, s := range ss {
		for _, d := range s.Dependencies {
			d = strings.TrimPrefix(d, "+") // "+group" entries are load-order groups
			rev[strings.ToUpper(d)] = append(rev[strings.ToUpper(d)], s.Name)
		}
	}
	for i := range ss {
		deps := rev[strings.ToUpper(ss[i].Name)]
		sort.Strings(deps)
		ss[i].Dependents = deps
	}
}

// Find returns a service by name (case-insensitive).
func Find(ss []Service, name string) (Service, bool) {
	for _, s := range ss {
		if strings.EqualFold(s.Name, name) {
			return s, true
		}
	}
	return Service{}, false
}

// Fake is an in-memory Manager for tests.
type Fake struct {
	mu       sync.Mutex
	Services []Service
	Calls    []string
}

func (f *Fake) List() ([]Service, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]Service(nil), f.Services...)
	for i := range out {
		out[i].Classify()
	}
	FillDependents(out)
	return out, nil
}

func (f *Fake) SetStart(name, start string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !Valid(start) {
		return fmt.Errorf("invalid start type %q", start)
	}
	for i := range f.Services {
		if strings.EqualFold(f.Services[i].Name, name) {
			f.Services[i].Start = start
			f.Calls = append(f.Calls, name+"="+start)
			return nil
		}
	}
	return fmt.Errorf("service %s not found", name)
}
