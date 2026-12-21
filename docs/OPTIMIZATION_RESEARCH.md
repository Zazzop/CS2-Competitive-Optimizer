# Optimization research

This document is the evidence base for every change cs2opt can make. Three research tracks produced it, each with inline source URLs:

| Track | Full report |
|---|---|
| GPU, CPU, Windows performance, benchmarking, CS2 config | [research/gpu-windows-performance.md](research/gpu-windows-performance.md) |
| CS2 networking, SDR, latency, bufferbloat, DNS, WARP, NIC | [research/network.md](research/network.md) |
| Windows services, tasks, startup, debloat, repair, USB, rollback, anti-cheat | [research/windows-systems.md](research/windows-systems.md) |
| Machine-readable registry tweak catalog (29 entries, 3 retired) | [research/tweaks.json](research/tweaks.json) |
| Valve SDR relay config snapshot (2026-12-16) | [research/sdrconfig-sample.json](research/sdrconfig-sample.json) |

Research date: 2026-12-16, corrected on 2026-12-21. The corrections are listed at the top of each report. Valve, NVIDIA and Microsoft change behaviour with updates; re-verify the items marked UNVERIFIED in the reports before relying on them.

## Classification

| Class | Meaning | How cs2opt treats it |
|---|---|---|
| **A** | Proven benefit (documented by vendor, or reproducible) | Recommended; included in `optimize` |
| **B** | Hardware-dependent benefit | Recommended only when detection says it applies; measure |
| **C** | Neutral / negligible | Not applied; listed with `recommend --all` |
| **D** | Potential regression | Never applied automatically; warned about if found |
| **E** | Experimental | Opt-in only, behind an explicit flag, with a warning |

Confidence: **High** = primary source or observed; **Med** = primary source for the mechanism, effect on CS2 inferred; **Low** = community evidence only.

## Myths cs2opt deliberately does not apply

