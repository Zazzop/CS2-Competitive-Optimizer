# Changelog

## Unreleased

- `cs2 integrity` reports about 40 commands that no longer work in CS2, with their replacement. It includes the crosshair commands replaced in September 2026 and looks inside binds and exec'd files.
- `pro apply low-latency` writes Reflex "On + Boost" only on NVIDIA GPUs. AMD gets Anti-Lag 2 "On", because CS2 documents the boost value as NVIDIA-only.
- Launch-option texts corrected for `+cl_interp`, `+cl_interp_ratio`, `+cl_updaterate`, `+cl_cmdrate` and `+rate`.
- `rollback --last` no longer gets stuck. An entry that cannot be undone (deleted temp files, a restore point, a Winsock reset) is explained once and then closed. Before, it stayed on the list forever, `rollback --last` kept picking the same session and never reached older ones. `optimize --apply` always hit this, because it creates a restore point first.
- Ctrl+C in the middle of a change now also undoes the half-made change right away, instead of leaving it for a later `rollback`.
- `windows cleanup` refuses to clean `%TEMP%` when it points to a drive root, the user profile, Windows or a program folder.
- `--json` prints exactly one JSON document. Before, `--apply --json` printed nothing for many commands and `optimize --json` printed several documents in a row.
- GitHub runs gofmt, vet, the unit tests and a build on Windows for every change.

## 1.0.0 — 2026-12-18

First release.

### Core
- Single standalone Go executable (`golang.org/x/sys` is the only dependency). Works in CMD, PowerShell and Windows Terminal. ANSI colours and UTF-8 output.
- Command router, interactive 13-item menu, `--json`, `--out .json|.csv`, structured JSON logs, user config, exit codes 0–4.
- Safety gate: preview by default, `--apply` + administrator + confirmation to change anything.
- Rollback journal: the journal is written before each change, so interrupted operations stay recoverable. It lives in an admin-only folder (well-known-SID ACL). Restore uses allowlists and a denylist of hard-rule registry values, file backups are SHA-256 verified, and a tampered journal is rejected.
- HKCU redirection to the desktop user when elevated with a different administrator account.
- PowerShell 5.1 module-path fix when started from PowerShell 7. Locale-independent: no localized text parsing.

### Modules
- **CS2:**
  - install/library/user detection
  - launch-option evidence catalog and cleanup
  - video settings analysis
  - profiles: low latency, max FPS, stable frametime, balanced, custom
  - autoexec
  - config integrity
  - Game State Integration install and live monitor
- **Benchmark:** PresentMon 2.6.1 (hash-pinned) timed and manual capture, CapFrameX-compatible statistics (Avg/P1/P0.1/1% low), telemetry, compare with noise threshold, import/export.
- **GPU:**
  - telemetry
  - driver check
  - shader cache
  - efficiency-profile undervolt assistant with a stability monitor, plus a guided Afterburner V/F workflow
  - V/F sampling
  - HAGS, Game Mode, windowed optimization, hybrid GPU preference
  - NVIDIA profile guidance
- **Power:** plan analysis and opt-in switching, with Modern Standby awareness.
- **Hardware / display:** CPU (X3D, dual-CCD), GPU (hybrid), RAM (DDR4/5, channels, XMP heuristic), board, monitor refresh/DPI/DDC-CI.
- **Network:**
  - SDR relay latency, server plotter, live graph, native traceroute/pathping
  - bufferbloat grading
  - DNS test/set
  - WARP comparison
  - server blocker with Steam-CM-IP protection
  - NIC tuning, network reset
- **Windows:**
  - 32-entry graded tweak catalog and placebo reset
  - debloat, cleanup
  - restore points, SFC/DISM
  - ghost devices, chipset, Windows Update policies
- **System:** startup, scheduled tasks, services, processes (priority/affinity), USB topology and power, raw-input mouse test.
- **Overview:** `scan`, `recommend`, `health`, `report`, `optimize`, `rollback`.

### Known limitations
See [docs/TEST_RESULTS.md](docs/TEST_RESULTS.md) §3–4: PresentMon capture, GeForce efficiency profiles and in-match checks have not yet been run on real gaming hardware.
