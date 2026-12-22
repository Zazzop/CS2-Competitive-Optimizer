package journal

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zazzop/cs2opt/internal/core"
)

const testPath = `Software\CS2OptTest`

func init() {
	AllowRegistry("HKCU", testPath)
	// Test stores live in user-owned temp dirs; the quarantine path has its own tests.
	OwnerTrusted = func(string) (bool, error) { return true, nil }
}

func newStore(t *testing.T) (*Store, *core.FakeRegistry) {
	t.Helper()
	reg := core.NewFakeRegistry()
	st, err := Open(filepath.Join(t.TempDir(), "journal"), Env{Reg: reg}, true)
	if err != nil {
		t.Fatal(err)
	}
	return st, reg
}

func TestSetRegistryAndRollbackRestoresExistingAndAbsent(t *testing.T) {
	st, reg := newStore(t)
	ctx := context.Background()
	_ = reg.Set("HKCU", testPath, "Existing", core.Dword(7))

	ss := st.Begin("test")
	if ch, err := SetRegistry(ctx, ss, reg, "HKCU", testPath, "Existing", core.Dword(1)); err != nil || !ch {
		t.Fatalf("set existing: changed=%v err=%v", ch, err)
	}
	if ch, err := SetRegistry(ctx, ss, reg, "HKCU", testPath, "New", core.String("x")); err != nil || !ch {
		t.Fatalf("set new: changed=%v err=%v", ch, err)
	}
	if v, _ := reg.Get("HKCU", testPath, "Existing"); v.Num != 1 {
		t.Fatalf("apply did not happen: %v", v)
	}

	loaded, err := st.Load(ss.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range loaded.Rollback(ctx) {
		if !r.OK {
			t.Fatalf("rollback failed: %+v", r)
		}
	}
	if v, _ := reg.Get("HKCU", testPath, "Existing"); v.Num != 7 {
		t.Errorf("existing value not restored: %v", v)
	}
	if v, _ := reg.Get("HKCU", testPath, "New"); v.Exists {
		t.Errorf("value that was absent before must be deleted on rollback, got %v", v)
	}
	if loaded.Pending() != 0 {
		t.Errorf("pending after rollback = %d", loaded.Pending())
	}
}

func TestNoOpChangeIsNotRecorded(t *testing.T) {
	st, reg := newStore(t)
	_ = reg.Set("HKCU", testPath, "Same", core.Dword(1))
	ss := st.Begin("noop")
	ch, err := SetRegistry(context.Background(), ss, reg, "HKCU", testPath, "Same", core.Dword(1))
	if err != nil || ch {
		t.Fatalf("expected no change, got changed=%v err=%v", ch, err)
	}
	if ss.Changed() {
		t.Fatal("no-op must not create journal entries")
	}
	if _, err := os.Stat(ss.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("no-op must not write a session file")
	}
}

func TestAllowlistRejectsUnmanagedKey(t *testing.T) {
	st, reg := newStore(t)
	ss := st.Begin("evil")
	_, err := SetRegistry(context.Background(), ss, reg, "HKLM", `SYSTEM\CurrentControlSet\Services\WinDefend`, "Start", core.Dword(4))
	if err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("expected allowlist refusal, got %v", err)
	}
	if v, _ := reg.Get("HKLM", `SYSTEM\CurrentControlSet\Services\WinDefend`, "Start"); v.Exists {
		t.Fatal("refused change must not be applied")
	}
}

func TestApplyFailureIsRevertedImmediately(t *testing.T) {
	st, reg := newStore(t)
	reg.FailSet = "BROKEN"
	ss := st.Begin("partial")
	_, err := SetRegistry(context.Background(), ss, reg, "HKCU", testPath, "Broken", core.Dword(1))
	if err == nil {
		t.Fatal("expected injected failure")
	}
	if got := ss.Entries[0].State; got != Reverted {
		t.Fatalf("state after failed apply = %s, want reverted", got)
	}
}

func TestInterruptedPendingEntryIsRolledBack(t *testing.T) {
	st, reg := newStore(t)
	ctx := context.Background()
	_ = reg.Set("HKCU", testPath, "Crash", core.Dword(5))
	ss := st.Begin("crash")
	// Simulate a crash: the apply function changes the value and then the
	// process dies before the entry is marked applied.
	func() {
		defer func() { _ = recover() }()
		_ = ss.Do(ctx, KindRegistry, "crash",
			RegState{"HKCU", testPath, "Crash", core.Dword(5)},
			RegState{"HKCU", testPath, "Crash", core.Dword(9)},
			func() error {
				_ = reg.Set("HKCU", testPath, "Crash", core.Dword(9))
				panic("simulated crash")
			})
	}()
	loaded, err := st.Load(ss.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Entries[0].State != Pending {
		t.Fatalf("on-disk state = %s, want pending", loaded.Entries[0].State)
	}
	res := loaded.Rollback(ctx)
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("rollback of pending entry failed: %+v", res)
	}
	if v, _ := reg.Get("HKCU", testPath, "Crash"); v.Num != 5 {
		t.Fatalf("value not restored after interrupted op: %v", v)
	}
}

