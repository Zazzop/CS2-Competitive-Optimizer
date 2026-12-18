package core

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"golang.org/x/sys/windows/registry"
)

// RegValue is a typed registry value. Exists=false records "value absent",
// which matters for rollback: restoring an absent value means deleting it.
type RegValue struct {
	Exists bool     `json:"exists"`
	Type   string   `json:"type,omitempty"` // DWORD, QWORD, SZ, EXPAND_SZ, MULTI_SZ, BINARY
	Num    uint64   `json:"num,omitempty"`
	Str    string   `json:"str,omitempty"`
	Strs   []string `json:"strs,omitempty"`
	Bin    []byte   `json:"bin,omitempty"`
}

// Dword is a convenience constructor.
func Dword(v uint32) RegValue { return RegValue{Exists: true, Type: "DWORD", Num: uint64(v)} }

// String is a convenience constructor.
func String(s string) RegValue { return RegValue{Exists: true, Type: "SZ", Str: s} }

// Absent is the "no such value" marker.
func Absent() RegValue { return RegValue{} }

// Equal reports whether two values are the same (type and data).
func (v RegValue) Equal(o RegValue) bool {
	if v.Exists != o.Exists {
		return false
	}
	if !v.Exists {
		return true
	}
	if v.Type != o.Type || v.Num != o.Num || v.Str != o.Str || string(v.Bin) != string(o.Bin) {
		return false
	}
	return strings.Join(v.Strs, "\x00") == strings.Join(o.Strs, "\x00")
}

func (v RegValue) String() string {
	if !v.Exists {
		return "(absent)"
	}
	switch v.Type {
	case "DWORD", "QWORD":
		return fmt.Sprintf("%d (%s)", v.Num, v.Type)
	case "MULTI_SZ":
		return strings.Join(v.Strs, "; ")
	case "BINARY":
		return fmt.Sprintf("% x", v.Bin)
	default:
		return fmt.Sprintf("%q", v.Str)
	}
}

// Registry abstracts the Windows registry for testability.
type Registry interface {
	Get(hive, path, name string) (RegValue, error)
	Set(hive, path, name string, v RegValue) error
	Delete(hive, path, name string) error
	// Subkeys lists the names of direct subkeys; missing key => nil, nil.
	Subkeys(hive, path string) ([]string, error)
	// Values lists the value names of a key; missing key => nil, nil.
	Values(hive, path string) ([]string, error)
}

// ParseHive maps "HKLM"/"HKCU"/... to a registry root key.
func ParseHive(h string) (registry.Key, error) {
	switch strings.ToUpper(h) {
	case "HKLM", "HKEY_LOCAL_MACHINE":
		return registry.LOCAL_MACHINE, nil
	case "HKCU", "HKEY_CURRENT_USER":
		return registry.CURRENT_USER, nil
	case "HKCR", "HKEY_CLASSES_ROOT":
		return registry.CLASSES_ROOT, nil
	case "HKU", "HKEY_USERS":
		return registry.USERS, nil
	}
	return 0, fmt.Errorf("unknown registry hive %q", h)
}

// WinRegistry is the real registry, always using the 64-bit view.
type WinRegistry struct {
	// UserSID, when set, redirects HKCU to HKEY_USERS\<UserSID> (used when the
	// elevated process runs as a different account than the desktop user).
	UserSID string
}

