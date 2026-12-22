# GPU & Windows Performance: Research for CS2 Competitive Optimizer

Author: Subagent 1 (GPU & Windows Performance Engineer). Research date: 2026-12-16.
Scope: implementation facts for a standalone Go CLI on Windows 10/11. Reference box: Ryzen 7 5700X3D + RTX 3070 + 32 GB, 1024x768 4:3 fullscreen.

**Evidence classes:** A = proven/documented. B = hardware-dependent. C = neutral or negligible. D = possible regression. E = experimental or unproven.
**Confidence:** H, M or L. **UNVERIFIED** means I could not confirm it from a primary source.

**About the research machine.** I ran local checks on a different box: a Quadro T1000 Max-Q laptop with an i7-10750H, one SODIMM, Modern Standby (S0) and NVIDIA driver 621.47. That box is not the reference box. Results from it are labeled "local check" and serve as evidence for edge cases.

Hard rules applied throughout:
- No injection into CS2 or its memory.
- No anti-cheat interference.
- No VBS/HVCI/Defender/Secure Boot/TPM changes.
- No bcdedit.
- No undocumented GPU registers or undocumented NVAPI writes.
- Every write needs a stored "before" value and a revert path.

---

**Corrections, 2026-12-21.** The text below is the original report. These points have changed since:

- §2: the workshop map 3240880604 ("CS2 FPS Benchmark Dust2") works. Players posted results in December 2026; the "removed / incompatible" banner is shown to anonymous visitors on other CS2 maps too. `map_workshop`, `timedemo` and `playdemo` exist in CS2 1.42.0.2.
- §2: three runs and a fixed 3% limit are not enough. See [BENCHMARK_METHODOLOGY.md](../BENCHMARK_METHODOLOGY.md) for the current method.
- §8.1 HAGS: one CS2 test (RX 9070 XT, Windows 11, April 2026) measured +0.7% average FPS with it on, which is noise.
- §8.3 windowed-game optimization is class C: no CS2 measurement was found.
- §8.11 power plans are class C on desktops: Balanced, High performance and Ultimate were equal in one CS2 test (7800X3D, April 2026).
- §11: exclusive fullscreen is class B, not A. FPS is the same as borderless within noise, and the latency depends on PresentMode.
- §11.4: 1280x960 is used by 65% of 966 tracked pros, 1024x768 and 1920x1080 by 9% each (ProSettings.net, 21 December 2026).
- The NVIDIA Control Panel was retired in May 2026 (driver 610.47). Its settings are in the NVIDIA App.

## 0. Most important implementation facts (TL;DR)

| # | Fact | Source / evidence |
|---|---|---|
| 1 | Many "CS2 video.txt" samples on GitHub are actually **Deadlock** configs. Their `r_citadel_*` keys come from Citadel, Deadlock's codename. Take CS2 key names only from Valve's own `video_defaults_N.txt` (tracked by SteamTracking) and AveYo's CS2 launcher. | §11 |
| 2 | `SystemResponsiveness=0`, the popular tweak, is **clamped to 20 (the default) by Windows**. Microsoft's documentation says so explicitly. It is placebo. | §8 |
| 3 | CS2 ships `fps_max` default **400** in `gameinfo.gi`. A 5700X3D at 1024x768 can exceed that, so the app must detect "capped" runs. **Never edit `gameinfo.gi`**: it is a game file and updates overwrite it. | §11 |
| 4 | Angel's "CS2 FPS BENCHMARK" map (workshop ID 3240880604) shows a "removed / incompatible" banner. Its changelog still shows a "9 Dec" update, which is likely 2026. **Do not hard-depend on it.** | §2 |
| 5 | PresentMon 2.6.1 CSV column names **depend on the flags**. Default mode gives `MsBetweenPresents`, `MsCPUBusy`, `MsGPUBusy`. `--v2_metrics` gives `FrameTime`, `CPUBusy`, `GPUBusy`. `--v1_metrics` gives `msBetweenPresents`, `msGPUActive`. Parse columns by header name. Sniff the BOM: v2.6.1 writes UTF-8 with BOM, and CapFrameX reports UTF-16 for some PresentMon files. Use the fixed session name `CS2Optimizer`. | §1 |
| 6 | The NVIDIA latest-driver lookup works. Test call: `psid=120&pfid=933&osID=57` (Win10 x64) or `osID=135` (Win11), plus `dch=1&isWHQL=1`. It returned **621.47 (Tue Dec 01, 2026)**. | §5 |
| 7 | nvidia-smi 621.47 marks `driver_version` deprecated in favor of `kmd_version`. A single unknown field fails the whole query, so probe fields with `--help-query-gpu` first. | §3 |
| 8 | Voltage cannot be read or set through any documented NVIDIA interface on GeForce. The new `-svfd/--set-vf-derate` VF-curve offset exists, but **only on Rubin and newer** (data center), so it does not apply to RTX 30/40/50. | §3, §4 |
| 9 | On Modern Standby (S0) PCs, Windows only allows **Balanced-derived plans**. High Performance and Ultimate are unavailable there; the app must check `powercfg /a` before offering them. | §8 |
| 10 | Comparing `Speed` with `ConfiguredClockSpeed` to detect XMP gives false positives. On the local check box, Speed=3200 and Configured=2933 because of the CPU's memory limit, not because XMP is off. | §10 |

---

## 1. PresentMon (Intel / GameTechDev), the capture backbone

### 1.1 Binary