func TestTamperedJournalIsRejected(t *testing.T) {
	st, reg := newStore(t)
	ctx := context.Background()
	ss := st.Begin("tamper")
	if _, err := SetRegistry(ctx, ss, reg, "HKCU", testPath, "V", core.Dword(1)); err != nil {
		t.Fatal(err)
	}
	// An attacker rewrites the "before" state to point at a protected key.
	b, _ := os.ReadFile(ss.path)
	b = []byte(strings.ReplaceAll(string(b), `Software\\CS2OptTest`, `SYSTEM\\CurrentControlSet\\Control\\DeviceGuard`))
	_ = os.WriteFile(ss.path, b, 0o600)
	loaded, err := st.Load(ss.ID)
	if err != nil {
		t.Fatal(err)
	}
	res := loaded.Rollback(ctx)
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Error, "allowlist") {
		t.Fatalf("tampered entry must be rejected, got %+v", res)
	}
}

func TestFileBackupAndRestore(t *testing.T) {
	dir := t.TempDir()
	AllowFile(func(p string) bool { return strings.HasPrefix(p, dir) })
	st, _ := newStore(t)
	ctx := context.Background()
	existing := filepath.Join(dir, "cs2_video.txt")
	created := filepath.Join(dir, "autoexec.cfg")
	_ = os.WriteFile(existing, []byte("original"), 0o644)

	ss := st.Begin("files")
	if err := WriteFile(ctx, ss, existing, []byte("modified")); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(ctx, ss, created, []byte("new file")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(existing); string(b) != "modified" {
		t.Fatal("write not applied")
	}
	loaded, _ := st.Load(ss.ID)
	for _, r := range loaded.Rollback(ctx) {
		if !r.OK {
			t.Fatalf("rollback: %+v", r)
		}
	}
	if b, _ := os.ReadFile(existing); string(b) != "original" {
		t.Errorf("existing file not restored byte-exact: %q", b)
	}
	if _, err := os.Stat(created); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("file created by the tool must be removed on rollback")
	}
}

func TestFileRestoreDetectsCorruptBackup(t *testing.T) {
	dir := t.TempDir()
	AllowFile(func(p string) bool { return strings.HasPrefix(p, dir) })
	st, _ := newStore(t)
	ctx := context.Background()
	p := filepath.Join(dir, "cfg.txt")
	_ = os.WriteFile(p, []byte("good"), 0o644)
	ss := st.Begin("corrupt")
	if err := WriteFile(ctx, ss, p, []byte("new")); err != nil {
		t.Fatal(err)
	}
	var fsb FileState
	_ = json.Unmarshal(ss.Entries[0].Before, &fsb)
	blobDir, _ := ss.BlobDir()
	_ = os.WriteFile(filepath.Join(blobDir, fsb.Blob), []byte("evil"), 0o600)
	loaded, _ := st.Load(ss.ID)
	res := loaded.Rollback(ctx)
	if res[0].OK || !strings.Contains(res[0].Error, "integrity") {
		t.Fatalf("expected integrity failure, got %+v", res)
	}
	if b, _ := os.ReadFile(p); string(b) != "new" {
		t.Fatal("corrupt backup must not be written")
	}
}

func TestLoadRejectsPathTraversal(t *testing.T) {
	st, _ := newStore(t)
	if _, err := st.Load(`..\..\Windows\win`); err == nil {
		t.Fatal("expected invalid id error")
	}
}

func TestUnprivilegedOpenDoesNotCreateDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "j")
	st, err := Open(dir, Env{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unprivileged open must not create the journal directory")
	}
	if ss, err := st.Sessions(); err != nil || len(ss) != 0 {
		t.Fatalf("sessions on missing dir: %v %v", ss, err)
	}
}

