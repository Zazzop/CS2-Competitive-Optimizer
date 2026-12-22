# Architecture

## Language choice: Go

| Criterion | Go | Rust |
|---|---|---|
| Single static `.exe`, no runtime | ✅ | ✅ |
| Windows API access | `golang.org/x/sys/windows` (official) | `windows-rs` |
| Build speed, iteration | Seconds | Minutes |
| Standard library coverage (HTTP, JSON, CSV, flags, slog, net) | Everything needed | Needs crates |
| Test tooling | `go test` built in | `cargo test` built in |

Go was chosen because it builds one dependency-light binary (`golang.org/x/sys` is the only third-party module) and its standard library covers HTTP, JSON, CSV and logging. Neither Python nor Node is needed on the target machine. The memory safety that Rust adds matters little for an admin tool that mostly orchestrates OS APIs.

## Layout

```
cmd/cs2opt/            entry point: console init, global flags, wiring, exit codes
internal/
  core/                Runner (exec) + Registry abstractions with real & fake impls,
                       console UI (colours, tables, spinner, progress, confirm),
                       paths, config, structured logging, elevation, process list
  cli/                 command framework: routing, help, Gate (preview/apply/confirm),
                       Emit/Export (JSON/CSV), interactive menu, test context
  journal/             backup & rollback engine (journal-before-change, allowlists)
  advice/              Finding/Check vocabulary; scan/recommend aggregation & ranking
  app/                 wires modules; scan, recommend, health, report, optimize, rollback
  vdf/                 Valve KeyValues parser/writer (order-preserving)
  steam/               Steam/library/CS2/user discovery
  cs2/                 launch options, video settings, profiles, autoexec, GSI, integrity
  bench/               PresentMon capture, frame statistics, telemetry, sessions, compare
  gpu/                 GPU telemetry, driver check, shader cache, undervolt assistant, V/F, HAGS
  power/               power plan analysis & opt-in switching
  hw/                  hardware detection (CPU, GPU, RAM/XMP, board, OS)
  display/             monitor/refresh/scaling analysis ("ZOWIE Monitor")
  netx/                ping, SDR servers & plotter, route, bufferbloat, DNS, WARP,
                       server blocker, NIC tuning, network reset
  win/                 tweaks catalog, debloat, cleanup, restore points, SFC/DISM,
                       ghost devices, chipset, Windows Update settings
  system/              startup, scheduled tasks, services, processes, USB, mouse test
docs/                  user and research documentation
```

## Command model

```
cs2opt <group> [sub] [flags]       one command, scriptable
cs2opt                             interactive numbered menu (same commands)
```

Global flags are accepted anywhere: `--json`, `--out FILE.json|.csv`, `--apply`, `--yes`, `--no-color`, `--verbose`, `--quiet`.

Exit codes: 0 ok, 1 error, 2 usage, 3 needs administrator, 4 cancelled.

Human output goes to stdout. Status lines go to stderr. With `--json`, stdout carries only JSON, so the tool composes with `jq` and PowerShell `ConvertFrom-Json`.

## Change pipeline

```
analyse (read-only) ──► Plan{changes: target, from, to}
                         │
                  c.Gate(plan)
   no --apply ──► print preview, exit 0 (nothing changed)
   not admin  ──► ErrNeedAdmin (exit 3)
   no confirm ──► ErrCancelled (exit 4)
                         │
                 journal.Session.Do(kind, before, after, apply)
                   1. append pending entry + fsync
                   2. apply
                   3. mark applied / revert-on-failure
```

Change kinds are pluggable: `journal.Register(kind, Handler{Validate, Revert})`. The built-in kinds are `registry` and `file`. Modules add `service`, `schtask`, `firewall`, `dns`, `nicprop`, `powerplan`, `nvclock`, `appx` and others. See [SAFETY_AND_ROLLBACK.md](SAFETY_AND_ROLLBACK.md).

## Analysis pipeline

Each module registers read-only `advice.Check`s. A check returns `Finding`s with a severity (ok/info/suggest/warning/critical), an evidence class (A–E) and the `Fix` command. `scan`, `recommend`, `health` and `report` run the checks. A failing or panicking check is recorded, never fatal. Slow checks (network probes, update search) are skipped with `--quick`. Checks run one after another; `Result.Timings` records how long each took (`scan --timings`).

## System access rules

- External programs run through `core.Runner`. Each call has a time limit: 60 seconds, unless the caller raises it with `core.WithTimeout`. PowerShell gets `-EncodedCommand`, UTF-8 output and `ConvertTo-Json`.
- Localized text output (netsh, schtasks, sfc, powercfg names) is **not** parsed. The one exception is `bcdedit /enum`, whose option names are not translated; an unknown value never causes a warning. The tool uses CIM/JSON, Win32 APIs, GUIDs and numeric values. The Windows display language can be anything; development ran on a Turkish-locale system.
- Registry access goes through `core.Registry`. When the elevated process runs as a different account than the desktop user, HKCU is redirected to `HKEY_USERS\<desktop user SID>`.
- No kernel drivers, no injection, no game-file edits.

## Data locations

| Path | Contents | Access |
|---|---|---|
| `%LOCALAPPDATA%\CS2Optimizer\config.json` | User configuration | user |
| `%LOCALAPPDATA%\CS2Optimizer\logs\` | JSON logs per day | user |
| `%LOCALAPPDATA%\CS2Optimizer\benchmarks\` | PresentMon CSV, summary, telemetry per session | user |
| `%LOCALAPPDATA%\CS2Optimizer\reports\` | `report` output (JSON + Markdown) | user |
| `%LOCALAPPDATA%\CS2Optimizer\tools\` | PresentMon (downloaded explicitly, hash-pinned) | user |
| `%ProgramData%\CS2Optimizer\journal\` | Rollback journal and file backups | Administrators + SYSTEM only |

`CS2OPT_HOME` overrides both roots (portable mode, tests).

## Testing strategy

- **Unit tests** use `cli.NewTestCtx`: a fake runner (canned outputs, records calls), a fake registry and temp directories. They never touch the real system.
- **Fixtures** (`testdata/`) were captured read-only from a real Windows 11 (Turkish locale) machine, plus Valve's live SDR config.
- **Integration tests** (`//go:build integration`) run read-only against the real machine: hardware detection, adapter discovery, DNS resolution, ICMP.
- **Safety tests:**
  - preview-by-default
  - admin requirement
  - refusal without confirmation
  - allowlist enforcement
  - tampered journal
  - interrupted operation
  - byte-exact file restore
  - backup integrity check
