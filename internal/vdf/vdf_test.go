package vdf

import (
	"errors"
	"strings"
	"testing"
)

const libraryFolders = `"libraryfolders"
{
	"0"
	{
		"path"		"C:\\Program Files (x86)\\Steam"
		"label"		""
		"apps"
		{
			"228980"		"423525410"
		}
	}
	"1"
	{
		"path"		"D:\\SteamLibrary"
		"apps"
		{
			"730"		"38458243072"
		}
	}
}
`

func TestParseLibraryFolders(t *testing.T) {
	root, err := ParseString(libraryFolders)
	if err != nil {
		t.Fatal(err)
	}
	lf := root.Get("LibraryFolders") // case-insensitive
	if lf == nil || len(lf.Objects()) != 2 {
		t.Fatalf("library folders not parsed: %+v", lf)
	}
	if got := lf.String("1", "path"); got != `D:\SteamLibrary` {
		t.Fatalf("escaped path = %q", got)
	}
	if lf.Path("1", "apps", "730") == nil {
		t.Fatal("app 730 not found")
	}
}

func TestRoundTripPreservesOrderAndEscapes(t *testing.T) {
	src := "\uFEFF// comment\n\"video.cfg\"\n{\n\t\"setting.defaultres\"\t\t\"1024\"\n\t\"a\" \"q\\\"uote\"\n\tunquoted value\n}\n"
	root, err := ParseString(src)
	if err != nil {
		t.Fatal(err)
	}
	if root.String("video.cfg", "a") != `q"uote` || root.String("video.cfg", "unquoted") != "value" {
		t.Fatalf("values wrong: %q", Marshal(root))
	}
	out := Marshal(root)
	again, err := ParseString(out)
	if err != nil {
		t.Fatal(err)
	}
	if Marshal(again) != out {
		t.Fatal("marshal is not stable")
	}
	if !strings.Contains(out, `"setting.defaultres"`) || strings.Index(out, "defaultres") > strings.Index(out, `"a"`) {
		t.Fatalf("order not preserved:\n%s", out)
	}
}

func TestSetEnsureDelete(t *testing.T) {
	root := &Node{IsObject: true}
	apps := root.Ensure("UserLocalConfigStore").Ensure("Software").Ensure("Valve").Ensure("Steam").Ensure("apps")
	apps.Ensure("730").Set("LaunchOptions", "-novid")
	if got := root.String("userlocalconfigstore", "software", "valve", "steam", "apps", "730", "launchoptions"); got != "-novid" {
		t.Fatalf("got %q", got)
	}
	apps.Get("730").Set("LaunchOptions", "+fps_max 0")
	apps.Get("730").Delete("launchoptions")
	if apps.Get("730").Get("LaunchOptions") != nil {
		t.Fatal("delete failed")
	}
}

func TestSyntaxErrors(t *testing.T) {
	for _, bad := range []string{
		`"a" { "b" "c"`,       // missing }
		`"a" "b" }`,           // stray }
		`"a" { "b" "unterm }`, // unterminated string
		`{ "a" "b" }`,         // object without key
		`"lonely"`,            // key without value
	} {
		if _, err := ParseString(bad); !errors.Is(err, ErrSyntax) {
			t.Errorf("%q: expected syntax error, got %v", bad, err)
		}
	}
}

func TestConditionalsSkipped(t *testing.T) {
	root, err := ParseString(`"k" { "a" "1" [$WIN32] "b" "2" }`)
	if err != nil || root.String("k", "b") != "2" {
		t.Fatalf("conditional handling: %v %v", err, root)
	}
}
