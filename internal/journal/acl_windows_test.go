package journal

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Zazzop/cs2opt/internal/core"
)

// Every elevated start sets the access rights of the journal folder again.
// Sessions and file backups of earlier starts must stay readable, and those
// that older versions locked must become readable again.
func TestElevatedOpenKeepsSessionsReadable(t *testing.T) {
	if !core.IsElevated() {
		t.Skip("needs administrator rights")
	}
	run := core.ExecRunner{}
	dir := filepath.Join(t.TempDir(), "state", "journal")
	reg := core.NewFakeRegistry()
	open := func() *Store {
		st, err := Open(dir, Env{Run: run, Reg: reg}, true)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	ss := open().Begin("test")
	if _, err := SetRegistry(context.Background(), ss, reg, "HKCU", testPath, "Value", core.Dword(1)); err != nil {
		t.Fatal(err)
	}
	blobs, err := ss.BlobDir()
	if err != nil {
		t.Fatal(err)
	}
	blob := filepath.Join(blobs, "x")
	if err := os.WriteFile(blob, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		st := open()
		all, err := st.Sessions()
		if err != nil || len(all) != 1 || len(st.Unreadable) != 0 {
			t.Fatalf("%s: %d sessions, unreadable %v, %v", when, len(all), st.Unreadable, err)
		}
		if _, err := os.ReadFile(blob); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
	}
	check("second start")
	// What versions up to 1.0.0 did on every start.
	if _, err := run.Run(context.Background(), "icacls.exe", filepath.Dir(dir), "/inheritance:r",
		"/grant:r", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-18:(OI)(CI)F", "/T", "/C", "/Q"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(blob); err == nil {
		t.Error("the old command did not lock the files here, so this test proves nothing")
	}
	check("start after an old version")
}
