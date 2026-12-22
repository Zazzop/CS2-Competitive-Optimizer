// Package journal is the backup & rollback engine.
//
// Every system change goes through Session.Do, which follows a strict
// journal-before-change protocol:
//
//  1. the previous state ("before", including "did not exist") and the
//     intended state are appended to the session file as Pending and the
//     file is fsync'ed;
//  2. the change is applied;
//  3. the entry is marked Applied (or Failed, after a best-effort revert).
//
// If the process is killed between 1 and 3 the entry stays Pending, and
// rollback reverts it too (restoring "before" is idempotent), so an
// interrupted operation can never leave an unrecorded partial change.
//
// Rollback only executes entries whose kind has a registered Handler and
// whose target passes that handler's allowlist validation, so a tampered
// journal cannot be used to write arbitrary registry keys or files.
package journal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Zazzop/cs2opt/internal/core"
)

// State of a journal entry.
type State string

const (
	Pending      State = "pending"
	Applied      State = "applied"
	Failed       State = "failed"
	Reverted     State = "reverted"
	RevertFailed State = "revert-failed"
	// NotReversible is final: the change cannot be undone by the tool (for
	// example deleted temp files), so rollback explains it once and never
	// lists it as work to do again.
	NotReversible State = "not-reversible"
)

type notReversibleError struct{ msg string }

func (e *notReversibleError) Error() string { return e.msg }

// CannotUndo is returned by a Handler's Revert when retrying can never help.
// The message tells the user what to do by hand, if anything.
func CannotUndo(format string, a ...any) error {
	return &notReversibleError{fmt.Sprintf(format, a...)}
}

// IsCannotUndo reports whether err came from CannotUndo.
func IsCannotUndo(err error) bool {
	var e *notReversibleError
	return errors.As(err, &e)
}

// Entry is one recorded change.
type Entry struct {
	Seq    int             `json:"seq"`
	Kind   string          `json:"kind"`
	Target string          `json:"target"`
	Before json.RawMessage `json:"before"`
	After  json.RawMessage `json:"after"`
	State  State           `json:"state"`
	Error  string          `json:"error,omitempty"`
	Time   time.Time       `json:"time"`
}

// Session groups the entries of one command invocation.
type Session struct {
	ID      string    `json:"id"`
	Command string    `json:"command"`
	Created time.Time `json:"created"`
	Host    string    `json:"host"`
	Entries []*Entry  `json:"entries"`

	store *Store
	path  string
	mu    sync.Mutex
}

// Env gives handlers access to the system abstractions.
type Env struct {
	Run core.Runner
	Reg core.Registry
	// Dir is the session's directory for file blobs.
	Dir string
}

// Handler knows how to validate and revert one kind of change.
type Handler interface {
	// Validate rejects entries this tool would never have written.
	Validate(e *Entry) error
	// Revert restores e.Before. It must be idempotent.
	Revert(ctx context.Context, env Env, e *Entry) error
}

var (
	hmu      sync.RWMutex
	handlers = map[string]Handler{}
)

// Register installs a handler for a change kind (call from init()).
func Register(kind string, h Handler) {
	hmu.Lock()
	defer hmu.Unlock()
	handlers[kind] = h
}

func handler(kind string) (Handler, bool) {
	hmu.RLock()
	defer hmu.RUnlock()
	h, ok := handlers[kind]
	return h, ok
}

// Store is the on-disk journal directory.
type Store struct {
	Dir string
	Env Env
	// DryRun records nothing and applies nothing (used by --preview paths
	// that still want to exercise Do).
	DryRun bool
	// Unreadable holds one error per session file that the last call to
	// Sessions could not load. Their changes cannot be rolled back, so the user must hear of them.
	Unreadable []error
}

