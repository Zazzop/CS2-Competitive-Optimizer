package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestDecodeConsoleUTF16(t *testing.T) {
	s := "Windows Kaynak Koruması bütünlük ihlali bulmadı."
	u := utf16.Encode([]rune(s))
	b := []byte{0xFF, 0xFE}
	for _, r := range u {
		b = append(b, byte(r), byte(r>>8))
	}
	if got := string(DecodeConsole(b)); got != s {
		t.Fatalf("BOM UTF-16: got %q", got)
	}
	if got := string(DecodeConsole(b[2:])); got != s {
		t.Fatalf("BOM-less UTF-16: got %q", got)
	}
	plain := []byte("plain utf-8 çğış")
	if got := DecodeConsole(plain); string(got) != string(plain) {
		t.Fatalf("UTF-8 must pass through, got %q", got)
	}
}

func TestDecodeJSONListWrapsSingleObject(t *testing.T) {
	type row struct{ Name string }
	var rows []row
	if err := DecodeJSONList([]byte("\xef\xbb\xbf{\"Name\":\"a\"}"), &rows); err != nil || len(rows) != 1 || rows[0].Name != "a" {
		t.Fatalf("single object: %v %v", rows, err)
	}
	rows = nil
	if err := DecodeJSONList([]byte(`[{"Name":"a"},{"Name":"b"}]`), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("array: %v %v", rows, err)
	}
	rows = nil
	if err := DecodeJSONList([]byte("  "), &rows); err != nil || rows != nil {
		t.Fatalf("empty: %v %v", rows, err)
	}
	if err := DecodeJSONList([]byte("not json"), &rows); err == nil {
		t.Fatal("garbage must error")
	}
}

func TestFakeRunnerPowerShellMatching(t *testing.T) {
	f := &FakeRunner{Responses: map[string]FakeResponse{
		"ps:Get-NetAdapter": {Out: `{"Name":"Ethernet"}`},
		"ping -n 1 *":       {Out: "ok"},
	}}
	var out []struct{ Name string }
	if err := PowerShellJSON(context.Background(), f, "Get-NetAdapter | Select Name", &out); err != nil || out[0].Name != "Ethernet" {
		t.Fatalf("ps fake: %v %v", out, err)
	}
	if b, err := f.Run(context.Background(), "ping", "-n", "1", "1.1.1.1"); err != nil || string(b) != "ok" {
		t.Fatalf("wildcard fake: %q %v", b, err)
	}
	if _, err := f.Run(context.Background(), "unknown"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing response must look like a missing dependency, got %v", err)
	}
	if !strings.HasPrefix(f.Calls[0], "ps:") {
		t.Fatalf("calls not recorded: %v", f.Calls)
	}
}

func TestExecRunnerMissingExecutable(t *testing.T) {
	_, err := ExecRunner{}.Run(context.Background(), "definitely-not-installed-cs2opt.exe")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestRegValueEqualAndString(t *testing.T) {
	if !Dword(1).Equal(Dword(1)) || Dword(1).Equal(Dword(2)) || Dword(1).Equal(String("1")) {
		t.Fatal("Equal broken")
	}
	if !Absent().Equal(RegValue{}) || Absent().String() != "(absent)" {
		t.Fatal("absent handling broken")
	}
}

func TestFakeRegistrySubkeysValues(t *testing.T) {
	r := NewFakeRegistry()
	_ = r.Set("HKCU", `A\B\C`, "x", Dword(1))
	_ = r.Set("HKCU", `A\B`, "y", Dword(1))
	sk, _ := r.Subkeys("HKCU", `A`)
	if len(sk) != 1 || sk[0] != "B" {
		t.Fatalf("subkeys = %v", sk)
	}
	vals, _ := r.Values("HKCU", `A\B`)
	if len(vals) != 1 || vals[0] != "Y" {
		t.Fatalf("values = %v", vals)
	}
}

func TestEncodePSRoundTrip(t *testing.T) {
	if decodePS(EncodePS("Get-Date; 'ç'")) != "Get-Date; 'ç'" {
		t.Fatal("encode/decode mismatch")
	}
}

func TestTimeoutOf(t *testing.T) {
	bg := context.Background()
	if d := TimeoutOf(bg, TimeoutDefault); d != time.Minute {
		t.Errorf("default = %s", d)
	}
	ctx, cancel := context.WithCancel(WithTimeout(bg, TimeoutRepair))
	defer cancel()
	if d := TimeoutOf(context.WithoutCancel(ctx), TimeoutDefault); d != 4*time.Hour {
		t.Errorf("limit lost in derived contexts: %s", d)
	}
	if d := TimeoutOf(WithTimeout(ctx, 0), TimeoutDefault); d != 0 {
		t.Errorf("0 must mean no limit, got %s", d)
	}
}
