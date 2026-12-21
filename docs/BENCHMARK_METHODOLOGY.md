# Benchmark methodology

cs2opt never reports an FPS number it did not measure. Every frame-rate figure comes from a PresentMon capture of the real `cs2.exe` process on your PC. Synthetic or derived values are labelled as such.

## 1. Capture backbone: PresentMon

[PresentMon](https://github.com/GameTechDev/PresentMon) is Intel's open-source ETW-based frame capture tool. CapFrameX and other tools build on the same technology.

| Item | Value |
|---|---|
| Version pinned | 2.6.1 console build, `PresentMon-2.6.1-x64.exe` |
| Download | `cs2opt tools fetch presentmon`: explicit download only, verified against a pinned SHA-256 and stored in `%LOCALAPPDATA%\CS2Optimizer\tools` |
| Rights | Administrator, or membership in the *Performance Log Users* group (ETW real-time session) |
| Command line | `--process_name cs2.exe --output_file <csv> --timed N --delay 10 --terminate_after_timed --no_console_stats --stop_existing_session --session_name CS2Optimizer` |
| Session name | Fixed (`CS2Optimizer`), so a crashed capture is cleaned up by `--stop_existing_session` on the next run |
| Encoding | BOM sniffed: UTF-8 (2.6.x) or UTF-16LE (older builds) |
| Columns | Parsed **by header name**, because names depend on PresentMon mode (`MsBetweenPresents` / `FrameTime` / `msBetweenPresents`) |

Source: [PresentMon console README](https://github.com/GameTechDev/PresentMon/blob/main/README-ConsoleApplication.md) and `CsvOutput.cpp` at tag v2.6.1.

## 2. Metrics and formulas

Let `ft[i]` be the frame time in ms and N the frame count, computed on the `cs2.exe` swap chain with the most frames.

| Metric | Formula | Notes |
|---|---|---|
| Average FPS | `N · 1000 / Σft` | Not the mean of per-frame FPS, which is biased high. Same as CapFrameX. |
| P1 ("1% low", percentile) | R-8 quantile of `1000/ft` at p = 0.01 | CapFrameX `P1` |
| P0.1 | R-8 quantile at p = 0.001 | Meaningful only with ≥ 3000 frames; the tool says so below that |
| 1% low average | `1000 / mean(ft ≥ Q(ft, 0.99))` | "Average of the worst 1%" definition |
| 0.1% low average | Same at 0.999 | |
| Min FPS | `1000 / max(ft)` | Single worst frame; very noisy |
| Frame time avg / stddev / variance | Standard sample statistics on `ft` | Consistency |
| Spikes | Frames with `ft > max(2 × median, 8 ms)` | Stutter count and spikes per minute |
| CPU/GPU bound | Per frame: `MsGPUBusy / ft ≥ 0.90` GPU-bound, `< 0.75` CPU/engine-bound, otherwise mixed. ≥ 70% GPU-bound frames ⇒ "GPU-bound" | From PresentMon's GPU busy time. With HAGS on, PresentMon reads that time too high, so the split is a rough guide |
| Frame cap detected | ≥ 80% of frames within ±3% of the median **and** median GPU busy < 75% of frame time | Cap from `fps_max` (CS2 default **400**), V-Sync, Reflex/G-SYNC auto-cap or an external limiter |
| PresentMode | Distribution of `PresentMode` | `Hardware: Legacy/Independent Flip` = no compositor; `Composed:*` = DWM adds latency |
| Input latency | Median of `MsAllInputToPhotonLatency` over the frames that had keyboard or mouse input | Software part only: it starts when Windows sees the input and ends when the frame is displayed. No mouse, USB, scan-out or pixel time. It does not depend on Reflex markers, so it can compare Reflex with `-noreflex` |
| Click-to-photon | `MsClickToPhotonLatency`, if present | The same for mouse clicks only; usually too few samples |

R-8 quantile: `h = (N + 1/3)·p + 1/3`, interpolated on the sorted series. This matches CapFrameX ([FrametimeStatisticProvider.cs](https://github.com/CXWorld/CapFrameX/blob/master/source/CapFrameX.Statistics.NetStandard/FrametimeStatisticProvider.cs)).

## 3. Telemetry sampled during a capture

| Metric | Source | Availability |
|---|---|---|
| CPU utilisation, effective clock | PDH `\Processor Information(_Total)\% Processor Utility` / `% Processor Performance` × base clock | All CPUs |
| RAM used | `GlobalMemoryStatusEx` | All |
| GPU utilisation, temperature, clocks, power, VRAM, throttle reasons | `nvidia-smi --query-gpu=... -lms` | NVIDIA only. AMD/Intel GPU values are reported as *unavailable*, not guessed. |
| CPU temperature | **Not collected.** Reading it needs a kernel driver (for example WinRing0, which is flagged as vulnerable). cs2opt ships no driver. | Use HWiNFO alongside if needed. |
| GPU voltage | **Not available** through any documented NVIDIA interface on GeForce | |

### What each capture remembers

Every capture stores the boot time, Windows build, GPU driver, CS2 build, resolution, refresh rate, HAGS state and power plan. They come from the registry and from Steam's and CS2's own text files, without opening the game process. `benchmark compare` lists every one of them that is not the same on both sides.

## 4. Reproducible procedure

1. Restart Windows and wait about 5 minutes after sign-in. Close what you do not normally run while playing. Plug in laptops.
2. Load the same map the same way every time: a practice server with bots kicked (`bot_kick`), or the community map "CS2 FPS Benchmark Dust2" (`map_workshop 3240880604` in the CS2 console, used by players in December 2026). Compare results from that map only with your own.
3. For the test, set `fps_max 0` in the main menu yourself (CS2 ignores the command while you are on a server). A frame cap hides every gain. The tool never changes it.
4. Play one warm-up run and throw it away: shaders compile and clocks settle.
5. `cs2opt benchmark run --runs 5 --duration 60 --label before`. The tool waits for Enter before each new run, so that you can go back to the start of the route. `--gap 45` waits 45 seconds instead of asking.
6. Change **one** thing. Restart if it needs a restart.
7. `cs2opt benchmark run --runs 5 --duration 60 --label after`.
8. `cs2opt benchmark compare before after`.
9. To be sure, go back and forth: undo, restart, 5 more runs as `before`; apply, restart, 5 more runs as `after`. The same labels add up.

The first time, measure `before` twice under two labels and compare them. Nothing changed, so what you see is the noise of your PC.

### How the comparison decides

**One run is one sample.** The 20,000 or more frames inside a run share one boot, one route and one moment. They say nothing about how much two runs differ, so the tool never derives noise from them.

- Both sides are compared with Welch's t interval on the logarithm of each run's value, at 95%. The result is a change in percent with a range.
- `better` or `worse`: the whole range lies on one side of zero. `unclear`: it does not. `too-few-runs`: fewer than 3 runs on a side. `info`: shown, never judged.
- Judged are average FPS, P1 and, with at least 200 samples in every run, input latency. P0.1, the low averages, the standard deviation and spikes rest on a handful of frames and are information only.
- The plain sentence under the table uses average FPS and P1. When nothing is proven, it names the smallest change these runs would have shown about 80% of the time. "Not proven" does not mean "no effect".

Smallest change that shows up about 80% of the time (own simulation of this method), by how much your runs differ (standard deviation):

| Spread between runs | 3 runs per side | 5 runs per side | 8 runs per side |
|---|---|---|---|
| 1% | 4% | 2% | 1.5% |
| 2% | 8% | 4% | 3% |
| 3% | 12% | 6% | 4.5% |

Why not a fixed "3% rule": in a simulation with a run-to-run spread of 2% and **no** real change, single runs differed by more than 3% in 29% of cases. The interval above gave 3 to 5% false alarms with 3 to 8 runs, which is what "95%" promises.

**A different boot can shift FPS by itself**, and more runs in the same boot cannot show that. When one side was measured in a single boot the tool says so; with two or more boots per side it reports in how many rounds the direction held.

## 5. Before/after test matrix

| Stage | What changes | Command |
|---|---|---|
| Baseline | Nothing | `benchmark run --runs 5 --label before` |
| Windows optimisation | `windows tweaks apply --profile safe` | `benchmark run --runs 5 --label windows` |
| GPU optimisation | HAGS or an efficiency profile, one at a time | `benchmark run --runs 5 --label gpu` |
| Reflex or `-noreflex` | One launch option, plus the driver's Low Latency Mode | `benchmark run --runs 5 --label noreflex` |
| Network optimisation | Network changes do not affect FPS. Measure them with `network ping` / `network bufferbloat` | `network ping --pop <yours> --count 200 --out net-after.csv` |
| Combined profile | `optimize --profile competitive --apply` | `benchmark run --runs 5 --label combined` |

## 6. Manual sessions

`cs2opt benchmark start --label X` starts a background capture. Play normally, for example a deathmatch. `cs2opt benchmark stop` ends it and analyses the file. Use this for match-like load, which a fixed route cannot reproduce; expect more variance.

## 7. Anti-cheat

PresentMon reads Windows event tracing. It does not open, read or inject into the game process. Neither FACEIT nor Valve publishes a statement about PresentMon, so there is no official "allowed": measure on a local map, not in a match. It does not need `-allow_third_party_software`.

## 8. Limits

- Input latency end to end (mouse to photon) can only be measured with hardware such as NVIDIA LDAT or a high-speed camera. PresentMon's input latency covers the software part only.
- FPS in a live 5v5 match differs from a practice server. Compare like with like.
- A measured result is valid only for the PC it was measured on.
