package journal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Zazzop/cs2opt/internal/core"
)

// ---------------------------------------------------------------- registry

// RegState is the before/after payload for KindRegistry.
type RegState struct {
	Hive  string        `json:"hive"`
	Path  string        `json:"path"`
	Name  string        `json:"name"`
	Value core.RegValue `json:"value"`
}

// KindRegistry is a single registry value change.
const KindRegistry = "registry"

var (
	allowMu  sync.RWMutex
	regAllow []string // upper-cased "HIVE\prefix"
	fileOK   []func(path string) bool
)

// AllowRegistry permits registry changes (and their rollback) under
// hive\pathPrefix. Modules call it from init() for every key they manage.
func AllowRegistry(hive, pathPrefix string) {
	allowMu.Lock()
	defer allowMu.Unlock()
	regAllow = append(regAllow, strings.ToUpper(hive+`\`+strings.Trim(pathPrefix, `\`)))
}

// RegistryAllowed reports whether hive\path is inside an allowed prefix.
func RegistryAllowed(hive, path string) bool {
	full := strings.ToUpper(hive + `\` + strings.Trim(path, `\`))
	if strings.Contains(full, `..`) {
		return false
	}
	allowMu.RLock()
	defer allowMu.RUnlock()
	for _, p := range regAllow {
		if full == p || strings.HasPrefix(full, p+`\`) {
			return true
		}
	}
	return false
}

// AllowFile registers a predicate for files the tool may back up/restore.
func AllowFile(pred func(path string) bool) {
	allowMu.Lock()
	defer allowMu.Unlock()
	fileOK = append(fileOK, pred)
}

func fileAllowed(path string) bool {
	if !filepath.IsAbs(path) || strings.Contains(path, "..") {
		return false
	}
	allowMu.RLock()
	defer allowMu.RUnlock()
	for _, f := range fileOK {
		if f(path) {
			return true
		}
	}
	return false
}

// deniedValues are hard-rule values that may sit under an allowed key
// prefix (e.g. ...\WindowsUpdate\AU, Policies\System, Session Manager\kernel)
// but must never be written: Windows Update disable, SmartScreen, exploit
// mitigations, VBS/HVCI, Defender. Checked on apply AND on rollback.
var deniedValues = map[string]bool{
	"NOAUTOUPDATE": true, "AUOPTIONS": true, "DISABLEWINDOWSUPDATEACCESS": true,
	"SETDISABLEUXWUACCESS": true, "DONOTCONNECTTOWINDOWSUPDATEINTERNETLOCATIONS": true,
	"ENABLESMARTSCREEN": true, "SHELLSMARTSCREENLEVEL": true,
	"MITIGATIONOPTIONS": true, "MITIGATIONAUDITOPTIONS": true,
	"FEATURESETTINGSOVERRIDE": true, "FEATURESETTINGSOVERRIDEMASK": true,
	"ENABLEVIRTUALIZATIONBASEDSECURITY": true, "HYPERVISORENFORCEDCODEINTEGRITY": true,
	"REQUIREPLATFORMSECURITYFEATURES": true, "LSACFGFLAGS": true,
	"DISABLEANTISPYWARE": true, "DISABLEANTIVIRUS": true, "DISABLEREALTIMEMONITORING": true,
	"ENABLELUA": true, "CONSENTPROMPTBEHAVIORADMIN": true,
}

// ValueDenied reports whether a registry value name is on the hard-rule denylist.
func ValueDenied(name string) bool { return deniedValues[strings.ToUpper(name)] }

type regHandler struct{}

func (regHandler) Validate(e *Entry) error {
	var b, a RegState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if err := json.Unmarshal(e.After, &a); err != nil {
		return err
	}
	if !strings.EqualFold(b.Hive, a.Hive) || !strings.EqualFold(b.Path, a.Path) || !strings.EqualFold(b.Name, a.Name) {
		return fmt.Errorf("registry entry before/after targets differ")
	}
	if !RegistryAllowed(b.Hive, b.Path) {
		return fmt.Errorf("registry key %s\\%s not managed by cs2opt", b.Hive, b.Path)
	}
	if ValueDenied(b.Name) {
		return fmt.Errorf("registry value %s is protected (security/Windows Update) and never changed by cs2opt", b.Name)
	}
	return nil
}

func (regHandler) Revert(_ context.Context, env Env, e *Entry) error {
	var b RegState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	return env.Reg.Set(b.Hive, b.Path, b.Name, b.Value)
}

// SetRegistry is the standard way for modules to change a registry value:
// it reads the current value, skips no-op changes, and journals the change.
// It returns changed=false when the value was already as desired.
func SetRegistry(ctx context.Context, ss *Session, reg core.Registry, hive, path, name string, v core.RegValue) (bool, error) {
	cur, err := reg.Get(hive, path, name)
	if err != nil {
		return false, err
	}
	if cur.Equal(v) {
		return false, nil
	}
	target := fmt.Sprintf(`%s\%s\%s`, hive, path, name)
	err = ss.Do(ctx, KindRegistry, target,
		RegState{hive, path, name, cur}, RegState{hive, path, name, v},
		func() error { return reg.Set(hive, path, name, v) })
	return err == nil, err
}

// ---------------------------------------------------------------- files

// FileState is the before payload for KindFile.
type FileState struct {
	Path    string `json:"path"`
	Existed bool   `json:"existed"`
	Blob    string `json:"blob,omitempty"` // file name inside the session's .files dir
	SHA256  string `json:"sha256,omitempty"`
}

// KindFile is a whole-file write with a byte-exact backup.
const KindFile = "file"

type fileHandler struct{}

func (fileHandler) Validate(e *Entry) error {
	var b FileState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if !fileAllowed(b.Path) {
		return fmt.Errorf("file %s not managed by cs2opt", b.Path)
	}
	if b.Blob != "" && (strings.ContainsAny(b.Blob, `\/:`) || strings.Contains(b.Blob, "..")) {
		return fmt.Errorf("invalid blob name %q", b.Blob)
	}
	return nil
}

func (fileHandler) Revert(_ context.Context, env Env, e *Entry) error {
	var b FileState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if !b.Existed {
		if err := os.Remove(b.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := os.ReadFile(filepath.Join(env.Dir, b.Blob))
	if err != nil {
		return fmt.Errorf("backup blob missing: %w", err)
	}
	if b.SHA256 != "" && sha(data) != b.SHA256 {
		return fmt.Errorf("backup blob for %s failed integrity check", b.Path)
	}
	return core.AtomicWrite(b.Path, data)
}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// WriteFile backs up path (if present) into the session and writes data.
func WriteFile(ctx context.Context, ss *Session, path string, data []byte) error {
	before := FileState{Path: path}
	if cur, err := os.ReadFile(path); err == nil {
		if string(cur) == string(data) {
			return nil
		}
		dir, err := ss.BlobDir()
		if err != nil {
			return err
		}
		before.Existed = true
		before.SHA256 = sha(cur)
		before.Blob = fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(path))
		if err := copyBytes(filepath.Join(dir, before.Blob), cur); err != nil {
			return fmt.Errorf("backup %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return ss.Do(ctx, KindFile, path, before, map[string]any{"path": path, "sha256": sha(data)},
		func() error {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			return core.AtomicWrite(path, data)
		})
}

func copyBytes(dst string, data []byte) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, strings.NewReader(string(data))); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func init() {
	Register(KindRegistry, regHandler{})
	Register(KindFile, fileHandler{})
}
