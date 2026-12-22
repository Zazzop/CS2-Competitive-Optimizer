# CS2 Competitive Optimizer (`cs2opt`)

A Windows command-line toolkit for **measuring and safely optimizing a PC for competitive Counter-Strike 2**. It is a single standalone `.exe` with no runtime, no GUI and no kernel driver.

> **Measure first. Change one thing. Measure again. Roll back anything.**

The tool is built on three principles:

- **Evidence-ranked.** Every optimization carries a class: A proven, B hardware-dependent, C negligible, D possible regression, E experimental. Each class is backed by sources in [OPTIMIZATION_RESEARCH.md](docs/OPTIMIZATION_RESEARCH.md). Popular placebo tweaks are detected and explained, not applied.
- **Measured.** FPS numbers come only from real PresentMon captures of `cs2.exe`: Avg, P1, P0.1, 1% low average, frametime variance, spikes, CPU/GPU-bound share, frame-cap detection and PresentMode. Before/after comparison looks at how much whole runs differ and says plainly when there is no proven difference. Nothing is estimated or invented.
- **Safe.** Every change command is a **preview** unless you add `--apply`, and it asks before changing anything. Each change is journaled *before* it happens, so `cs2opt rollback --last --apply` undoes it. The tool does not inject into the game or touch game files, anti-cheat, VBS/HVCI, Defender or Windows Update. It keeps to Windows settings and the user config files CS2 itself writes. Valve and FACEIT do not certify such tools, so this is a design rule, not a guarantee ([SAFETY_AND_ROLLBACK.md](docs/SAFETY_AND_ROLLBACK.md)).

```
CS2 COMPETITIVE OPTIMIZER
Version: 1.0.0
System: Microsoft Windows 11 Pro (build 26100)
CPU: AMD Ryzen 7 5700X3D 8-Core Processor
GPU: NVIDIA GeForce RTX 3070
RAM: 32 GB DDR4-3600 (2 modules)

  [1] CS2 Optimization
  [2] FPS Benchmark
  [3] GPU & Performance
  [4] Network Optimization
  [5] Windows Optimization
  [6] System Control
  [7] Driver & Hardware Analysis
  [8] Pro Configurations
  [9] System Health Check
  [10] Optimization Recommendations
  [11] Before/After Comparison
  [12] Restore & Rollback
  [13] Export Reports
  [0] Exit
```

The banner is illustrative. The tool detects your own hardware, and nothing is hard-coded for any configuration.

## Download