| Item | Value |
|---|---|
| Latest release | **v2.6.1**, published 2026-12-04T22:32:43Z (GitHub API `repos/GameTechDev/PresentMon/releases/latest`) |
| Console exe | `https://github.com/GameTechDev/PresentMon/releases/download/v2.6.1/PresentMon-2.6.1-x64.exe` |
| Other assets | `PresentMon-v2.6.1.msi` (the GUI overlay app plus service; not needed), `ReleaseSymbols.zip` |
| Note | The v2.5.0 download was pulled; v2.5.1 replaced it (https://github.com/GameTechDev/PresentMon/releases) |
| Recommendation | Download on first use and pin a SHA-256 in the app. Resolve "latest" through `https://api.github.com/repos/GameTechDev/PresentMon/releases/latest`, picking the asset that matches `^PresentMon-[\d.]+-x64\.exe$`. Keep a known-good fallback version. |

### 1.2 Privileges

Source: https://github.com/GameTechDev/PresentMon/blob/v1.9.2/README.md, and `MainThread.cpp` in v2.6.1.

- PresentMon starts an ETW real-time session. It needs **admin rights or membership in the "Performance Log Users" group**. Without either, it fails with: `failed to start trace session (access denied)`.
- Without admin rights, processes owned by other accounts show as `<error>` and cannot be targeted with `--process_name`. CS2 runs as the same user, so this is fine.
- `--restart_as_admin` re-launches the exe elevated. The Go CLI already runs elevated, because the tweaks need it, so do not use this flag.

### 1.3 Recommended command line

Source: https://github.com/GameTechDev/PresentMon/blob/main/README-ConsoleApplication.md

```
PresentMon-2.6.1-x64.exe --process_name cs2.exe --output_file <abs>.csv --timed 60 --delay 5 ^
  --terminate_after_timed --no_console_stats --stop_existing_session --session_name CS2Optimizer
```

Use one **fixed**, app-specific session name. It must differ from PresentMon's default "PresentMon", so it does not collide with the PresentMon app or service, but it must be the same on every run. `--stop_existing_session` only stops a session with the same name, so a per-run name would leave a session orphaned by a crash running forever.

| Flag | Meaning |
|---|---|
| `--process_name cs2.exe` | Capture only this exe. The flag is repeatable. |
| `--timed N` | Stop recording after N seconds. |
| `--terminate_after_timed` | Exit after the timed capture. |
| `--delay S` | Wait S seconds before recording, to skip loading. |
| `--stop_existing_session` | Kill a stale session with the same name, for example after a crashed run. |
| `--session_name` | Fixed app-specific ETW session name (`CS2Optimizer`), different from PresentMon's default so captures do not collide with the PresentMon app or service. |
| `--terminate_on_proc_exit` | Use for demo runs (`demo_quitafterplayback`). |
| `--exclude_dropped` | Do **not** use it. Dropped frames are needed for correct frame pacing. |
| `--v2_metrics` / `--v1_metrics` | These change the column names; see the next section. **Recommendation: omit both (default mode).** |

### 1.4 CSV columns: verified from source

Source: `PresentMon/CsvOutput.cpp` at tag v2.6.1, https://github.com/GameTechDev/PresentMon/blob/v2.6.1/PresentMon/CsvOutput.cpp.

The README lists a superset and **does not match** default mode exactly. For example, `DisplayLatency` is **not** emitted in default mode.

**Encoding.** v2.6.1 opens the file with `w,ccs=UTF-8`, which means UTF-8 with BOM. CapFrameX's README, however, says files PresentMon wrote are UTF-16, which may apply to other versions. The app keeps a fallback PresentMon version, so **sniff the BOM**: `EF BB BF` means UTF-8, `FF FE` means UTF-16LE, and no BOM means UTF-8. All times are in ms. A value can be `NA`.

| Default mode (no metrics flag): column order | `--v2_metrics` | `--v1_metrics` |
|---|---|---|
| Application, ProcessID, SwapChainAddress, PresentRuntime, SyncInterval, PresentFlags | same | Application, ProcessID, SwapChainAddress, **Runtime**, SyncInterval, PresentFlags, **Dropped** |
| AllowsTearing, PresentMode (with display tracking on) | same | TimeInSeconds, msInPresentAPI, **msBetweenPresents** |
| [FrameType] [HybridPresent] (opt-in) | same | AllowsTearing, PresentMode, msUntilRenderComplete, msUntilDisplayed, msBetweenDisplayChange, msFlipDelay |
| TimeInSeconds, MsBetweenSimulationStart, **MsBetweenPresents**, MsBetweenDisplayChange, MsInPresentAPI, MsRenderPresentLatency, MsUntilDisplayed, [MsPCLatency] | CPUStartTime, **FrameTime**, CPUBusy, CPUWait | msUntilRenderStart, **msGPUActive** |
| CPUStartTimeInSeconds, **MsBetweenAppStart**, **MsCPUBusy**, MsCPUWait | GPULatency, GPUTime, **GPUBusy**, GPUWait | msSinceInput, [QPCTime] |
| MsGPULatency, MsGPUTime, **MsGPUBusy**, **MsGPUWait** | DisplayLatency, DisplayedTime, AnimationError, AnimationTime, MsFlipDelay | |
| MsAnimationError, AnimationTime, MsFlipDelay | AllInputToPhotonLatency, ClickToPhotonLatency | |
| MsAllInputToPhotonLatency, **MsClickToPhotonLatency** | [InstrumentedLatency] | |

Go parser mapping (case-insensitive; first match wins):

| Logical field | Candidates |
|---|---|
| frameTimeMs | `MsBetweenPresents`, `msBetweenPresents`, `FrameTime`, `MsBetweenAppStart` |
| displayIntervalMs | `MsBetweenDisplayChange`, `msBetweenDisplayChange`, `DisplayedTime` |
| cpuBusyMs | `MsCPUBusy`, `CPUBusy` |
| cpuWaitMs | `MsCPUWait`, `CPUWait` |
| gpuBusyMs | `MsGPUBusy`, `GPUBusy`, `msGPUActive` |
| gpuWaitMs | `MsGPUWait`, `GPUWait` |
| latencyMs | `MsClickToPhotonLatency`, `ClickToPhotonLatency`, `MsAllInputToPhotonLatency`. This is software-visible latency only; it excludes mouse and display hardware time (v2.3.0 README). |
| presentMode | `PresentMode` |

`PresentMode` values (README):
- `Hardware: Legacy Flip`
- `Hardware: Legacy Copy to front buffer`
- `Hardware: Independent Flip`
- `Composed: Flip`
- `Hardware Composed: Independent Flip`
- `Composed: Copy with GPU GDI`
- `Composed: Copy with CPU GDI`

For CS2 competitive, **`Hardware: Legacy Flip`** (true exclusive fullscreen) and **`Hardware: Independent Flip`** are the good states. Any `Composed:*` mode means DWM composition, which adds latency. Report this column to the user. It is the ground truth for the FSO and windowed-optimization questions in §8.

### 1.5 Formulas

Filter rows to `Application == cs2.exe`. If there are several swap chains, keep the one with the most rows. Let `ft[i]` be frameTimeMs and N the frame count.

| Metric | Formula | Notes |
|---|---|---|
| Avg FPS | `N * 1000 / Σft` | Frames divided by time. **Not** the mean of `1000/ft`, which is biased high. This is what CapFrameX uses (`sequence.Count * 1000 / sequence.Sum()`). |
| P1 ("1% low", percentile definition) | `Quantile_R8(fps[], 0.01)`, where `fps[i]=1000/ft[i]` | CapFrameX `EMetric.P1`. MathNet `Quantile` = R-8 (see below). |
| P0.1 | `Quantile_R8(fps[], 0.001)` | Needs at least about 3000 frames to be meaningful; at 400 FPS, 60 s gives 24k frames. |
| 1% low **average** | `1000 / mean(ft[j] where ft[j] >= Quantile_R8(ft, 0.99))` | The "average of the worst 1%" definition, CapFrameX `OnePercentLowAverage`. Always ≤ P1. |
| 0.1% low average | same with 0.999 | |
| 1% low **integral** | Sort ft descending, accumulate until `Σ >= 0.01*Σft`; result = `1000/ft[k]` at that index | Time-weighted; CapFrameX `OnePercentLowIntegral`, MSI Afterburner style. |
| R-8 quantile | `h = (N + 1/3)*p + 1/3`; if `h<1` → `x[1]`; if `h>=N` → `x[N]`; else `x[⌊h⌋] + (h-⌊h⌋)*(x[⌊h⌋+1]-x[⌊h⌋])` on 1-indexed sorted ascending x | Matches CapFrameX exactly |

Sources:
- CapFrameX code: `FrametimeStatisticProvider.cs`, https://github.com/CXWorld/CapFrameX/blob/master/source/CapFrameX.Statistics.NetStandard/FrametimeStatisticProvider.cs
- CapFrameX CaptureHelper README, which says P1 is "MathNet's quantile, R-8": https://github.com/CXWorld/CapFrameX/blob/master/tools/CapFrameX.CaptureHelper/README.md
- CapFrameX blog: https://www.capframex.com/blog/post/Explanation%20of%20different%20performance%20metrics

**Recommendation:** report Avg, P1 and P0.1, labeled "P1 (1st-percentile FPS)" to avoid the "1% low" ambiguity. Optionally also report 1% low average. The benchmark map (§2) also prints `P1`, so its numbers are comparable in kind, though not in value.

### 1.6 CapFrameX compatibility

| Question | Answer | Conf. |
|---|---|---|
| Native format | JSON capture files. The optional "JSON + CSV" mode writes raw PresentMon CSV for viewing; CX does not use it. | M |
| Reads PresentMon CSV? | CapFrameX's CaptureHelper tool reads PresentMon CSV with `msBetweenPresents` (v1 name), "files PresentMon wrote itself (UTF-16)" and "PresentMon 2.x files (`FrameTime`)". Release notes mention PresentMon record-file analysis since v1.2.3, and FrameView CSV import since v1.5.5. | M |
| Recommendation | Export our CSV unchanged, since it is PresentMon's own format. Do not promise CapFrameX import of default-mode (`MsBetweenPresents`) files; that path is **UNVERIFIED**. | |

---

## 2. CS2 benchmarking

| Item | Finding | Class / conf. |
|---|---|---|
| Community benchmark map | "CS2 FPS BENCHMARK DUST2" by Angel, **workshop ID 3240880604**, created 2024-05-06. It auto-starts on map load and prints `[VProf] FPS: Avg=…, P1=…` to the console. Changelog: "fixed benchmark after latest update / you will now need to open the console manually to see the results", plus "9 Dec: Optimized benchmark bot logic". https://steamcommunity.com/sharedfiles/filedetails/?id=3240880604, https://steamcommunity.com/sharedfiles/filedetails/changelog/3240880604 | M |
| Status warning | On 2026-12-16 an anonymous fetch showed "removed from the community… incompatible with Counter-Strike 2". It may be a banner visible only to anonymous viewers, or it may be real. **UNVERIFIED.** A sister map, "CS2 FPS BENCHMARK ANCIENT", is ID 3472126051. | L |
| Author caveat | Results are reproducible against your own earlier runs, but not comparable to real matches, because the client simulates bots. | M |
| CLI launch | `"<Steam>\steam.exe" -applaunch 730 +map_workshop 3240880604 <mapname>`. The client-side command form is **UNVERIFIED**. `host_workshop_map <id>` is the documented server-side command and likely also works from a listen server or client console (**UNVERIFIED**). Steam path: `HKCU\Software\Valve\Steam\SteamPath`. Valve's wiki shows `steam.exe -applaunch 730 -dev -console +map MyMap`: https://developer.valvesoftware.com/wiki/Command_line_options_(Source_2) | L |
| `-benchmark` / `timedemo` | No CS2 evidence. `timedemo` is documented for Source 1 (https://developer.valvesoftware.com/wiki/Timedemo); CS2 support is **UNVERIFIED**. Valve warns that demo playback "may not reflect actual in-game performance". | L |
| Demo fallback | Use `+playdemo <file.dem> +demo_quitafterplayback 1` together with PresentMon `--terminate_on_proc_exit`. Caveat: demos break after game updates. `demo_quitafterplayback` is listed as a CS2 command at https://csdb.gg/commands/demo-and-overwatch | M |
| In-game FPS display | Settings › Game › Telemetry › "Show frame time and FPS". `cl_showfps 1` works; levels 2–4 are inconsistent across sources. `cq_netgraph` no longer exists (convar dump of 2026-12-16). Do not rely on any of them for measurement; use PresentMon. | M |
| **Recommendation** | The primary benchmark is a user-driven 60 s PresentMon capture: practice server, same spot and route, `--delay 5`, repeated 3x. The map is optional when present. Compare **medians of 3 runs** and treat differences under about 3% or inside the run spread as noise. | A (methodology) |

---

## 3. nvidia-smi: telemetry and writes

### 3.1 Telemetry query

Source: `nvidia-smi --help-query-gpu` on 621.47 (local check), and https://docs.nvidia.com/deploy/nvidia-smi/index.html.

```
nvidia-smi --query-gpu=timestamp,name,pci.bus_id,kmd_version,pstate,utilization.gpu,utilization.memory,temperature.gpu,
  clocks.gr,clocks.sm,clocks.mem,clocks.max.gr,clocks.max.mem,power.draw,power.draw.instant,enforced.power.limit,
  power.default_limit,power.min_limit,power.max_limit,memory.used,memory.total,fan.speed,
  clocks_event_reasons.active,clocks_event_reasons.sw_power_cap,clocks_event_reasons.hw_slowdown,
  clocks_event_reasons.hw_thermal_slowdown,clocks_event_reasons.sw_thermal_slowdown,clocks_event_reasons.hw_power_brake_slowdown
  --format=csv,noheader,nounits -lms 500
```

| Topic | Fact |
|---|---|
| Field aliases | `clocks.gr` = `clocks.current.graphics`; `clocks.mem` = `clocks.current.memory`; `clocks.max.gr` = `clocks.max.graphics`; `enforced.power.limit` = `gpu.power.current_limit`; `power.limit` = `gpu.power.requested_limit` |
| Event-reason names | `clocks_event_reasons.*` is the new name and `clocks_throttle_reasons.*` the old one; both are accepted on 621.47. Older drivers know only `clocks_throttle_reasons.*`. |
| Driver-version name | `driver_version` is "Deprecated; use kmd_version" on 621.47, and `nvidia-smi --version` prints "DRIVER version: Deprecated". Older drivers do not know `kmd_version`. |
| **Probing** | One invalid field fails the whole query. Run `nvidia-smi --help-query-gpu` once, build the field set from the names present, and fall back per field. |
| Loop flags | `-l N` (seconds) or `-lms N` (ms). Kill the child process to stop. Values of 250–1000 ms are fine; `power.draw` on Ampere+ is already a 1 s average. Use `power.draw.instant` for spikes. |
| Units | With `nounits`, values are numbers or the literal `[N/A]` / `[Not Supported]`; handle both. Event reasons are `Active` / `Not Active`. `clocks_event_reasons.active` is a hex bitmask. |
| Bitmask (nvml.h) | 0x1 GpuIdle, 0x2 ApplicationsClocksSetting, 0x4 SwPowerCap, 0x8 HwSlowdown, 0x10 SyncBoost, 0x20 SwThermalSlowdown, 0x40 HwThermalSlowdown, 0x80 HwPowerBrakeSlowdown, 0x100 DisplayClockSetting (UNVERIFIED for 0x100). The doc also lists `board_limit` and `reliability` fields (bit values UNVERIFIED); use the named boolean fields instead of decoding bits. |
| Laptop note | The local check box reported `power.default_limit` 35 W and `max_limit` 40 W. Laptop limits are OEM/Dynamic Boost managed, so treat writes there as **not supported**. |

### 3.2 Writes on GeForce under Windows

| Command | Doc statement | GeForce on Windows (RTX 30/40/50) | Admin | Persistent? | Class |
|---|---|---|---|---|---|
| `-pl W` / `--power-limit=W` | NVML `SetPowerManagementLimit`: "Kepler or newer fully supported devices. Requires root/admin." | Generally works on desktop GeForce within `[power.min_limit, power.max_limit]`. Community reports on mining and tuning sites; NVIDIA does not document consumer support (**UNVERIFIED** per SKU). Laptops: usually not supported. | Yes | **No**: "not persistent across reboots or driver unloads" | B |
| `-lgc min,max` | NVML `SetGpuLockedClocks`: "Volta or newer fully supported devices. Requires root/admin." | Works on many RTX 20/30/40 cards in community reports. NVIDIA forum reports show it ignored or partially applied in some cases: a higher lock than the current clock under load is ignored, and the lock is not held while throttling. | Yes | No (reboot, driver reload or TDR resets it) | B |
| `-rgc` | Reset locked clocks | Same | Yes | n/a | A |
| `-lmc min,max` | NVML `SetMemoryLockedClocks`: "Ampere or newer" | Support varies. Run `-lmci` first. **Do not use**: locking VRAM clock has no CS2 benefit. | Yes | No | D |
| `-ac` | Applications clocks | **Not supported** on GeForce ("Setting applications clocks is not supported", RTX 3070 thread) | — | — | n/a |
| `-svfd` / `--set-vf-derate` | Negative VF-curve offset in MHz | **"Only supported on Rubin and newer architectures"** (621.47 help). Not usable on GeForce. | Yes | ? | n/a |
| `-pm` persistence | Linux concept. NVIDIA staff: "not needed under Windows". | — | — | — | n/a |

Sources:
- NVML API, Device Commands: https://docs.nvidia.com/deploy/archive/R550/nvml-api/group__nvmlDeviceCommands.html
- `nvidia-smi -h` on 621.47
- https://forums.developer.nvidia.com/t/cant-set-clocks-on-my-3070-setting-applications-clocks-is-not-supported/166643
- https://forums.developer.nvidia.com/t/nvidia-gpu-3090-performance-mode-setting/310362
- https://github.com/Lolliedieb/lolMiner-releases/wiki/Fix-Clock-Nvidia-for-Cuda-by-OS-(English)

**Implementation rules:**
1. Before any write, record `enforced.power.limit`, `power.default_limit` and the clock lock state. The lock state is not directly queryable: store "we set it" in the app's state file.
2. After any write, re-query to verify. A non-zero exit code, or output containing "not supported" or "Insufficient Permissions", means abort and report.
3. Revert with `-rgc` and `-pl <power.default_limit>`.
4. Writes do not survive a reboot. Persistence would need a Scheduled Task at logon (elevated) that the app creates and deletes. Make it opt-in, and let it re-check the GPU name and driver before applying.
5. Multi-GPU: always pass `-i <index or pci.bus_id>`.

### 3.3 Voltage

| Question | Answer | Conf. |
|---|---|---|
| Voltage via nvidia-smi/NVML on Windows GeForce? | **No.** No `--query-gpu` field contains "volt" (grep of `--help-query-gpu` on 621.47 found only the `board_limit` description). NVML has no public core-voltage getter for GeForce. | H |
| Where tools get it | MSI Afterburner and GPU-Z use undocumented NVAPI calls. The names `NvAPI_GPU_ClockClientClkVfPointsGetStatus/SetControl` come from community reverse-engineering (**UNVERIFIED**). These calls are absent from the public NVAPI SDK (https://github.com/NVIDIA/nvapi) and are excluded by the hard rules. | M |

---

## 4. Undervolting and the V/F curve: honest assessment

**What a CLI can do safely:** clock cap (`-lgc`) plus power limit (`-pl`), both documented and reversible.

**How capping approximates an undervolt.** GPU Boost picks a point on the factory V/F curve. Capping the maximum clock means the card never reaches the top voltage bins, so voltage drops to whatever the stock curve needs for the capped clock. That yields part of a true undervolt's power savings at that clock; the exact share is an **estimate the app must measure** (**UNVERIFIED**; reasoning from GPU Boost behavior, not a vendor statement). Call it a "partial undervolt". A true undervolt (more MHz per mV) needs a V/F offset. That is reachable only through undocumented NVAPI, so it stays a **guided, manual Afterburner workflow**.

**Why it is relevant to CS2:** at 1024x768 an RTX 3070 is almost always **CPU-bound**: MsGPUBusy is well below frame time, and GPU utilization is often 40–70%. Capping clock and power then costs ~0 FPS, and lowers heat, noise and boost-clock oscillation. **Only recommend an efficiency profile when PresentMon shows a CPU-bound workload** (§9). Class B, confidence M.

### 4.1 Generic profiles (any NVIDIA desktop card)

Definitions:
- `S` = median `clocks.gr` measured during a 60 s GPU-loaded capture at stock. Do **not** use `clocks.max.gr`: that is the top of the V/F table, not the sustained clock.
- `Pdef` = `power.default_limit`. Clamp every value to `[power.min_limit, power.max_limit]`.
- `Cmin` = the lowest supported graphics clock from `nvidia-smi -q -d SUPPORTED_CLOCKS`, or 210 MHz as a fallback. **Never set min = max.** That pins P0 at idle and adds heat.

| Profile | Command | Expected effect | Class |
|---|---|---|---|
| Stock / Performance | `-rgc` ; `-pl Pdef` | Factory behavior | A |
| Balanced | `-lgc Cmin,round(0.97*S)` ; `-pl round(0.90*Pdef)` | Clips opportunistic top bins. Perf loss under 1–2% when GPU-bound, about 0 when CPU-bound. Power about −10%. | B |
| Conservative / Efficiency | `-lgc Cmin,round(0.90*S)` ; `-pl round(0.80*Pdef)` | Perf loss about 3–6% when GPU-bound, about 0 when CPU-bound. Power −20–30%. | B |
| Raise PL above default | **Do not offer.** Even within `max_limit`, this is overclock territory. | — | D |

The perf-loss and power figures in this table are **estimates (UNVERIFIED)**. The app must measure them with the validation loop below and show the measured numbers, not these.

**Validation loop:** apply, run a 60 s PresentMon capture, and compare P1 and Avg with stock (3 runs each). Revert automatically if P1 drops by more than the noise band.

### 4.2 Guided Afterburner workflow (manual, documented as user instructions)

1. Install MSI Afterburner from msi.com. The app must **never** automate it or write its profiles.
2. Note the stock sustained clock and voltage in a GPU-bound load.
3. Press Ctrl+F to open the curve editor. Apply a global negative offset so the point at the target voltage sits at the target clock. Then shift-drag to flatten every point right of the target voltage to the target clock, and apply.
4. RTX 3070 community starting points (anecdotal, **verify per card**). Stock reference: FE boost spec 1725 MHz and TGP 220 W, from memory of NVIDIA's spec page (**UNVERIFIED**; the 220 W figure also appears in the TPU thread below). Real GPU Boost runs about 1900–1965 MHz.

| Step | Target | Source |
|---|---|---|
| Safe start | **1905 MHz @ 900 mV** | TechPowerUp member ("1905 MHz at around 0.9 V for most cards"): https://techpowerup.com/forums/goto/post?id=5069420 |
| Typical | 1935 MHz @ 900 mV: 240→180 W, 75→65 °C (single report) | https://forums.overclockers.co.uk/posts/35137761/ |
| Aggressive | 1800–1860 MHz @ 800–850 mV | same TPU thread; many cards are unstable at 850 mV |

5. Stability testing:
   - 30 min of a loop of Unigine Superposition, 3DMark Time Spy/Port Royal stress test (≥97% frame stability), or OCCT 3D.
   - 2 h of real CS2.
   - Check Event Viewer › System for `nvlddmkm` Event ID 4101 (TDR) and for game crashes.
   - On any failure, add +12–25 mV or −15 MHz and retest.
6. Revert with Ctrl+F › Reset, or the Afterburner reset button.

Generic guidance: https://www.msi.com/blog/rtx-5070-5060ti-overclocking-undervolting-guide-with-msi-afterburner-part-2

---

## 5. Driver version checks

### 5.1 Installed version

| Vendor | Method |
|---|---|
| NVIDIA | `nvidia-smi --query-gpu=kmd_version` (fallback `driver_version`). Or WMI `Win32_VideoController.DriverVersion` = `32.0.16.2147` → take the last digit of the 3rd field plus the 4th field zero-padded to 4 → `62147` → **621.47** (local check confirmed). |
| AMD | WMI DriverVersion gives the WDDM build (e.g. `32.0.2xxxx.xxxx`), **not** the Adrenalin version (e.g. 25.x.y). The Adrenalin string sits in the registry; the exact path is **UNVERIFIED** (candidate: `HKLM\SOFTWARE\AMD\CN` value `RadeonSoftwareVersion`). |
| Intel | WMI DriverVersion maps directly (e.g. `31.0.101.2145`). |

### 5.2 Latest NVIDIA driver (unofficial but long-lived endpoints; tested 2026-12-16)

1. Series list: `GET https://www.nvidia.com/Download/API/lookupValueSearch.aspx?TypeID=2` (XML) gives `<Name>GeForce RTX 30 Series</Name><Value>120</Value>`.
   - Others: RTX 50 = 131, RTX 40 = 127, RTX 20 = 107; notebooks: RTX 50 = 133, RTX 40 = 129, RTX 30 = 123, RTX 20 = 111.
2. Products: `TypeID=3&ParentID=120` gives RTX 3070 = **933**, 3070 Ti = 965, 3080 = 929, 3060 Ti = 934, 3090 = 930.
3. OS: `TypeID=4&ParentID=120` gives Windows 10 64-bit = **57**, Windows 11 = **135**.
4. Lookup, which returns JSON:
   `https://gfwsl.geforce.com/services_toolkit/services/com/nvidia/services/AjaxDriverService.php?func=DriverManualLookup&psid=120&pfid=933&osID=57&languageCode=1033&beta=0&isWHQL=1&dltype=-1&dch=1&upCRD=0&qnf=0&sort1=0&numberOfResults=1`
   - Result: `IDS[0].downloadInfo.Version = "621.47"`, `ReleaseDateTime = "Tue Dec 01, 2026"`, `Name = "GeForce%20Game%20Ready%20Driver"` (URL-encoded), `DownloadURL`, `DetailsURL`. osID 57 and 135 return the same result.
   - `upCRD=1` (Studio) returned an empty result; **UNVERIFIED** syntax.

**Name mapping:** take nvidia-smi `name` (e.g. "NVIDIA GeForce RTX 3070"), strip the "NVIDIA " prefix, and match exactly against the TypeID=3 `<Name>` values. A "Laptop GPU" suffix means a notebook series. Cache the XML for 7 days.

**Caveat:** Maxwell, Pascal and Volta (GTX 9xx/10xx) reportedly moved to a legacy driver branch (**UNVERIFIED**), so they may get a different latest version. Always look up the actual GPU's psid/pfid; the per-GPU lookup returns the right version either way.

These endpoints are undocumented and may change. On any failure, fall back to opening `https://www.nvidia.com/en-us/drivers/`. Class A for the fallback, B for the API. Confidence H that it works today.

### 5.3 AMD

No public or official version API was found. **Recommendation:** show the installed version and link `https://www.amd.com/en/support/download/drivers.html`. Do not scrape.

---

## 6. Shader caches

| Path | Owner | Exists on 621.47 (local check) | Safe to delete? |
|---|---|---|---|
| `%LOCALAPPDATA%\NVIDIA\DXCache` | NVIDIA DX driver cache | Yes (22 MB) | Yes, contents only. Rebuilt on demand, causing first-run stutter. |
| `%LOCALAPPDATA%\NVIDIA\GLCache` | NVIDIA OpenGL/Vulkan | Yes | Yes |
| `%USERPROFILE%\AppData\LocalLow\NVIDIA\PerDriverVersion\DXCache` (and `\GLCache`) | NVIDIA per-driver cache (drivers ~545+) | No on 621.47 | Yes |
| `%USERPROFILE%\AppData\LocalLow\NVIDIA\DXCache` | Newer location | Yes (121 MB) | Yes |
| `%LOCALAPPDATA%\NVIDIA\OptixCache` | OptiX (not games) | No | Irrelevant |
| `C:\ProgramData\NVIDIA Corporation\NV_Cache` | Legacy | No | Legacy only |
| `%LOCALAPPDATA%\D3DSCache` | Windows D3D shader cache (Disk Cleanup › "DirectX Shader Cache") | Yes | Yes |
| `%LOCALAPPDATA%\AMD\DxCache`, `DxcCache`, `VkCache`, `GLCache` | AMD | n/a | Yes |
| `%LOCALAPPDATA%\Intel\ShaderCache` | Intel (**UNVERIFIED** path) | n/a | Yes |
| `<SteamLibrary>\steamapps\shadercache\730` | Steam Shader Pre-Caching (mainly Vulkan/GL) | — | Yes. Steam re-downloads or regenerates it. CS2 DX11 mostly uses the driver cache. |
| CS2 game folder | No dedicated user-deletable shader cache found; shaders ship in VPKs | — | **Never touch game files** |

Sources:
- Community and Gaijin support: https://support.gaijin.net/hc/en-us/articles/30268449678994-How-to-clear-NVIDIA-and-DirectX-cache
- https://windowsforum.com/news/nvidia-dxcache-using-too-much-disk-space-how-to-clear-shader-cache-safely.446181/
- CS2 anecdote: https://steamcommunity.com/app/730/discussions/0/3821922030307688567

**Policy:**
- Clearing is class **C/D**: it is not a performance tweak. It costs a recompile, which causes first-match stutter.
- Offer it only as a troubleshooting action: after a driver update with stutter, or with corrupted-cache symptoms.
- Require CS2 not to be running, delete file contents only, skip locked files, and report the bytes freed.
- Do not touch the folders themselves or their ACLs.

**Shader cache size** ("Shader Cache Size": Driver default / Disabled / 5 GB / 10 GB / 100 GB / Unlimited) is a driver-profile (DRS) setting in NVCP or Profile Inspector, not a plain registry value. Raising it from the default avoids eviction and re-stutter on big libraries. Class C. Guide the user to NVCP.

---

## 7. NVIDIA driver-profile settings (NVCP / Profile Inspector)

**Mechanism:** these settings live in the driver settings database (DRS). The public NVAPI SDK documents `NvAPI_DRS_*` and setting IDs (`NvApiDriverSettings.h`, https://github.com/NVIDIA/nvapi), so programmatic writes would be *documented*. **Recommendation for v1:** read-only detection plus guided NVCP steps; no DRS writes. That avoids any profile-corruption risk. Profile Inspector is a third-party wrapper over DRS.

| Setting | Recommendation for CS2 | Evidence | Class |
|---|---|---|---|
| In-game **NVIDIA Reflex** (`setting.r_low_latency` 0=off, 1=on, 2=on+boost) | **On (1).** Use On+Boost (2) only on CPU-bound systems where GPU clocks dip. Boost keeps GPU clocks high at the cost of power. Launch option `-noreflex` disables it. | NVIDIA: "NVIDIA Reflex will override Ultra Low Latency functionality". Reflex keeps "your CPU … submitting work to the GPU just in time". https://www.nvidia.com/en-us/geforce/guides/system-latency-optimization-guide ; key semantics from AveYo: https://github.com/AveYo/Gaming/blob/main/CS2/cs2_persistent_settings.bat | A |
| Low Latency Mode (NVCP: Off / On / Ultra) | Irrelevant when Reflex is on, because Reflex overrides it. Leave at default. "On" = max pre-rendered frames 1 (the old setting). | same NVIDIA guide | C |
| Power management mode: "Prefer maximum performance" (per-app CS2 profile) | Optional, per-app only, never global. CS2 is CPU-bound with partial GPU load, so "Normal" can downclock between frames. Reflex Boost does the same in-game. | No NVIDIA measurement for CS2 (**UNVERIFIED** benefit) | C/B |
| Texture filtering – Quality: "High performance" | Negligible on modern GPUs. Visual cost is small. | No rigorous data | C |
| Threaded optimization | Leave at Auto. | Mixed anecdotes | C/E |
| Vertical sync (NVCP) | Off, unless G-SYNC: then NVCP V-Sync On + Reflex, which auto-caps FPS below refresh. NVCP V-Sync works only in fullscreen apps. | NVIDIA guide | A (with G-SYNC) |
| G-SYNC / VRR | Hardware-dependent. Competitive players often run uncapped with tearing for lowest latency. | NVIDIA guide | B |
| Shader cache size | 10 GB or Unlimited | §6 | C |
| "MSI mode", "GPU write combining" and other registry hacks | NVIDIA: "situational… can make latency worse". **Exclude.** | NVIDIA guide | D |
| AMD | Anti-Lag 2 is integrated in CS2 and shares `r_low_latency` with Reflex: 1 = on, 2 = NVIDIA only (convar dump of 2026-12-16). Radeon Chill and Boost off for competitive play. | **UNVERIFIED** URL | B |

---

## 8. Windows-level settings

All registry writes:
- Read the existing value (or its absence) first and store `{hive, path, name, type, oldData|absent}`.
- Revert restores the exact type and data, or deletes the value if it was absent.
- HKCU writes from an elevated process must target the **interactive user's hive**. If the elevated token is a different admin account, use `HKU\<SID>`.

| # | Setting | Exact location / command | Mechanism | CS2 evidence | Downsides | Reboot | Class | Conf. |
|---|---|---|---|---|---|---|---|---|
| 8.1 | **HAGS** | `HKLM\SYSTEM\CurrentControlSet\Control\GraphicsDrivers` `HwSchMode` DWORD: **2=On, 1=Off**; absent = OS default. UI: Settings › System › Display › Graphics. | Moves GPU scheduling to the GPU's scheduler processor; needs a WDDM 2.7+ driver and a supported GPU (NVIDIA Pascal+ / AMD RDNA+). | Microsoft: "users should not notice any significant changes" and "We do not expect … regressions". No CS2-specific proof. NVIDIA DLSS Frame Generation requires it (**UNVERIFIED**, no URL); CS2 has no FG. https://devblogs.microsoft.com/directx/hardware-accelerated-gpu-scheduling/ | Some reports of stutter and OBS issues either way | **Yes** | C/E (measure) | M |
| 8.2 | **Game Mode** | `HKCU\Software\Microsoft\GameBar` `AutoGameModeEnabled` DWORD 1=On, 0=Off. Two claims are **UNVERIFIED**: an absent value means On in Win11, and `AllowAutoGameMode` is a legacy Win10 1703 value. Treat "absent" as "OS default". UI: Settings › Gaming › Game Mode. | Prioritizes game threads and suppresses Windows Update installs and notifications. **Required** for AMD 3D V-Cache Performance Optimizer CCD parking (7950X3D/7900X3D/9950X3D/9900X3D). | NVIDIA guide recommends it "On". Microsoft says Game Mode "operates independently" of the power slider. https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/customize-power-slider | Rare regressions on older builds | No | C (single-CCD) / **A** (dual-CCD X3D) | M |
| 8.3 | **Optimizations for windowed games** | `HKCU\Software\Microsoft\DirectX\UserGpuPreferences` value `DirectXUserGlobalSettings` REG_SZ, e.g. `SwapEffectUpgradeEnable=1;`. **Merge** the `key=value;` pairs: other keys (`AutoHDREnable=…;`, `VRROptimizeEnable=…;`) may exist; never overwrite the string. Per-app opt-out uses the same key, value name = full exe path. | Upgrades **DX10/DX11** blt-model windowed or borderless swapchains to flip model: lower latency, VRR, Auto HDR. Auto HDR forces it on. DX12 is excluded (already flip). | Helps only if CS2 runs **windowed or borderless on DX11**. In exclusive fullscreen it is irrelevant. https://support.microsoft.com/topic/3f006843-2c7e-4ed0-9a5e-f9389e535952 , https://devblogs.microsoft.com/directx/updates-in-graphics-and-gaming/ | Possible issues with old overlays | Restart game | A (borderless DX11) / C (fullscreen) | H |
| 8.4 | **Per-app GPU preference** | Same key. Value name = full path to `...\game\bin\win64\cs2.exe`, data `GpuPreference=2;` (0=let Windows decide, 1=power saving, 2=high performance). Merge with existing pairs. | Picks the adapter on **hybrid** systems (iGPU + dGPU laptops) | Critical on Optimus laptops (local check box is Intel UHD + NVIDIA). No-op on desktops with only a dGPU active. | None | Restart game | B | H |
| 8.5 | **Fullscreen optimizations (FSO) off** | `HKCU\Software\Microsoft\Windows NT\CurrentVersion\AppCompatFlags\Layers` value name = full cs2.exe path, data `~ DISABLEDXMAXIMIZEDWINDOWEDMODE` (merge with other flags, e.g. `~ HIGHDPIAWARE`). Same as the "Disable fullscreen optimizations" checkbox. | Forces true exclusive fullscreen (Legacy Flip) instead of FSO's DWM-managed Independent Flip | On Win10/11, FSO with Independent Flip is widely held to match FSE latency (**UNVERIFIED**; no primary measurement found). AveYo's launcher exposes an FSO toggle. Verify with the PresentMon `PresentMode` column. | Alt-tab slower; overlay issues | Restart game | C (verify via PresentMode) | M |
| 8.6 | **MMCSS SystemResponsiveness** | `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile` `SystemResponsiveness` DWORD | Percent of CPU reserved for low-priority tasks in MMCSS | **Microsoft: "values … below 10 and above 100 are clamped to 20"**, so the popular `0` is a no-op (=20, the default). 100 disables MMCSS (D). https://learn.microsoft.com/en-us/windows/win32/procthread/multimedia-class-scheduler-service | 100 breaks audio priority | No | **C (placebo)** | H |
| 8.7 | MMCSS `Tasks\Games` (`GPU Priority`, `Priority`, `Scheduling Category`, `SFIO Priority`) | `...\SystemProfile\Tasks\Games` | Applies only to threads that call `AvSetMmThreadCharacteristics("Games")`. Whether CS2 does is **UNVERIFIED**. Microsoft: "GPU Priority … not yet used"; "SFIO Priority … not used". | none | — | — | **C (placebo)** | H |
| 8.8 | `NetworkThrottlingIndex` | same key, DWORD; default commonly cited as 10 (**UNVERIFIED**), `0xFFFFFFFF` = off | Throttles non-multimedia network packet processing while MMCSS multimedia streams run. **Not documented on Learn.** | No CS2 evidence; CS2 traffic is tiny. Local check box shows `0xFFFFFFFF` (SystemResponsiveness 0) from prior tweaking. | Community reports of higher DPC on some NICs (**UNVERIFIED**) | No | C | M |
| 8.9 | `Win32PrioritySeparation` | `HKLM\SYSTEM\CurrentControlSet\Control\PriorityControl` DWORD; client default `2`. The UI "Adjust for best performance of: Programs" writes `0x26` (38) and "Background services" writes `0x18` (24); both values are **UNVERIFIED** community knowledge. | Quantum length and foreground boost | Foreground boost already applies by default. Custom values (`0x2A`, `0x28`, …) are unproven. | Possible input or audio side effects | No | C/E | M |
| 8.10 | **Timer resolution** | API `timeBeginPeriod`. Registry `HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\kernel` `GlobalTimerResolutionRequests` DWORD 1 (Win11 / Server 2022+). | Since Win10 2004, timer requests are **per-process**. Win11 additionally drops the guarantee for occluded or minimized windows. External "timer resolution" tools therefore do not affect CS2 unless the global key is set. https://learn.microsoft.com/en-us/windows/win32/api/timeapi/nf-timeapi-timebeginperiod | valleyofdoom calls the key a debugging aid (https://github.com/valleyofdoom/TimerResolution). Blur Busters users report "99% no difference". | Higher power use; Microsoft warns it "can reduce overall system performance" | Yes (key) | **E** (don't ship) | M |
| 8.11 | **Power plan** | `powercfg /list`, `/getactivescheme`, `/setactive <GUID>`. Balanced `381b4222-f694-41f0-9685-ff5bb260df2e`; High Performance `8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c`; Ultimate `e9a42b02-d5df-448d-aa00-03f14749eb61`, via `powercfg /duplicatescheme <GUID>`, which prints a **new** GUID: parse it, and `powercfg /delete` it on revert. | Minimum processor state, idle, core parking, EPP | Class B: desktop Zen 3 X3D boost is already aggressive on Balanced. Measure (A/B with PresentMon, 3 runs each). | Higher idle power and heat; can lower boost on thermally limited laptops | No | B | M |
| 8.12 | **Modern Standby limitation** | `powercfg /a` lists "Standby (S0 Low Power Idle)" (local check box) | Microsoft: "Devices that support Modern Standby only allow the Balanced power plan, or plans derived from Balanced." https://learn.microsoft.com/en-us/windows/win32/Power/power-policy-settings | On S0 systems, offer the **power mode slider "Best performance"** overlay (`ded574b5-45a0-4f42-8737-46345c09c238`) instead. There is no documented CLI; `powercfg` on this build has no overlay command, and the `PowerSetActiveOverlayScheme` export is undocumented. **Guide the user to Settings › System › Power › Power mode.** Never use `PlatformAoAcOverride`. | — | — | B | H |
| 8.13 | Core parking | `powercfg /setacvalueindex scheme_current sub_processor CPMINCORES 100` then `powercfg /setactive scheme_current`. Revert with the stored old value. | Keeps all cores unparked | Single-CCD CPUs (5700X3D, 5800X3D, 7800X3D, 9800X3D): no benefit expected. **Dual-CCD X3D: do not touch.** AMD's driver parks the non-V-Cache CCD on purpose, and forcing all cores on can push CS2 onto the wrong CCD. | Higher idle power | No | C / **D on dual-CCD X3D** | M |
| 8.14 | AMD Ryzen Balanced plan | Older AMD chipset drivers only; superseded on Win10 1903+ / Win11 | — | Do not install or recommend | — | — | C | M |
| 8.15 | **X3D specifics** | Detect via `Win32_Processor.Name` matching `X3D` | 5700X3D/5800X3D/7800X3D/9800X3D: single CCD, nothing needed. 7900X3D/7950X3D/9900X3D/9950X3D: require the AMD chipset driver (3D V-Cache Performance Optimizer + PPM Provisioning), **Game Mode on**, **Balanced plan**, and Game Bar recognizing cs2.exe. | Sources: https://hothardware.com/news/amds-chipset-driver-for-v-cache-cpus ; https://www.tomshardware.com/reviews/amd-ryzen-7-7800x3d-cpu-review/3 ; known mis-parking bug: https://github.com/SimonvBez/CPUSetSetter/issues/68 | Check service presence: `amd3dvcacheSvc` (**UNVERIFIED** name) | — | A (dual-CCD) | M |
| 8.16 | **IFEO priority** | `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Image File Execution Options\cs2.exe\PerfOptions` `CpuPriorityClass` DWORD (1 Idle, 2 Normal, **3 High**, 5 BelowNormal, 6 AboveNormal; 4 Realtime is not honored). | Sets the process base priority at creation. OS-level; does not touch game memory. | No rigorous FPS or latency data for CS2. Anti-cheat stance (VAC/FACEIT) **UNVERIFIED**. IFEO is a known malware persistence location; some EDR/AV products alert on IFEO writes. **Write only `PerfOptions\CpuPriorityClass`, never `Debugger` or `GlobalFlag`.** https://gist.github.com/HelderMagalhaes/899766e74da8cd3923fd47c41c07b320 | High priority can starve audio or input threads under load | Next launch | **E** (opt-in, "experimental") | L |

**Measure-don't-assume protocol (for 8.1, 8.5, 8.9, 8.11, 8.13, 8.16):**
1. Baseline: 3 PresentMon runs.
2. Apply the change, plus a reboot if required.
3. Run 3 more.
4. Keep the change only if the median P1 improves by more than max(3%, the run-to-run spread) and Avg does not regress.
5. Otherwise revert automatically.

Log everything in the state file.

---

## 9. Bottleneck and throttle detection

### 9.1 CPU vs GPU bound (per frame, from PresentMon)

Let `ft` = frameTimeMs, `gb` = gpuBusyMs, `cb` = cpuBusyMs.

| State | Rule (engineering heuristic, tune empirically) | Notes |
|---|---|---|
| GPU-bound | `gb >= 0.90*ft` for ≥ 70% of frames | PresentMon definition: GPUBusy = time at least one engine runs the process's work |
| CPU-bound | `gb < 0.75*ft` for ≥ 70% of frames | Typical for CS2 at 1024x768 on a 3070 |
| Frame-capped | Frame times cluster at `1000/fps_max` (stdev small) **and** `gb << ft` | Detect the `fps_max` cap (default 400) and Reflex/V-Sync caps; report "capped", not "CPU-bound". |
| Mixed | otherwise | Report the percentage split |

Add GPU utilization from `nvidia-smi utilization.gpu` as a secondary signal only; it is a sampled percentage and coarse.

Source for definitions: https://github.com/GameTechDev/PresentMon/blob/main/README-ConsoleApplication.md

### 9.2 GPU throttling

Sample nvidia-smi during the capture.

| Flag | Meaning |
|---|---|
| `clocks_event_reasons.sw_power_cap = Active` | At the power limit. Expected at a reduced PL; at stock it means power-limited. |
| `hw_thermal_slowdown` / `sw_thermal_slowdown` Active | Thermal throttling; check `temperature.gpu`. |
| `hw_power_brake_slowdown` | PSU or power brake. |
| `hw_slowdown` | Clocks halved or worse. **Red flag.** |
| `gpu_idle` | Ignore it. It is expected in CPU-bound CS2 between frames. |

### 9.3 CPU clocks and throttling (no driver)

| Signal | Source | Use |
|---|---|---|
| `\Processor Information(_Total)\% Processor Performance` | PDH (`PdhAddEnglishCounterW` handles localized Windows). Above 100% = boosting above base. | effective-clock ratio |
| `\Processor Information(_Total)\Processor Frequency` | PDH; nominal or base-ish MHz | Combine: effective MHz ≈ `Frequency × %Performance / 100` |
| `\Processor Information(*)\% Processor Utility` | PDH | per-core load, matches Task Manager |
| `\Processor Information(_Total)\% of Maximum Frequency` | PDH | Below 100 during load can indicate power or thermal limits. Ambiguous on its own. |
| `\Thermal Zone Information(*)\Temperature` / `% Passive Limit` | PDH, ACPI | `% Passive Limit < 100` = firmware passive cooling active. Often absent on desktops. |

Confidence M; counter names are standard, but behavior is platform-dependent. Use `PdhAddEnglishCounter` to avoid localization issues.

**CPU temperature:**
- `MSAcpi_ThermalZoneTemperature` (root\WMI, tenths of Kelvin) reports an **ACPI thermal zone**, often a static motherboard value or absent, and needs admin. It is **not** CPU die temperature. Do not show it as "CPU temp".
- Real die temperature (Ryzen Tctl via SMN, Intel via MSR `IA32_THERM_STATUS`) requires a **kernel driver**.
- WinRing0 (CVE-2020-14979) is flagged by Defender as `HackTool:Win32/Winring0` / `VulnerableDriver:WinNT/Winring0` since March 2025, and is on Microsoft's vulnerable-driver blocklist. Microsoft's suggested Defender exclusion **conflicts with the hard rules**: reject it. https://support.microsoft.com/windows/microsoft-defender-antivirus-alert-vulnerabledriver-winnt-winring0-eb057830-d77b-41a2-9a34-015a5d203c42
- **Recommendation:** ship no driver. Optionally read HWiNFO shared memory, or LibreHardwareMonitor's web server or WMI if the user already runs them. LHM has reportedly migrated to the PawnIO driver (**UNVERIFIED**).

---

## 10. RAM: XMP/EXPO, type, channels

WMI `Win32_PhysicalMemory`: https://learn.microsoft.com/en-us/windows/win32/cimwin32prov/win32-physicalmemory. SMBIOS Type 17: DMTF DSP0134, https://www.dmtf.org/standards/smbios.

| Field | Meaning / caveat |
|---|---|
| `SMBIOSMemoryType` | Raw SMBIOS type (Win10+). **26 (0x1A) = DDR4**, **34 (0x22) = DDR5**, 30 (0x1E) = LPDDR4, 35 (0x23) = LPDDR5, 24 (0x18) = DDR3. The Learn page lists values only up to 26; use DSP0134 for 34/35. `MemoryType` (CIM) is often **0** on modern systems (local check: 0). Do not use it. |
| `Speed` | Learn says "nanoseconds", which is **wrong**. Per SMBIOS 2.3+/3.x it is the **maximum capable speed in MT/s**. Usually the JEDEC SPD speed, but some BIOSes report the XMP speed. |
| `ConfiguredClockSpeed` | Configured speed. Learn says "MHz", but it is effectively **MT/s** (e.g. 3200 for DDR4-3200). 0 = unknown. |
| `BankLabel` / `DeviceLocator` | Vendor strings, e.g. "BANK 0" / "ChannelA-DIMM0", "P0 CHANNEL A" / "DIMM 1". Unreliable formats. |
| `Capacity` | bytes |

**XMP/EXPO heuristic (report as "likely", never certain):**

| Condition | Verdict |
|---|---|
| `Configured >` the CPU's **official max memory speed** (see the family table below) | XMP/EXPO (or a manual OC) **likely ON** |
| Desktop, and `Configured` is a low JEDEC default (DDR4 ≤ 2666, DDR5 = 4800), and the CPU's official max is higher. This fires even when `Speed == Configured`, because many boards report the JEDEC base in `Speed`. | XMP/EXPO **likely not enabled**. Suggest checking the BIOS. |
| `Configured < Speed`, and `Configured` is below the CPU's official max | XMP/EXPO **possibly OFF**. Suggest checking the BIOS. |
| `Configured < Speed`, but Configured = CPU max official speed (e.g. i7-10750H = 2933) | Platform limit, **not** XMP off. Local check box: Speed 3200, Configured 2933, CPU i7-10750H (max DDR4-2933). The naive rule gives a false positive here. |
| Laptops / SODIMM (`FormFactor` 12) | No XMP in most BIOSes. Do not nag. |
| 5700X3D reference | DDR4-3200/3600 CL16 is the sweet spot (FCLK 1:1). |

Official max memory speeds. These are from memory: confirm against AMD/Intel spec pages (**UNVERIFIED**) and ship them as a data table.

| CPU family | Official max |
|---|---|
| Zen 2 / Zen 3 (Ryzen 3000/5000 incl. 5700X3D/5800X3D) | DDR4-3200 |
| Zen 4 (Ryzen 7000) | DDR5-5200 |
| Zen 5 (Ryzen 9000) | DDR5-5600 |
| Intel 10th gen desktop | DDR4-2933 (i7/i9) / 2666 (i3/i5) |
| Intel 11th gen | DDR4-3200 |
| Intel 12th gen | DDR5-4800 / DDR4-3200 |
| Intel 13th/14th gen | DDR5-5600 / DDR4-3200 |
| Intel Core Ultra 200S (Arrow Lake) | DDR5-6400 |
| Unknown | Fall back to the JEDEC-bin rule; report "unknown". |

**Channels:**
- Count populated DIMMs (`Capacity > 0`).
- 1 DIMM = **single channel** (strong recommendation to add a second; class A for CPU-bound CS2).
- 2 DIMMs: parse `DeviceLocator`/`BankLabel` for distinct channel letters (A/B). If both are on the same channel letter, warn about likely single-channel (often a wrong-slot install: A1+A2 instead of A2+B2).
- 4 DIMMs = dual channel, 2DPC.
- DDR5 DIMMs have 2×32-bit sub-channels each; still count DIMMs per channel.
- Confidence M. Locator strings vary by vendor.

---

## 11. CS2 config files

### 11.1 Locations and format

| File | Path | Notes |
|---|---|---|
| Video settings | `<Steam>\userdata\<AccountID>\730\local\cfg\cs2_video.txt` | KeyValues text, root block `"video.cfg" { "Version" "<n>" … "setting.<key>" "<value>" }`. Steam path: `HKCU\Software\Valve\Steam\SteamPath`. Active user: `HKCU\Software\Valve\Steam\ActiveProcess\ActiveUser` (AccountID = SteamID3), or `config\loginusers.vdf` `MostRecent=1` (SteamID64 − 76561197960265728). Source: https://github.com/AveYo/Gaming/blob/main/CS2_launcher.bat |
| Machine convars | same folder, `cs2_machine_convars.vcfg` | `"config" { "convars" { … } }`. Holds `fps_max`, `fps_max_ui`, `r_player_visibility_mode` (Boost Player Contrast), `r_fullscreen_gamma` |
| User convars | `cs2_user_convars_0_slot0.vcfg` | |
| Defaults shipped by Valve | `game\csgo\pak01_dir\cfg\video_defaults_0..3.txt` (inside VPK), `video_version.txt` (Version 17 as of 2026-11), `game\csgo\gameinfo.gi` | Tracked at https://github.com/SteamTracking/GameTracking-CS2 (commit 2026-11-11) |

**Write policy:**
- Only edit `cs2_video.txt` while CS2 is **not running**.
- Back up the file first.
- Steam Cloud may sync it; AveYo and Steam forums advise care. Re-read the file after the first launch to confirm the change stuck.
- Never touch the `game\` folder.

**Warning:** many GitHub "video.txt" files contain `r_citadel_*`, `setting.r_shadows`, `setting.r_dashboard_render_quality` and similar keys. Those are **Deadlock** configs. Do not use them for CS2.

### 11.2 Keys (from Valve's `video_defaults_*.txt` plus AveYo's annotations)

| UI setting | Key | Values | Perf impact | Competitive note |
|---|---|---|---|---|
| Resolution | `setting.defaultres`, `setting.defaultresheight` | px | Big when GPU-bound; minor when CPU-bound | |
| Aspect ratio | `setting.aspectratiomode` | 0 = 4:3, 1 = 16:9, 2 = 16:10, 3 = wider than 16:9 (AveYo mapping) | — | |
| Display mode | `setting.fullscreen` (1 = exclusive), `setting.coop_fullscreen` (1 = fullscreen windowed), `setting.nowindowborder` | | Exclusive gives Legacy/Independent Flip | Verify with PresentMode |
| Refresh rate | `setting.refreshrate_numerator` / `setting.refreshrate_denominator` | e.g. 240 / 1 | — | Must match the monitor max |
| Monitor | `setting.monitor_index` | | | |
| Minimize on focus loss | `setting.fullscreen_min_on_focus_loss` | 0/1 | | |
| V-Sync | `setting.mat_vsync` | 0 / 1 | V-Sync on adds latency | 0 |
| NVIDIA Reflex | `setting.r_low_latency` | 0 off, 1 on, 2 on+boost | Lower latency | 1 |
| MSAA | `setting.msaa_samples` | 0/2/4/8 | Moderate GPU cost | 2–4x common for clarity |
| CMAA | `setting.r_csgo_cmaa_enable` | 0/1 | small | |
| Global shadow quality | `setting.videocfg_shadow_quality` | 0 low … 3 very high | CPU + GPU cost | High is popular for seeing player shadows; preference |
| Dynamic shadows | `setting.videocfg_dynamic_shadows` | 0/1 | | AveYo: "must have for competitive play" (1) |
| Model/texture detail | `setting.videocfg_texture_detail` | 0–2 | VRAM; low FPS impact | |
| Texture filtering | `setting.r_texturefilteringquality` | 1 trilinear, 3 AF4x, 5 AF16x (AveYo); 0 = bilinear is inferred (**UNVERIFIED**) | negligible | |
| Shader detail | `setting.shaderquality` | 0/1 | small–moderate | |
| Particle detail | `setting.videocfg_particle_detail` | 0–3 | smokes and molotovs | |
| Ambient occlusion | `setting.videocfg_ao_detail` | 0–3 | moderate GPU | Off is common |
| Parallax occlusion | `setting.videocfg_parallax_detail` | 0/1 | small | |
| HDR | `setting.videocfg_hdr_detail` | -1 quality, 3 performance | small | |
| FSR | `setting.videocfg_fsr_detail` | 0 off, 2 quality, 3 balanced, 4 perf (AveYo) | Lowers GPU load; blurs | Off at 1024x768 |
| Boost player contrast | `r_player_visibility_mode` (machine convars) | 0/1 | Small GPU cost (**UNVERIFIED** magnitude; reports of a few %) | Most pros keep it on for visibility |
| Max FPS (game) | `fps_max` (machine convars) | default **400** (gameinfo.gi), 0 = unlimited | A cap hides CPU headroom | Detect `ft ≈ 1000/fps_max` |
| Max FPS (menu) | `fps_max_ui` | gameinfo.gi default 200 (older files show 120) | menu only | |
| Launch options | `-noreflex`, `-noantilag`, `-fullscreen`/`-coop_fullscreen`, `-width/-height/-refresh`, `-sdl_displayindex`, `-allow_third_party_software` (lets OBS/RTSS hook, may affect trust factor) | | | Source: AveYo launcher |

### 11.3 What matters (CS2 at 1024x768, 5700X3D + 3070)

| Setting | Class | Rationale |
|---|---|---|
| Reflex On | A | Documented latency reduction |
| V-Sync off (or G-SYNC + NVCP V-Sync + Reflex cap) | A | NVIDIA guide |
| Exclusive fullscreen (or verified Independent Flip) | A | NVIDIA: fullscreen "bypass[es] the windows compositor" |
| `fps_max` 0 or a high cap vs 400 default | B | Only matters if the system exceeds 400. A stable cap (e.g. just below the 1% low ceiling) can improve frame pacing. Measure. |
| MSAA, AO, shadows, particles | B | GPU-bound systems only. On the reference box the GPU is mostly idle-ish, so this is visual preference. |
| Boost player contrast | C (perf) / visibility preference | |
| Texture filtering, texture detail | C | |

### 11.4 Pro trends (ProSettings.net aggregate, via secondary citations)

- **1280x960 4:3 stretched is the dominant choice**: about 53–61% of pros. 1024x768 is about 15%, 1920x1080 about 13%.
- 4:3 overall is about 59–78% depending on source and date. Stretched far outnumbers black bars (about 59% vs 16% in one snapshot).

Figures vary by database snapshot (820–920 players, 2026). Sources: https://prosettings.net/blog/cs2-resolutions/ ; https://www.steamdb.com/en/articles/cs2-best-settings-for-competitive ; https://turbosmurfs.gg/article/best-cs2-resolution ; https://blix.gg/?p=3679 . Direct fetch of the prosettings list page failed (404), so exact current percentages are **UNVERIFIED**.

---

## 12. Master classification table

| Change | Class | Ship in v1? | Revert |
|---|---|---|---|
| PresentMon capture + Avg/P1/P0.1 + bottleneck/cap/PresentMode report | A | Yes (core) | n/a |
| nvidia-smi telemetry + throttle reasons | A | Yes | n/a |
| Latest-driver check (NVIDIA API, AMD link) | A/B | Yes | n/a |
| Reflex on / V-Sync off via cs2_video.txt | A | Yes (game closed, backup) | restore file |
| Windowed-games optimization (only if borderless DX11) | A/C | Yes (merge string) | restore string |
| GPU preference=2 (hybrid only) | B | Yes | restore value |
| Game Mode on | C (A for dual-CCD X3D) | Yes (on, default) | restore |
| GPU efficiency profile (`-lgc` + `-pl`) when CPU-bound | B | Opt-in | `-rgc`, `-pl default` |
| High Perf / Ultimate plan (non-S0 only) | B | Opt-in + measure | setactive old, delete dup |
| HAGS toggle | C/E | Opt-in + measure + reboot | restore value |
| FSO disable | C | Opt-in, verify via PresentMode | delete value |
| Shader cache clear | C/D | Troubleshooting only | none (regenerates) |
| Core parking (CPMINCORES) | C / D (dual-CCD X3D) | No (except diagnostics) | restore index |
| SystemResponsiveness / NetworkThrottlingIndex / Tasks\Games | C (placebo) | **No**. Detect and offer to *restore defaults* if tweaked. | — |
| Win32PrioritySeparation custom | C/E | No | — |
| GlobalTimerResolutionRequests | E | No | — |
| IFEO CpuPriorityClass=3 | E | Opt-in "experimental", anti-cheat UNVERIFIED | delete key |
| Afterburner curve undervolt | B | Guide only (manual) | user resets |
| Kernel-driver temps (WinRing0 etc.) | D (security) | **Never** | — |
| Editing gameinfo.gi / game files | D (integrity, overwritten) | **Never** | — |
