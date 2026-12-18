package core

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// Version is stamped at build time with -ldflags "-X .../core.Version=x".
var Version = "1.0.0"

// OpenLog creates a structured JSON logger writing to Data\logs\cs2opt-DATE.log.
// If the log cannot be opened, logging is discarded (never fatal).
func OpenLog(p Paths, verbose bool) (*slog.Logger, func()) {
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	dir := filepath.Join(p.Data, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return slog.New(slog.NewTextHandler(io.Discard, nil)), func() {}
	}
	f, err := os.OpenFile(filepath.Join(dir, "cs2opt-"+time.Now().Format("2006-01-02")+".log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return slog.New(slog.NewTextHandler(io.Discard, nil)), func() {}
	}
	return slog.New(slog.NewJSONHandler(f, &slog.HandlerOptions{Level: level})), func() { f.Close() }
}

// Config is the user-editable configuration (Data\config.json).
type Config struct {
	// PresentMonPath overrides PresentMon discovery.
	PresentMonPath string `json:"presentMonPath,omitempty"`
	// BenchmarkSeconds is the default capture duration.
	BenchmarkSeconds int `json:"benchmarkSeconds"`
	// PingCount is the default number of probes per target.
	PingCount int `json:"pingCount"`
	// PingTargets are extra hosts always included in network analysis.
	PingTargets []string `json:"pingTargets"`
	// PreferredPOPs are Valve SDR POP codes (e.g. "fra","ams") to focus on.
	PreferredPOPs []string `json:"preferredPops"`
	// SteamPath overrides Steam discovery.
	SteamPath string `json:"steamPath,omitempty"`
}

// DefaultConfig returns built-in defaults.
func DefaultConfig() Config {
	return Config{
		BenchmarkSeconds: 60,
		PingCount:        20,
		PingTargets:      []string{"1.1.1.1", "8.8.8.8"},
	}
}

// LoadConfig reads Data\config.json, writing defaults if missing. A corrupt
// file is reported and defaults are used (the file is left untouched).
func LoadConfig(p Paths) (Config, string, error) {
	cfg := DefaultConfig()
	path := filepath.Join(p.Data, "config.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(p.Data, 0o755); mkErr == nil {
			_ = WriteJSONFile(path, cfg)
		}
		return cfg, path, nil
	}
	if err != nil {
		return cfg, path, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return DefaultConfig(), path, err
	}
	if cfg.BenchmarkSeconds <= 0 {
		cfg.BenchmarkSeconds = 60
	}
	if cfg.PingCount <= 0 {
		cfg.PingCount = 20
	}
	return cfg, path, nil
}
