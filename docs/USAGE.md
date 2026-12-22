# Usage

```
cs2opt                                interactive numbered menu
cs2opt <group> [subcommand] [flags]   direct command (scriptable)
cs2opt help [group]                   command list
cs2opt <command> --help               flags of one command
```

## Recommended workflow

```powershell
# 1. Look (no admin needed, changes nothing)
cs2opt scan
cs2opt recommend

# 2. Measure a baseline (admin terminal, CS2 running on a practice map)
cs2opt tools fetch presentmon
cs2opt benchmark run --runs 5 --duration 60 --label before

# 3. Preview, then apply ONE change set
cs2opt optimize --profile competitive            # preview of every step
cs2opt optimize --profile competitive --apply    # restore point + confirm once
# CS2's own launch options and video settings are only touched with --cs2-settings

# 4. Measure again and compare
cs2opt benchmark run --runs 5 --duration 60 --label after
cs2opt benchmark compare before after

# 5. Not better? Undo it
cs2opt rollback --last --apply
```

## Global flags

| Flag | Effect |
|---|---|
| `--apply` | Perform changes. Without it, every change command only prints its plan. |
| `--yes`, `-y` | Answer "yes" to the confirmation (still requires `--apply` and admin). |
| `--json` | JSON result on stdout; status messages go to stderr. |
| `--out FILE.json` / `--out FILE.csv` | Export the result to a file. |
| `--no-color` | Plain output (also honours `NO_COLOR`; automatic when redirected). |
| `--verbose`, `-v` / `--quiet`, `-q` | More logging / less output. |

Exit codes: `0` ok · `1` error · `2` usage · `3` administrator required · `4` cancelled.

## Examples by task

### CS2 settings

```powershell
cs2opt cs2 detect                                   # Steam, libraries, CS2, users, config files
cs2opt cs2 launch analyze                           # classify your launch options
cs2opt cs2 launch set --clean --apply               # drop deprecated/harmful ones (Steam closed)
cs2opt cs2 video analyze --profile low-latency      # your cs2_video.txt vs a profile
cs2opt pro list
cs2opt pro show low-latency
cs2opt pro apply low-latency --res 1024x768 --aspect 4:3 --apply   # CS2 closed
cs2opt pro apply stable-frametime --fps-cap 300 --apply
cs2opt pro new myprofile --from balanced           # custom profile (edit the JSON it prints)
cs2opt cs2 autoexec --telemetry --apply             # HUD frametime/ping/loss telemetry
cs2opt cs2 integrity                                # corrupt/foreign/read-only files, obsolete commands
cs2opt cs2 gsi install --apply                      # official Game State Integration
cs2opt cs2 gsi monitor                              # live match/round/bomb/player events
```

### Benchmark

```powershell
cs2opt benchmark run --runs 5 --label before  # waits for Enter between runs
cs2opt benchmark run --runs 5 --gap 20 --label after   # or waits 20 seconds
cs2opt benchmark start --label deathmatch     # manual session …
cs2opt benchmark stop                         # … analysed on stop
cs2opt benchmark list
cs2opt benchmark show <id>
cs2opt benchmark compare before after         # labels, group ids or single run ids
cs2opt benchmark export <id> --to D:\bench
cs2opt benchmark import capture.csv          # analyse an existing PresentMon CSV
```

### GPU & performance

```powershell
cs2opt gpu analyze
cs2opt gpu telemetry --interval 1s --duration 60s --out gpu.csv
cs2opt gpu driver
cs2opt gpu undervolt --recommend            # efficiency profiles from measured telemetry
cs2opt gpu undervolt --guide                # manual MSI Afterburner V/F curve workflow
cs2opt gpu vf --duration 120s
cs2opt gpu shadercache                      # sizes; --clear only for troubleshooting
cs2opt power show
cs2opt power set --plan high --apply        # opt-in; no measured CS2 gain on desktops
```

### Network

```powershell
cs2opt network analyze
cs2opt network servers                      # every Valve SDR POP with latency/loss/jitter
cs2opt network ping --pop fra,ams --count 100 --out ping.csv
cs2opt network plot --targets gateway,pop:fra --duration 5m
cs2opt network route pop:fra --pathping
cs2opt network bufferbloat                  # uses up to --max-mb of data, asks first
cs2opt network dns test
cs2opt network warp --compare --pop fra
cs2opt network blocker list
cs2opt network blocker block --pop sgp,hkg --apply     # experimental (class E)
cs2opt network blocker unblock --all --apply
cs2opt network nic
cs2opt network nic tune --profile latency --apply
```