| Popular tweak | Finding | Source |
|---|---|---|
| `SystemResponsiveness = 0` | Windows clamps values < 10 to 20, the default, so this is a placebo | [Microsoft Learn: MMCSS](https://learn.microsoft.com/en-us/windows/win32/procthread/multimedia-class-scheduler-service) |
| MMCSS `Tasks\Games` "GPU Priority" | Documented as "not yet used" | same |
| `NetworkThrottlingIndex = FFFFFFFF` | Only throttles while MMCSS multimedia playback is active; CS2 sends 64–128 packets/s, well under the 10k pps cap | network §7.4 |
| Nagle / `TcpAckFrequency` / `TCPNoDelay` | TCP only; CS2 game traffic is UDP | network §7.4 |
| `-threads N`, `-high`, `-novid`, `+cl_updaterate` launch options | Redundant or ignored in CS2 | [Launch options](#launch-options) |
| bcdedit timer tweaks | Microsoft marks them "should only be used for debugging". FACEIT support asks players to turn `useplatformclock` off. `scan` as administrator warns when one is set | [Microsoft](https://learn.microsoft.com/en-us/windows-hardware/drivers/devtest/bcdedit--set), [FACEIT](https://support.faceit.com/hc/en-us/articles/14605964372124) |
| Disabling VBS | FACEIT needs it for some accounts, and it protects Windows | windows §15–16 |
| Kernel-driver CPU temperature readers (WinRing0) | On Microsoft's vulnerable driver blocklist | gpu §9.3 |
| "CS2 video.txt" files from GitHub with `r_citadel_*` keys | Deadlock configs, not CS2 | gpu §11 |
| DNS change to lower in-game ping | DNS affects name resolution only, never an established game connection | network §5 |

## GPU, CPU and Windows performance

| Change | Class | Applied by | Revert |
|---|---|---|---|
| PresentMon capture: Avg / P1 / P0.1 / bottleneck / cap / PresentMode | A | `benchmark` | n/a |
| nvidia-smi telemetry + throttle reasons | A | `gpu telemetry`, `gpu vf` | n/a |
| Latest-driver check (NVIDIA lookup; AMD/Intel link) | A/B | `gpu driver` | n/a |
| Reflex On, V-Sync off (cs2_video.txt) | A | `pro apply` | file restore |
| Exclusive fullscreen (cs2_video.txt) | B: average FPS +0.9% against borderless in one test, which is noise; latency depends on PresentMode | `pro apply` | file restore |
| Refresh rate = monitor maximum | A | `pro apply`, `cs2 video analyze` | file restore |
| Windowed-games optimization (borderless DX11 only; merge string) | C, no CS2 measurement | `gpu hwaccel`, tweaks | restore value |
| Per-app GPU preference = high performance (hybrid laptops only) | B | `gpu hwaccel` | restore value |
| Game Mode on (needed for dual-CCD X3D core parking) | C (A for dual-CCD X3D) | `gpu gamemode` | restore value |
| GPU efficiency profile (`nvidia-smi -lgc` + `-pl`) when CPU-bound | B | `gpu undervolt --apply` (opt-in) | `-rgc`, default `-pl`; lost on reboot |
| V/F curve undervolt | B | `gpu undervolt --guide` (manual Afterburner workflow) | user |
| High Performance / Ultimate power plan (not on Modern Standby, not on X3D CPUs with two core groups) | C: equal to Balanced in one CS2 test (7800X3D, April 2026) | `power set` (opt-in, measure) | previous plan restored |
| HAGS toggle | C/E: +0.7% average FPS with it on in one CS2 test (RX 9070 XT, April 2026), which is noise | `gpu hags` (opt-in, measure, reboot) | restore value |
| Shader cache clear | C/D | `gpu shadercache --clear` (troubleshooting only) | regenerates; temporary stutter |
| `fps_max` cap below P1 for stable pacing | B | `pro apply stable-frametime --fps-cap N` | file restore |
| IFEO `CpuPriorityClass` for cs2.exe | E | `system processes --priority --persist` (experimental) | delete key |
| Core parking, Win32PrioritySeparation, GlobalTimerResolutionRequests, PowerThrottlingOff, SystemResponsiveness | C/E | not applied (the last three were offered until 1.0.0 and can still be rolled back) | n/a |

Details: [research/gpu-windows-performance.md §12](research/gpu-windows-performance.md).

## Network

| Change | Class | Confidence | Applied by |
|---|---|---|---|
| Relay ping matrix (ICMP to Valve SDR relays) | A (diagnostic) | High | `network servers`, `network ping` |
| Bufferbloat test (Waveform-style idle / download / upload) | A (diagnostic) | High | `network bufferbloat` |
| Router SQM (fq_codel/CAKE) when bufferbloat is graded C or worse | A | High | advice only (router-side) |
| Use Ethernet instead of Wi-Fi | A | High | advice (`network analyze`) |
| NIC power-off disabled | B | Med | `network nic tune` |
| EEE / Green Ethernet off | B | Low | `network nic tune` |
| Interrupt moderation off | B/E | Med | `network nic tune --experimental` |
| QoS DSCP 46 for cs2.exe | B/E | Low | not applied by default. Microsoft maps DSCP 46 to the Wi-Fi *video* queue, not voice; it only marks your upload |
| POP blocker (exact relay IPs only, never Steam CM IPs, ≥ 2 POPs kept) | E | Med | `network blocker` (opt-in) |
| Cloudflare WARP | E | Low | `network warp` (measured comparison only) |
| DNS change | C (for in-game latency) | High | `network dns set` (opt-in) |
| Flow control, jumbo frames, TCP tunables, Nagle | C | High | not applied |
| RSS off, forced speed/duplex | D | High | never |
| Winsock / IP reset | D (repair only) | High | `network reset` (explicit) |

**Key safety finding:** Steam login (CM) servers sit inside the same address blocks as SDR relays, sometimes between two relay IPs. For example, Amsterdam relays are `155.133.248.36/.37/.40/.41` while CM servers are `.38/.39/.42/.43`. The blocker therefore blocks only exact relay IPs from a freshly fetched config, refuses any CM IP, and keeps at least 2 POPs reachable. Details: [research/network.md §1.6, §10](research/network.md).

## Windows

The catalog offers 29 registry tweaks (A: 3, B: 8, C: 18). Three more are retired: they are no longer offered, but a change made by an older version can still be rolled back. The research report (`windows-systems.md` §0) used "D" for privacy/UI tweaks with no FPS effect; in the shipped catalog those were remapped to this project's A–E scale (no performance effect = C). Each has a description, mechanism, impact, risk, reversibility, sources and confidence. `optimize` applies the **safe** profile, classes A/B only. Tweaks marked `COMPUTED` are never written blindly:

- accessibility hotkey flags: only bit 0x4 is cleared, and only when the value is still the Windows default;
- `DirectXUserGlobalSettings`: merged token-by-token.

Must-not-touch lists (services, tasks, Appx, devices): [research/windows-systems.md §2, §3, §6, §11](research/windows-systems.md). They include FACEIT/Vanguard/EAC/BattlEye services, Windows Update, Defender, firewall, audio, Bluetooth, PPPoE dependencies (RasMan/SstpSvc), Xbox identity/Game Bar (needed for X3D core parking), the Store and winget, and `ScheduledDefrag` (SSD TRIM).

## Launch options

CS2 is a Source 2 game. Most "best launch options" lists date from CS:GO (Source 1) and are ignored or harmful in CS2.

| Option | Verdict | Class | Reason |
|---|---|---|---|
| `-refresh N` / `-freq N` | useful | B | Forces the refresh rate when CS2 picks a lower one |
| `-fullscreen`, `-coop_fullscreen`, `-sw`, `-w/-h`, `-sdl_displayindex` | neutral | C | Same as the in-game settings |
| `-vulkan` | neutral | E | Hardware/driver dependent: benchmark both renderers |
| `+exec autoexec` | neutral | C | Fine if you keep an autoexec |
| `-noreflex` | neutral | E | Turns NVIDIA Reflex off. Evidence is mixed: NVIDIA measured lower latency with Reflex, some players measured better 1% lows without it. cs2opt never removes it. Without Reflex, the driver's Low Latency Mode matters |
| `-noantilag` | neutral | E | Turns AMD Anti-Lag 2 off. One 2026 test: about 4% more average FPS, equal 1% lows; latency was not measured. Never removed |
| `-allow_third_party_software` | harmful | D | Allows injection and disables trusted mode. PresentMon does not need it |
| `-insecure` | harmful | D | Disables VAC: no matchmaking |
| `-threads N` | redundant | C | No measured benefit; the engine sizes its own thread pools |
| `-high` | redundant | C | +0.2% average FPS in one 2026 test, which is noise; may starve audio/input threads |
| `-novid`, `-nojoy`, `-tickrate`, `+rate`, `+fps_max` | redundant | C | No effect in CS2, or better set elsewhere |
| `+cl_updaterate`, `+cl_cmdrate`, `+cl_interp*`, `+mat_queue_mode`, `-d3d9ex`, `-processheap`, `-noforcemaccel` … | deprecated | C | CS:GO / Source 1 only |

Sources: [Valve: Command line options (Source 2)](https://developer.valvesoftware.com/wiki/Command_line_options_(Source_2)), [AveYo CS2 launcher](https://github.com/AveYo/Gaming/blob/main/CS2_launcher.bat), [Steam support: trusted mode](https://help.steampowered.com/faqs/view/09A0-4879-4353-EF95). Options not in the catalog are reported as *unknown* and kept; cs2opt does not guess.

## Config commands that no longer work

`cs2 integrity` reads `autoexec.cfg`, the binds in it and the files it execs, and reports commands that do nothing in CS2 together with their replacement. The list ([`internal/cs2/convars.go`](../internal/cs2/convars.go)) was checked on 2026-12-21 against SteamDatabase's [convar dump](https://github.com/SteamDatabase/GameTracking-CS2/blob/master/DumpSource2/convars.txt) of CS2 1.42.0.2 (2026-12-16). Most common:

| Old command | Now |
|---|---|
| `cl_crosshairsize`, `cl_crosshairthickness`, `cl_crosshairgap` | `cl_crosshair_length`, `cl_crosshair_thickness`, `cl_crosshair_gap`, in pixels. The CS:GO-style values stopped working with the crosshair rework of September 2026 |
| `cl_crosshairalpha`, `cl_crosshaircolor` | `cl_crosshaircolor_a`, `cl_crosshaircolor_r` / `_g` / `_b` |
| `cl_updaterate`, `cl_cmdrate` | none, the server decides |
| `cl_interp`, `cl_interp_ratio` | `cl_net_buffer_ticks` (0–2), which trades ping for fewer missed ticks |
| `net_graph`, `cq_netgraph` | HUD telemetry, `cs2 autoexec --telemetry` |
| `cl_righthand` | `cl_prefer_lefthanded`, or a key bound to `switchhands` |

The same dump describes `r_low_latency` as "NVIDIA Low Latency/AMD Anti-Lag 2 (0 = off, 1 = on, 2 = NV-only, on + boost)". `pro apply low-latency` therefore writes 2 on NVIDIA GPUs and 1 on others.

## Pro configurations

Individual pro configs are self-reported, change weekly and cannot be verified, so cs2opt does not copy them. It offers:

- **Profiles** (`pro list`):
  - Low Input Latency
  - Maximum FPS
  - Stable Frametime
  - Balanced Competitive
  - Custom (validated JSON)

  The profiles only prescribe settings with a measurable latency or performance impact. Visibility settings (resolution, aspect, shadows, contrast) are marked *preference* and are written only on request.
- **Trends** (`pro trends`): aggregate, dated statistics with sources. For example, 1280x960 is used by 65% of 966 tracked pros, 1024x768 and 1920x1080 by 9% each ([ProSettings.net](https://prosettings.net/guides/cs2-options), 21 December 2026).
