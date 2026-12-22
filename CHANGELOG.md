# Changelog

## Unreleased

### Changed behaviour
- `optimize` no longer touches CS2's own settings. Launch options and video settings are only changed with the new `--cs2-settings`. The power plan was never part of it; a test now makes sure of that.
- `cs2 launch set --clean` keeps `-noreflex` and `-noantilag`. Both are now rated neutral, with the evidence for and against. When `-noreflex` is set, the video advice does not push Reflex and points to the driver's Low Latency Mode instead.
- `benchmark compare` compares sets of runs by label (`benchmark compare before after`) and answers better, worse, or no proven difference. The range comes from how much whole runs differ, not from the frames inside one run. With fewer than 3 runs per side it gives no verdict. The JSON has new fields per metric; `noisePct` is gone. Old sessions can still be read.
- `benchmark run` waits for Enter between runs, or for `--gap` seconds. It allows up to 10 runs and starts recording after 10 seconds instead of 5.
- `power set --plan high|ultimate` is refused on X3D CPUs with two core groups, unless you add `--force`.
- Three tweaks are no longer offered, because nothing shows that they help CS2: `power-throttling-off`, `mmcss-system-responsiveness-10` and `global-timer-resolution-requests`. The two Compatibility Appraiser tasks stay on, because Windows Update needs them to offer the next Windows version. Changes made by older versions can still be rolled back.
- `benchmark` as administrator no longer starts a PresentMon found on `PATH` unless its hash is the known one.

### New
- `scan --timings` shows how long each check took.
- `scan` warns, as administrator, when a debugging clock option such as `useplatformclock` is set at boot. It only reads.
- `windows analyze` and `scan` show whether Windows has installed the new Secure Boot certificates of 2023.
- `hardware analyze` and `scan` know which Windows versions still get updates, and FACEIT's rule for Windows 10.
- X3D detection covers the current models with one and two core groups. An X3D model it does not know is reported as unknown.
- `system mousetest` says what is known about polling rates of 2000 Hz and more, and how to measure it.

### Fixed
- **`rollback` could not read its own backups.** Every start as administrator reset the access rights of the backup folder in a way that left the existing files with no access for anyone. From the next start on, older sessions were skipped without a word and `rollback` said there was nothing to undo. The rights are now inherited from the folder, and backups that an older version locked are readable again after one start as administrator.
- Every external program has a time limit (60 seconds for reading, longer for changes, SFC and DISM). A stuck Windows service no longer freezes the tool.
- `rollback --all` undoes sessions of the same second in the right order.
- `rollback` without administrator rights says that it needs them. Before, it said there was nothing to undo.
- An app removal that was cut off is no longer booked as undone when Windows finished it anyway.
- `rollback` names session files it cannot read instead of skipping them silently.
- The network check in `scan` starts PowerShell once instead of up to six times.
- `fps_max`, launch-option, video, HAGS, power-plan and pro-player texts carry measured numbers with their source, or say that there are none. NVIDIA texts name the NVIDIA App, which replaced the Control Panel in May 2026. The driver advice looks at the security fixes in NVIDIA bulletin 5861 (September 2026) instead of the version number alone.
- GitHub now also runs `optimize`, `rollback`, a scheduled-task change, `scan` and `benchmark compare` for real on a throwaway Windows machine.

### Earlier in this version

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