In CS2, open the console and run `net_print_sdr_ping_times`: it shows the game's own measurement of every relay and the route it picked.

### Windows & system

```powershell
cs2opt windows analyze
cs2opt windows tweaks list --details
cs2opt windows tweaks apply --profile safe --class A,B --apply
cs2opt windows tweaks defaults --placebo --apply       # undo placebo tweaks other tools set
cs2opt windows cleanup                                  # size report; add --apply to delete
cs2opt windows restorepoint create --apply
cs2opt windows repair --sfc --apply
cs2opt windows devices                                  # ghost devices
cs2opt windows chipset
cs2opt windows update
cs2opt system startup
cs2opt system services --recommended
cs2opt system tasks --recommended
cs2opt system processes --name cs2.exe --watch
cs2opt system usb
cs2opt system mousetest --seconds 10
```

Notes:

- `windows tweaks apply` no longer offers `power-throttling-off`, `mmcss-system-responsiveness-10` and `global-timer-resolution-requests`. If an older version set them, `rollback` still works, and `windows tweaks defaults --placebo` puts the Windows defaults back.
- `system tasks` leaves the two Compatibility Appraiser tasks on, because Windows Update uses them to offer the next Windows version. If one is off: `cs2opt system tasks --enable "<path>" --apply`.
- `power set --plan high` and `ultimate` are refused on X3D CPUs with two core groups, which need the Balanced plan. `--force` overrides this.
- Keyboard functions such as Snap Tap: since August 2024 Valve can kick players on its official servers for automated movement, and binds with more than one movement or attack action do not work ([report with Valve's text](https://gamingonlinux.com/2024/08/valve-bans-keyboard-automation-in-counter-strike-2-update)). Turn the function off before you join. cs2opt does not detect it.

### Reports and rollback

```powershell
cs2opt scan --timings               # also shows how long each check took
cs2opt health
cs2opt report                       # JSON + Markdown into %LOCALAPPDATA%\CS2Optimizer\reports
cs2opt scan --json > scan.json
cs2opt recommend --out recs.csv
cs2opt rollback                     # list sessions
cs2opt rollback list --detail
cs2opt rollback --last --apply
cs2opt rollback <session-id> --apply
cs2opt rollback --all --apply
```

## Time limits

Every external program (PowerShell, nvidia-smi, DISM and so on) has a time limit, so a stuck Windows service cannot freeze cs2opt. Reading takes at most 60 seconds, or 3 minutes for large queries. Changes get 10 minutes, the Windows Update search 30 minutes and SFC/DISM 4 hours. When a limit is reached, the message names the program.

## Configuration

`%LOCALAPPDATA%\CS2Optimizer\config.json` is created on first run:

```json
{
  "benchmarkSeconds": 60,
  "pingCount": 20,
  "pingTargets": ["1.1.1.1", "8.8.8.8"],
  "preferredPops": [],
  "presentMonPath": "",
  "steamPath": ""
}
```

`CS2OPT_HOME=<dir>` moves all data into one folder (portable mode).

## Command reference

Every command is listed below. Run `cs2opt <command> --help` for its flags.

### Top level

| Command | Description | Changes system |
|---|---|---|
| `cs2opt scan` | Run every read-only check and list findings by severity and evidence |  |
| `cs2opt recommend` | Actionable, evidence-ranked recommendations with the command to apply each |  |
| `cs2opt health` | System health check (Windows, drivers, thermals, services, disk) |  |
| `cs2opt report` | Write a full JSON + Markdown report of hardware, CS2 and findings |  |
| `cs2opt optimize` | Run a whole optimisation profile (competitive, low-latency, max-fps). Windows only, unless `--cs2-settings` | yes (preview unless `--apply`) |
| `cs2opt rollback` | Undo recorded changes: a session id, `--last`, or `--all` | yes (preview unless `--apply`) |
| `cs2opt rollback list` | List rollback sessions and their entries |  |
| `cs2opt version` | Show version |  |

### cs2

| Command | Description | Changes system |
|---|---|---|
| `cs2opt cs2 autoexec` | Show autoexec.cfg or set allowlisted convars (fps cap, HUD telemetry) | yes (preview unless `--apply`) |
| `cs2opt cs2 detect` | Find Steam, libraries, CS2 install, users and config files |  |
| `cs2opt cs2 gsi install` | Write the official Game State Integration config (read-only telemetry) | yes (preview unless `--apply`) |
| `cs2opt cs2 gsi monitor` | Listen for GSI snapshots and log match/round/bomb/player events |  |
| `cs2opt cs2 integrity` | Check CS2 config files for corruption, foreign keys, read-only flags and commands CS2 no longer has |  |
| `cs2opt cs2 launch analyze` | Classify current launch options: useful / deprecated / redundant / harmful |  |
| `cs2opt cs2 launch catalog` | Show the launch-option evidence catalog |  |
| `cs2opt cs2 launch set` | Write cleaned or custom launch options to Steam (Steam must be closed) | yes (preview unless `--apply`) |
| `cs2opt cs2 video analyze` | Compare cs2_video.txt with a competitive profile (performance vs preference) |  |

### pro

| Command | Description | Changes system |
|---|---|---|
| `cs2opt pro apply` | Apply a profile to cs2_video.txt (+ optional fps cap); CS2 must be closed | yes (preview unless `--apply`) |
| `cs2opt pro list` | List competitive profiles (built-in and custom) |  |
| `cs2opt pro new` | Create a custom profile file from a built-in profile |  |
| `cs2opt pro show` | Show a profile's settings with impact classification |  |
| `cs2opt pro trends` | Aggregate pro-player setting trends with sources |  |

### benchmark

| Command | Description | Changes system |
|---|---|---|
| `cs2opt benchmark compare` | Compare two sets of runs by label or id, with a 95% range: benchmark compare <before> <after> |  |
| `cs2opt benchmark export` | Export a session: benchmark export <id> --to DIR (raw CSV + summary + telemetry) |  |
| `cs2opt benchmark import` | Analyse an existing PresentMon CSV: benchmark import <file.csv> |  |
| `cs2opt benchmark list` | List saved benchmark sessions |  |
| `cs2opt benchmark run` | Timed PresentMon capture of cs2.exe (+ telemetry), saved and analysed |  |
| `cs2opt benchmark show` | Show one session's statistics: benchmark show <id> |  |
| `cs2opt benchmark start` | Start a manual background capture (stop with 'benchmark stop') |  |
| `cs2opt benchmark stop` | Stop the manual capture and analyse it |  |

### tools

| Command | Description | Changes system |
|---|---|---|
| `cs2opt tools fetch presentmon` | Download the pinned PresentMon 2.6.1 (SHA-256 verified) into Data\tools |  |
| `cs2opt tools status` | PresentMon location, pinned hash check and capture rights |  |

### display

| Command | Description | Changes system |
|---|---|---|
| `cs2opt display analyze` | Monitors, current mode vs max refresh, supported rates, DPI scaling, ZOWIE/BenQ detection, DDC/CI probe |  |

### gpu

| Command | Description | Changes system |
|---|---|---|
| `cs2opt gpu analyze` | GPU summary: adapters, driver, live nvidia-smi state, Windows graphics settings, findings |  |
| `cs2opt gpu driver` | Installed vs latest driver (NVIDIA lookup; AMD/Intel: official page). Never installs |  |
| `cs2opt gpu gamemode` | Windows Game Mode state; --enable/--disable | yes (preview unless `--apply`) |
| `cs2opt gpu hags` | Hardware-accelerated GPU scheduling state; --enable/--disable (reboot) | yes (preview unless `--apply`) |
| `cs2opt gpu hwaccel` | HAGS, Game Mode, windowed-games optimization, cs2.exe GPU preference, per-process GPU use | yes (preview unless `--apply`) |
| `cs2opt gpu nvidia-profile` | Evidence-ranked NVIDIA App (or Control Panel) settings for CS2 (read-only guidance) |  |
| `cs2opt gpu shadercache` | Shader cache sizes; --clear (troubleshooting, not a tweak) | yes (preview unless `--apply`) |
| `cs2opt gpu telemetry` | Live GPU telemetry (nvidia-smi; PDH 3D utilisation for AMD/Intel) |  |
| `cs2opt gpu undervolt` | Efficiency profiles (clock cap + power limit via nvidia-smi), stability monitor, Afterburner guide | yes (preview unless `--apply`) |
| `cs2opt gpu vf` | Sample clock/power/temp/P-state/throttle reasons and summarise (voltage is not readable) |  |

### power

| Command | Description | Changes system |
|---|---|---|
| `cs2opt power set` | Opt-in: switch to high|ultimate|balanced|amd-balanced (rollback restores the previous plan) | yes (preview unless `--apply`) |
| `cs2opt power show` | Active power plan (by GUID), available plans, Modern Standby (S0) check |  |

### hardware

| Command | Description | Changes system |
|---|---|---|
| `cs2opt hardware analyze` | Detect OS, CPU (X3D), GPUs (hybrid), RAM (DDR4/5, channels, XMP heuristic), board, Modern Standby |  |

### network

| Command | Description | Changes system |
|---|---|---|
| `cs2opt network analyze` | Adapter, link, Wi-Fi, gateway, DNS, WARP, blocker and NIC analysis with A–E findings |  |
| `cs2opt network blocker block` | Block exact relay IPs of chosen POPs (outbound UDP firewall rules) | yes (preview unless `--apply`) |
| `cs2opt network blocker list` | Server blocker: POPs, relay counts and active CS2OPT-Block rules |  |
| `cs2opt network blocker unblock` | Remove CS2OPT-Block rules (one POP or --all) | yes (preview unless `--apply`) |
| `cs2opt network bufferbloat` | Latency under load (Waveform-style grade) using Cloudflare speed endpoints |  |
| `cs2opt network dns set` | Set DNS servers of one adapter (journaled; DNS does not change in-match ping) | yes (preview unless `--apply`) |
| `cs2opt network dns test` | Benchmark current, Cloudflare, Google and Quad9 resolvers (cached + cache-busting) |  |
| `cs2opt network nic` | NIC advanced properties by RegistryKeyword with evidence classes |  |
| `cs2opt network nic tune` | Latency profile: EEE/green ethernet off, power saving off (+opt-in interrupt moderation) | yes (preview unless `--apply`) |
| `cs2opt network ping` | ICMP latency/jitter/loss to gateway, 1.1.1.1 and Valve SDR POPs (+DNS time) |  |
| `cs2opt network plot` | Live latency graph (sparklines) for several targets, CSV export of samples |  |
| `cs2opt network reset` | Repair actions: DNS cache flush, DHCP renew, adapter restart, winsock/IP reset | yes (preview unless `--apply`) |
| `cs2opt network route` | Native traceroute / pathping (per-hop RTT and loss) to a POP or host |  |
| `cs2opt network servers` | CS2 server plotter: every SDR POP with relays, latency, loss and jitter |  |
| `cs2opt network warp` | Cloudflare WARP detection and honest before/after latency comparison |  |

### windows

| Command | Description | Changes system |
|---|---|---|
| `cs2opt windows analyze` | Windows version, pending reboot, disk, System Protection, FACEIT prerequisites (read-only), tweak status |  |
| `cs2opt windows chipset` | Board, CPU and chipset driver detection with official download links |  |
| `cs2opt windows cleanup` | Temp/cache size report; deletes with --apply (never follows links) | yes (preview unless `--apply`) |
| `cs2opt windows debloat` | Remove optional Store apps for the current user (protected list enforced) | yes (preview unless `--apply`) |
| `cs2opt windows devices` | Ghost (non-present) devices; safe removal with pnputil | yes (preview unless `--apply`) |
| `cs2opt windows repair` | SFC / DISM checks and repairs with CBS.log summary (admin) | yes (preview unless `--apply`) |
| `cs2opt windows restorepoint create` | Create a restore point (handles the 24 h frequency limit, verifies) | yes (preview unless `--apply`) |
| `cs2opt windows restorepoint list` | List System Restore points and System Protection state (admin) |  |
| `cs2opt windows tweaks apply` | Apply catalog tweaks by profile/class or id (journaled, reversible) | yes (preview unless `--apply`) |
| `cs2opt windows tweaks defaults` | Reset known placebo tweaks (SystemResponsiveness, NetworkThrottlingIndex, MMCSS Games, ...) to Windows defaults | yes (preview unless `--apply`) |
| `cs2opt windows tweaks list` | Registry tweak catalog with class, evidence, risk and current state |  |
| `cs2opt windows update` | Windows Update status; driver-exclusion and Delivery Optimization policies | yes (preview unless `--apply`) |

### system

| Command | Description | Changes system |
|---|---|---|
| `cs2opt system mousetest` | Measure mouse report rate via Raw Input in a foreground test window |  |
| `cs2opt system processes` | CPU/GPU/RAM/I-O per process; cs2.exe priority (live or experimental persist) | yes (preview unless `--apply`) |
| `cs2opt system services` | Services: start type (delayed/trigger), dependents, curated changes, protected list | yes (preview unless `--apply`) |
| `cs2opt system startup` | Startup apps (Run keys, folders) with Task Manager state and publisher; reversible disable | yes (preview unless `--apply`) |
| `cs2opt system tasks` | Scheduled tasks (COM API) with curated safe-to-disable / never-touch lists | yes (preview unless `--apply`) |
| `cs2opt system usb` | USB controllers, hubs and input devices; per-device power saving | yes (preview unless `--apply`) |