**[Download cs2opt.exe](https://github.com/Zazzop/CS2-Competitive-Optimizer/releases/latest/download/cs2opt.exe)** (Windows 10/11 x64, no installation). All versions and SHA-256 hashes are on the [Releases page](https://github.com/Zazzop/CS2-Competitive-Optimizer/releases).

The executable is not code-signed, so SmartScreen may warn on first run. Verify the hash first; see [INSTALLATION.md](docs/INSTALLATION.md).

## Quick start

```powershell
cs2opt scan                                   # read-only analysis, no admin needed
cs2opt recommend                              # what to change, most important first
cs2opt tools fetch presentmon                 # explicit, SHA-256 pinned download
cs2opt benchmark run --runs 5 --label before  # admin terminal, CS2 running
cs2opt optimize --profile competitive         # preview of all steps
cs2opt optimize --profile competitive --apply # restore point, then one confirmation
cs2opt benchmark run --runs 5 --label after
cs2opt benchmark compare before after         # better, worse, or no proven difference
cs2opt rollback --last --apply                # if it is not better
```

`optimize` changes Windows only. Your CS2 launch options and video settings stay as they are unless you add `--cs2-settings`, and it never switches the power plan.

Running `cs2opt` with no arguments opens the interactive menu. `--json` and `--out file.csv|json` work on every command.

## Modules

| Area | Commands |
|---|---|
| **CS2** | Install/Steam library detection; launch-option analysis (useful / deprecated / redundant / harmful) and cleanup; `cs2_video.txt` analysis; competitive profiles (low latency, max FPS, stable frametime, balanced, custom); autoexec (fps cap, HUD telemetry); config integrity; official Game State Integration with a live event monitor |
| **Benchmark** | PresentMon timed and manual sessions; telemetry (CPU/GPU util, clocks, temperatures, VRAM, RAM); compare; CSV/JSON export; import of existing captures |
| **GPU & performance** | Telemetry; driver check against the latest; shader cache; undervolt assistant (documented clock and power efficiency profiles plus a guided Afterburner V/F workflow); V/F monitoring; HAGS; Game Mode; windowed-game optimization; hybrid-GPU preference; NVIDIA profile guidance; power plans (opt-in) |
| **Display** ("ZOWIE Monitor") | Refresh rate vs monitor maximum; supported modes; DPI scaling; monitor model; read-only DDC/CI probe; honest limits on GPU scaling and OSD |
| **Network** | ICMP latency, jitter and loss to Valve SDR relays; server plotter; live latency graphs; native traceroute and pathping; Waveform-style bufferbloat test; DNS test and set; Cloudflare WARP comparison; server blocker (exact relay IPs only, never Steam login servers); NIC tuning; network reset |
| **Windows** | 29-entry evidence-graded tweak catalog; placebo reset; debloat (per-user, protected list); cleanup; restore points; SFC/DISM; ghost devices; chipset drivers; Windows Update policies; read-only checks of FACEIT prerequisites, Secure Boot certificates, boot clock options and Windows support dates |
| **System control** | Startup apps; scheduled tasks; services (with a never-touch list); processes (CPU/GPU/RAM/IO, priority and affinity); USB topology and power; mouse report-rate test |
| **Overview** | `scan`, `recommend`, `health`, `report` (JSON and Markdown), `optimize`, `rollback` |

## Documentation

| Document | Contents |
|---|---|
| [INSTALLATION.md](docs/INSTALLATION.md) | Requirements, prebuilt exe, building from source, uninstalling |
| [USAGE.md](docs/USAGE.md) | Workflow, flags, examples, full command reference |
| [ARCHITECTURE.md](docs/ARCHITECTURE.md) | Language choice, layout, change and analysis pipelines |
| [BENCHMARK_METHODOLOGY.md](docs/BENCHMARK_METHODOLOGY.md) | PresentMon, formulas, telemetry, reproducible procedure |
| [OPTIMIZATION_RESEARCH.md](docs/OPTIMIZATION_RESEARCH.md) | Evidence and classification for every optimization, with sources |
| [SAFETY_AND_ROLLBACK.md](docs/SAFETY_AND_ROLLBACK.md) | Preview/confirm/journal model, allowlists, anti-cheat rules |
| [TEST_RESULTS.md](docs/TEST_RESULTS.md) | What was tested, on what, and what still needs real hardware or a match |
| [CHANGELOG.md](CHANGELOG.md) | Versions |
| [docs/research/](docs/research/) | Full research reports (GPU/Windows performance, network, Windows systems) |
| [docs/examples/](docs/examples/) | Example benchmark import/compare output (synthetic data, clearly labelled) |

## Honest limits

- No FPS gain is promised. The tool measures your system and tells you which changes have evidence behind them; your benchmark decides.
- The GPU voltage/frequency curve and voltage readings are not reachable through documented NVIDIA interfaces on GeForce. The tool offers a guided workflow instead.
- CPU temperature needs a kernel driver, which this tool does not ship.
- Monitor OSD settings such as DyAc, and mouse polling rate, are hardware or firmware settings. The tool reports and measures them; it does not change them.
- Network changes (DNS, WARP, blocker) do not lower the ping of an established CS2 connection unless the route itself changes. Verify with `net_print_sdr_ping_times` in the CS2 console.

## Build

```powershell
.\build.ps1                # go vet + tests + build → bin\cs2opt.exe
```

Requires Go 1.26+ (minimum of `golang.org/x/sys`). The only dependency is `golang.org/x/sys`.
