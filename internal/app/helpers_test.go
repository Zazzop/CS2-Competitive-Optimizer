package app

import "os"

func writeFile(p string) error { return os.WriteFile(p, []byte("x"), 0o644) }

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