func TestDeniedValueRefusedEvenUnderAllowedKey(t *testing.T) {
	st, reg := newStore(t)
	ss := st.Begin("deny")
	for _, name := range []string{"NoAutoUpdate", "EnableSmartScreen", "MitigationOptions", "EnableVirtualizationBasedSecurity"} {
		if _, err := SetRegistry(context.Background(), ss, reg, "HKCU", testPath, name, core.Dword(0)); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if len(reg.Data) != 0 {
		t.Fatal("denied values were written")
	}
}

func TestUntrustedRootIsQuarantined(t *testing.T) {
	root := filepath.Join(t.TempDir(), "CS2Optimizer")
	dir := filepath.Join(root, "journal")
	_ = os.MkdirAll(dir, 0o755)
	planted := filepath.Join(dir, "20990101-000000-aaaaaa.json")
	_ = os.WriteFile(planted, []byte(`{"id":"20990101-000000-aaaaaa","entries":[]}`), 0o644)
	old := OwnerTrusted
	// A planted folder can also deny reading its owner.
	OwnerTrusted = func(string) (bool, error) { return false, errors.New("access denied") }
	defer func() { OwnerTrusted = old; Quarantined = "" }()
	st, err := Open(dir, Env{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if Quarantined == "" {
		t.Fatal("untrusted root not quarantined")
	}
	if ss, _ := st.Sessions(); len(ss) != 0 {
		t.Fatalf("planted session visible after quarantine: %d", len(ss))
	}
	if _, err := os.Stat(filepath.Join(Quarantined, "journal", filepath.Base(planted))); err != nil {
		t.Fatal("quarantined content should be preserved for inspection")
	}
}

func TestOwnerTrustedRealTempDirIsNotAdmin(t *testing.T) {
	// A temp dir created by the (non-elevated) test user is not admin-owned.
	if IsElevatedForTest() {
		t.Skip("elevated: temp dir may be admin-owned")
	}
	ok, err := ownerTrustedWin(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("user-created dir reported as admin-owned")
	}
}

type cannotUndo struct{}

func (cannotUndo) Validate(*Entry) error { return nil }
func (cannotUndo) Revert(context.Context, Env, *Entry) error {
	return CannotUndo("gone for good: %d", 7)
}

func TestIrreversibleEntryIsReportedOnceAndNotRetried(t *testing.T) {
	Register("test-cannot-undo", cannotUndo{})
	st, reg := newStore(t)
	ctx := context.Background()
	ss := st.Begin("mixed")
	if _, err := SetRegistry(ctx, ss, reg, "HKCU", testPath, "V", core.Dword(1)); err != nil {
		t.Fatal(err)
	}
	if err := ss.Do(ctx, "test-cannot-undo", "x", 1, 2, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.Load(ss.ID)
	if err != nil {
		t.Fatal(err)
	}
	res := loaded.Rollback(ctx)
	if len(res) != 2 || res[0].OK || !res[0].NotReversible || res[0].Error != "gone for good: 7" || !res[1].OK {
		t.Fatalf("results = %+v", res)
	}
	again, _ := st.Load(ss.ID)
	if again.Pending() != 0 || again.Entries[1].State != NotReversible || again.Entries[1].Error == "" {
		t.Fatalf("entry = %+v, pending %d", again.Entries[1], again.Pending())
	}
	if r := again.Rollback(ctx); len(r) != 0 {
		t.Fatalf("second rollback retried %+v", r)
	}
}

type ctxHandler struct{ err *error }

func (ctxHandler) Validate(*Entry) error { return nil }
func (h ctxHandler) Revert(ctx context.Context, _ Env, _ *Entry) error {
	*h.err = ctx.Err()
	return ctx.Err()
}

func TestCtrlCDuringApplyStillReverts(t *testing.T) {
	var seen error
	Register("test-ctx", ctxHandler{&seen})
	st, _ := newStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	ss := st.Begin("interrupted")
	err := ss.Do(ctx, "test-ctx", "x", 1, 2, func() error { cancel(); return ctx.Err() })
	if !errors.Is(err, context.Canceled) || seen != nil || ss.Entries[0].State != Reverted {
		t.Fatalf("err=%v revert ctx err=%v state=%s", err, seen, ss.Entries[0].State)
	}
}

// Session ids of the same second differ only in random digits. --all and
// --last must still go back in the real order, or the oldest value is lost.
func TestSessionsOfOneSecondKeepTheirOrder(t *testing.T) {
	st, reg := newStore(t)
	ctx := context.Background()
	for i := uint32(1); i <= 8; i++ {
		ss := st.Begin("test")
		ss.ID = "20261222-120000-" + string("73519f0c"[i-1])
		ss.path = filepath.Join(st.Dir, ss.ID+".json")
		ss.Created = time.Date(2026, 12, 22, 12, 0, 0, int(i)*1e6, time.UTC)
		if _, err := SetRegistry(ctx, ss, reg, "HKCU", testPath, "Value", core.Dword(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(st.Dir, "20261222-110000-aaaaaa.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	all, err := st.Sessions()
	if err != nil || len(all) != 8 || len(st.Unreadable) != 1 {
		t.Fatalf("%d sessions, unreadable %v, %v", len(all), st.Unreadable, err)
	}
	for i, ss := range all {
		ss.Rollback(ctx)
		want := core.Dword(uint32(7 - i))
		if i == 7 {
			want = core.Absent()
		}
		if v, _ := reg.Get("HKCU", testPath, "Value"); !v.Equal(want) {
			t.Fatalf("after %d rollbacks: %v, want %v", i+1, v, want)
		}
	}
}