func (r WinRegistry) resolve(hive, path string) (registry.Key, string, error) {
	if r.UserSID != "" && (strings.EqualFold(hive, "HKCU") || strings.EqualFold(hive, "HKEY_CURRENT_USER")) {
		return registry.USERS, r.UserSID + `\` + strings.TrimLeft(path, `\`), nil
	}
	root, err := ParseHive(hive)
	return root, path, err
}

func (r WinRegistry) Get(hive, path, name string) (RegValue, error) {
	root, path, err := r.resolve(hive, path)
	if err != nil {
		return RegValue{}, err
	}
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return Absent(), nil
		}
		return RegValue{}, err
	}
	defer k.Close()
	_, typ, err := k.GetValue(name, nil)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return Absent(), nil
		}
		return RegValue{}, err
	}
	switch typ {
	case registry.DWORD, registry.QWORD:
		n, _, err := k.GetIntegerValue(name)
		t := "DWORD"
		if typ == registry.QWORD {
			t = "QWORD"
		}
		return RegValue{Exists: true, Type: t, Num: n}, err
	case registry.SZ, registry.EXPAND_SZ:
		s, _, err := k.GetStringValue(name)
		t := "SZ"
		if typ == registry.EXPAND_SZ {
			t = "EXPAND_SZ"
		}
		return RegValue{Exists: true, Type: t, Str: s}, err
	case registry.MULTI_SZ:
		s, _, err := k.GetStringsValue(name)
		return RegValue{Exists: true, Type: "MULTI_SZ", Strs: s}, err
	default:
		b, _, err := k.GetBinaryValue(name)
		return RegValue{Exists: true, Type: "BINARY", Bin: b}, err
	}
}

func (r WinRegistry) Set(hive, path, name string, v RegValue) error {
	if !v.Exists {
		return r.Delete(hive, path, name)
	}
	root, path, err := r.resolve(hive, path)
	if err != nil {
		return err
	}
	k, _, err := registry.CreateKey(root, path, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer k.Close()
	switch v.Type {
	case "DWORD":
		return k.SetDWordValue(name, uint32(v.Num))
	case "QWORD":
		return k.SetQWordValue(name, v.Num)
	case "SZ":
		return k.SetStringValue(name, v.Str)
	case "EXPAND_SZ":
		return k.SetExpandStringValue(name, v.Str)
	case "MULTI_SZ":
		return k.SetStringsValue(name, v.Strs)
	case "BINARY":
		return k.SetBinaryValue(name, v.Bin)
	}
	return fmt.Errorf("unsupported registry type %q", v.Type)
}

func (r WinRegistry) Delete(hive, path, name string) error {
	root, path, err := r.resolve(hive, path)
	if err != nil {
		return err
	}
	k, err := registry.OpenKey(root, path, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func (r WinRegistry) Subkeys(hive, path string) ([]string, error) {
	root, path, err := r.resolve(hive, path)
	if err != nil {
		return nil, err
	}
	k, err := registry.OpenKey(root, path, registry.ENUMERATE_SUB_KEYS|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer k.Close()
	return k.ReadSubKeyNames(-1)
}

func (r WinRegistry) Values(hive, path string) ([]string, error) {
	root, path, err := r.resolve(hive, path)
	if err != nil {
		return nil, err
	}
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer k.Close()
	return k.ReadValueNames(-1)
}

// FakeRegistry is an in-memory Registry for tests.
type FakeRegistry struct {
	mu   sync.Mutex
	Data map[string]RegValue // key: HIVE\path\name (upper-cased)
	Keys map[string]bool     // key: HIVE\path (upper-cased), for Subkeys
	// FailSet makes Set fail for keys containing this substring (to test
	// interrupted/partial operations).
	FailSet string
}

func NewFakeRegistry() *FakeRegistry {
	return &FakeRegistry{Data: map[string]RegValue{}, Keys: map[string]bool{}}
}

func fkey(hive, path, name string) string {
	return strings.ToUpper(hive + `\` + strings.Trim(path, `\`) + `\` + name)
}

func (f *FakeRegistry) Get(hive, path, name string) (RegValue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.Data[fkey(hive, path, name)]; ok {
		return v, nil
	}
	return Absent(), nil
}

func (f *FakeRegistry) Set(hive, path, name string, v RegValue) error {
	if !v.Exists {
		return f.Delete(hive, path, name)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	k := fkey(hive, path, name)
	if f.FailSet != "" && strings.Contains(k, strings.ToUpper(f.FailSet)) {
		return fmt.Errorf("fake registry: injected failure for %s", k)
	}
	f.Data[k] = v
	f.Keys[strings.ToUpper(hive+`\`+strings.Trim(path, `\`))] = true
	return nil
}

func (f *FakeRegistry) Delete(hive, path, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Data, fkey(hive, path, name))
	return nil
}

func (f *FakeRegistry) Subkeys(hive, path string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	prefix := strings.ToUpper(hive+`\`+strings.Trim(path, `\`)) + `\`
	seen := map[string]bool{}
	for k := range f.Keys {
		if strings.HasPrefix(k, prefix) {
			rest := k[len(prefix):]
			if i := strings.Index(rest, `\`); i >= 0 {
				rest = rest[:i]
			}
			seen[rest] = true
		}
	}
	var out []string
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

func (f *FakeRegistry) Values(hive, path string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	prefix := strings.ToUpper(hive+`\`+strings.Trim(path, `\`)) + `\`
	var out []string
	for k := range f.Data {
		if strings.HasPrefix(k, prefix) && !strings.Contains(k[len(prefix):], `\`) {
			out = append(out, k[len(prefix):])
		}
	}
	sort.Strings(out)
	return out, nil
}
