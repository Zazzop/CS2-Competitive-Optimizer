# Benchmark methodology

cs2opt never reports an FPS number it did not measure. Every frame-rate figure comes from a PresentMon capture of the real `cs2.exe` process on your PC. Synthetic or derived values are labelled as such.

## 1. Capture backbone: PresentMon

[PresentMon](https://github.com/GameTechDev/PresentMon) is Intel's open-source ETW-based frame capture tool. CapFrameX and other tools build on the same technology.

| Item | Value |
|---|---|
| Version pinned | 2.6.1 console build, `PresentMon-2.6.1-x64.exe` |
| Download | `cs2opt tools fetch presentmon`: explicit download only, verified against a pinned SHA-256 and stored in `%LOCALAPPDATA%\CS2Optimizer\tools` |
| Rights | Administrator, or membership in the *Performance Log Users* group (ETW real-time session) |
| Command line | `--process_name cs2.exe --output_file <csv> --timed N --delay 5 --terminate_after_timed --no_console_stats --stop_existing_session --session_name CS2Optimizer` |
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
| P0.1 | R-8 quantile at p = 0.001 | Meaningful only with ≥ 3000 frames |
| 1% low average | `1000 / mean(ft ≥ Q(ft, 0.99))` | "Average of the worst 1%" definition |
| 0.1% low average | Same at 0.999 | |
| Min FPS | `1000 / max(ft)` | Single worst frame; very noisy |
| Frame time avg / stddev / variance | Standard sample statistics on `ft` | Consistency |
| Spikes | Frames with `ft > max(2 × median, 8 ms)` | Stutter count and spikes per minute |
| CPU/GPU bound | Per frame: `MsGPUBusy / ft ≥ 0.90` GPU-bound, `< 0.75` CPU/engine-bound, otherwise mixed. ≥ 70% GPU-bound frames ⇒ "GPU-bound" | From PresentMon's GPU busy time |
| Frame cap detected | ≥ 80% of frames within ±3% of the median **and** median GPU busy < 75% of frame time | Cap from `fps_max` (CS2 default **400**), V-Sync, Reflex/G-SYNC auto-cap or an external limiter |
| PresentMode | Distribution of `PresentMode` | `Hardware: Legacy/Independent Flip` = no compositor; `Composed:*` = DWM adds latency |
| Click-to-photon | `MsClickToPhotonLatency`, if present | Software-visible latency only: excludes mouse and display hardware |

R-8 quantile: `h = (N + 1/3)·p + 1/3`, interpolated on the sorted series. This matches CapFrameX ([FrametimeStatisticProvider.cs](https://github.com/CXWorld/CapFrameX/blob/master/source/CapFrameX.Statistics.NetStandard/FrametimeStatisticProvider.cs)).

## 3. Telemetry sampled during a capture

| Metric | Source | Availability |
|---|---|---|
| CPU utilisation, effective clock | PDH `\Processor Information(_Total)\% Processor Utility` / `% Processor Performance` × base clock | All CPUs |
| RAM used | `GlobalMemoryStatusEx` | All |
| GPU utilisation, temperature, clocks, power, VRAM, throttle reasons | `nvidia-smi --query-gpu=... -lms` | NVIDIA only. AMD/Intel GPU values are reported as *unavailable*, not guessed. |
| CPU temperature | **Not collected.** Reading it needs a kernel driver (for example WinRing0, which is flagged as vulnerable). cs2opt ships no driver. | Use HWiNFO alongside if needed. |
| GPU voltage | **Not available** through any documented NVIDIA interface on GeForce | |

## 4. Reproducible procedure

1. Close background applications you do not normally run while playing. Plug in laptops.
2. Start CS2 and load the same map in the same way every time. Use a practice server with bots kicked (`bot_kick`), or the community benchmark map if it is available (Workshop 3240880604; its availability is not guaranteed).
3. Stand at the same spot and follow the same route or view. Wait for shaders to compile: play one warm-up round.
4. Run `cs2opt benchmark run --runs 3 --duration 60 --label baseline`. That gives 3 × 60 s captures with a 5 s delay each.
5. Change one thing at a time, for example `cs2opt pro apply low-latency --apply`.
6. Run `cs2opt benchmark run --runs 3 --duration 60 --label after-change`.
7. Run `cs2opt benchmark compare <baseline> <after>`.

**Noise rule:** a difference is reported as real only when it exceeds both 3% and the spread between runs of the same label. Otherwise it is labelled *noise*.

## 5. Before/after test matrix

| Stage | What changes | Command |
|---|---|---|
| Baseline | Nothing | `benchmark run --label baseline` |
| Windows optimisation | `windows tweaks apply --profile safe` | `benchmark run --label windows` |
| GPU optimisation | Game Mode, HAGS (only if measured), efficiency profile (only if CPU-bound) | `benchmark run --label gpu` |
| Network optimisation | Network changes do not affect FPS. Measure them with `network ping` / `network bufferbloat` | `network ping --pop <yours> --count 200 --out net-after.csv` |
| Combined competitive profile | `optimize --profile competitive --apply` | `benchmark run --label combined` |

## 6. Manual sessions

`cs2opt benchmark start --label X` starts a background capture. Play normally, for example a deathmatch. `cs2opt benchmark stop` ends it and analyses the file. Use this for match-like load, which a fixed route cannot reproduce; expect more variance.

## 7. Limits

- Input latency end to end (mouse to photon) can only be measured with hardware such as NVIDIA LDAT or a high-speed camera. PresentMon's click-to-photon covers the software part only.
- FPS in a live 5v5 match differs from a practice server. Compare like with like.
- A measured result is valid only for the PC it was measured on.