// Open prepares the journal directory. When lockACL is set (elevated
// process) the directory is restricted to Administrators and SYSTEM using
// well-known SIDs, which works on every Windows display language.
func Open(dir string, env Env, lockACL bool) (*Store, error) {
	if !lockACL {
		// Unprivileged processes only read; they never create the directory,
		// so it is always born with the admin-only ACL below.
		return &Store{Dir: dir, Env: env}, nil
	}
	// The state root (e.g. %ProgramData%\CS2Optimizer) may have been created
	// by a standard user before any elevated run; that user would own it and
	// keep WRITE_DAC, and could plant sessions for an admin to "roll back".
	// Such a root is quarantined (renamed) and recreated, never trusted.
	root := filepath.Dir(dir)
	if _, err := os.Stat(root); err == nil {
		if trusted, err := OwnerTrusted(root); err != nil || !trusted { // an owner nobody can read is not trusted either
			q := root + ".untrusted-" + time.Now().Format("20060102-150405")
			if err := os.Rename(root, q); err != nil {
				return nil, fmt.Errorf("journal root %s is owned by a non-administrator and could not be quarantined: %w", root, err)
			}
			Quarantined = q
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("journal dir: %w", err)
	}
	// Idempotent: re-applied on every elevated open so the ACL self-heals.
	// Well-known SIDs (Administrators, SYSTEM) work on any display language.
	// Only the root gets an ACL of its own; everything below inherits it. An
	// inheritable grant put on the files themselves (/grant with /T) leaves
	// them with no access at all, so no later run could read the sessions.
	if env.Run != nil {
		ctx := context.Background()
		_, _ = env.Run.Run(ctx, "icacls.exe", root, "/setowner", "*S-1-5-32-544", "/T", "/C", "/Q")
		_, _ = env.Run.Run(ctx, "icacls.exe", root, "/inheritance:r",
			"/grant:r", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-18:(OI)(CI)F", "/Q")
		_, _ = env.Run.Run(ctx, "icacls.exe", filepath.Join(root, "*"), "/reset", "/T", "/C", "/Q")
	}
	return &Store{Dir: dir, Env: env}, nil
}

func newID() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// Begin starts a new session. Nothing is written until the first Do.
func (s *Store) Begin(command string) *Session {
	host, _ := os.Hostname()
	id := newID()
	return &Session{
		ID: id, Command: command, Created: time.Now(), Host: host,
		store: s, path: filepath.Join(s.Dir, id+".json"),
	}
}

// BlobDir returns (and creates) the directory for file backups of a session.
func (ss *Session) BlobDir() (string, error) {
	d := filepath.Join(ss.store.Dir, ss.ID+".files")
	return d, os.MkdirAll(d, 0o700)
}

func (ss *Session) save() error {
	b, err := json.MarshalIndent(ss, "", "  ")
	if err != nil {
		return err
	}
	return core.AtomicWrite(ss.path, b)
}

// Do records and applies one change. before/after are any JSON-serialisable
// descriptions understood by the kind's Handler. apply performs the change.
func (ss *Session) Do(ctx context.Context, kind, target string, before, after any, apply func() error) error {
	h, ok := handler(kind)
	if !ok {
		return fmt.Errorf("journal: no handler registered for kind %q", kind)
	}
	bb, err := json.Marshal(before)
	if err != nil {
		return err
	}
	ab, err := json.Marshal(after)
	if err != nil {
		return err
	}
	ss.mu.Lock()
	e := &Entry{Seq: len(ss.Entries) + 1, Kind: kind, Target: target, Before: bb, After: ab, State: Pending, Time: time.Now()}
	if err := h.Validate(e); err != nil {
		ss.mu.Unlock()
		return fmt.Errorf("journal: refusing change outside allowlist: %w", err)
	}
	ss.Entries = append(ss.Entries, e)
	if err := ss.save(); err != nil {
		ss.Entries = ss.Entries[:len(ss.Entries)-1]
		ss.mu.Unlock()
		return fmt.Errorf("journal: cannot record change, nothing applied: %w", err)
	}
	ss.mu.Unlock()

	applyErr := apply()

	ss.mu.Lock()
	defer ss.mu.Unlock()
	if applyErr != nil {
		e.Error = applyErr.Error()
		// Best effort: undo any partial effect right away.
		env := ss.store.Env
		env.Dir, _ = ss.BlobDir()
		// Not cancellable: Ctrl+C is a common reason why apply failed.
		if rerr := h.Revert(core.WithTimeout(context.WithoutCancel(ctx), core.TimeoutChange), env, e); rerr != nil {
			e.State = Failed
			if IsCannotUndo(rerr) {
				e.State = NotReversible
			}
			e.Error += "; immediate revert failed: " + rerr.Error()
		} else {
			e.State = Reverted
		}
		_ = ss.save()
		return applyErr
	}
	e.State = Applied
	return ss.save()
}

// Changed reports whether the session recorded any entry.
func (ss *Session) Changed() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return len(ss.Entries) > 0
}

// Sessions lists sessions newest first.
func (s *Store) Sessions() ([]*Session, error) {
	s.Unreadable = nil
	// Not filepath.Glob: it hides "access denied" and returns an empty list.
	files, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Session
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
			continue
		}
		ss, err := s.Load(strings.TrimSuffix(f.Name(), ".json"))
		if err != nil {
			s.Unreadable = append(s.Unreadable, err)
			continue
		}
		out = append(out, ss)
	}
	// Newest first, by the exact creation time: undoing two changes to one
	// value in the wrong order would leave the older change in place. The ID
	// has local time (wrong order when the clocks change) and random digits.
	sort.Slice(out, func(i, j int) bool {
		if a, b := out[i], out[j]; !a.Created.Equal(b.Created) {
			return a.Created.After(b.Created)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// Load reads one session by ID.
func (s *Store) Load(id string) (*Session, error) {
	if strings.ContainsAny(id, `\/:.`) {
		return nil, fmt.Errorf("invalid session id %q", id)
	}
	p := filepath.Join(s.Dir, id+".json")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var ss Session
	if err := json.Unmarshal(b, &ss); err != nil {
		return nil, fmt.Errorf("session %s is corrupt: %w", id, err)
	}
	ss.store, ss.path = s, p
	return &ss, nil
}

// Pending counts entries that still need reverting.
func (ss *Session) Pending() int {
	n := 0
	for _, e := range ss.Entries {
		if needsRevert(e.State) {
			n++
		}
	}
	return n
}

func needsRevert(st State) bool {
	return st == Applied || st == Pending || st == Failed || st == RevertFailed
}

// RollbackResult describes the outcome for one entry.
type RollbackResult struct {
	Seq    int    `json:"seq"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
	OK     bool   `json:"ok"`
	// NotReversible marks an entry no rollback can undo; Error explains why.
	NotReversible bool   `json:"notReversible,omitempty"`
	Error         string `json:"error,omitempty"`
}

// Rollback reverts every not-yet-reverted entry, newest first.
func (ss *Session) Rollback(ctx context.Context) []RollbackResult {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	env := ss.store.Env
	env.Dir = filepath.Join(ss.store.Dir, ss.ID+".files")
	var res []RollbackResult
	for i := len(ss.Entries) - 1; i >= 0; i-- {
		e := ss.Entries[i]
		if !needsRevert(e.State) {
			continue
		}
		r := RollbackResult{Seq: e.Seq, Kind: e.Kind, Target: e.Target}
		h, ok := handler(e.Kind)
		switch {
		case !ok:
			r.Error = "unknown change kind (not reverting)"
		default:
			if err := h.Validate(e); err != nil {
				r.Error = "rejected by allowlist: " + err.Error()
			} else if err := h.Revert(core.WithTimeout(ctx, core.TimeoutChange), env, e); err != nil {
				r.Error, r.NotReversible = err.Error(), IsCannotUndo(err)
			} else {
				r.OK = true
			}
		}
		e.Error = r.Error
		switch {
		case r.OK:
			e.State = Reverted
		case r.NotReversible:
			e.State = NotReversible
		default:
			e.State = RevertFailed
		}
		res = append(res, r)
	}
	_ = ss.save()
	return res
}
