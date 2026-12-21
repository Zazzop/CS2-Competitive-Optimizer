# Test results

**This page describes version 1.0.0.** Later changes are tested by the GitHub workflow on Windows for every commit ([ci.yml](../.github/workflows/ci.yml)): unit tests, and real apply and rollback runs on a throwaway machine. They have not been measured on a gaming PC.

Test run: 2026-12-16/18, Go 1.27.5 windows/amd64.
Test machine: Windows 11 Enterprise 26H2 (build 26300), Turkish locale, Intel i7-10750H, NVIDIA Quadro T1000 Max-Q + Intel UHD (hybrid laptop), 16 GB DDR4 single channel, USB Ethernet adapter. CS2 and Steam are **not installed** on this machine, and the tests ran **without administrator rights**.

The machine is **not** the reference gaming PC (Ryzen 7 5700X3D + RTX 3070). No FPS improvement is claimed anywhere in this project. FPS numbers come only from `cs2opt benchmark` runs on the user's own PC.

The results fall into the four groups the specification asks for.

## 1. Automated tests actually executed

```
go vet ./...                      clean
go vet -tags integration ./...    clean
go test ./...                     198 PASS (tests + subtests), 0 FAIL, 0 SKIP
go test -tags integration ./...   216 PASS (adds read-only real-system tests), 1 SKIP (mouse test: needs a human moving the mouse), 0 FAIL
```

| Package | Coverage | What is tested |
|---|---|---|
| core | 19% | UTF-16 console decoding (Turkish text), PowerShell JSON single-object/array unwrapping, encoded-command round trip, fake runner and registry, missing-executable error |
| cli | 43% | Global flag parsing anywhere in argv, `--out` validation, longest-prefix routing, exit codes (0/1/2/3/4), panic containment, **Gate: preview by default, admin required, refusal without confirmation (non-interactive and "n"), Turkish "evet" accepted**, JSON-only stdout, CSV export |
| journal | 79% | **Untrusted (non-admin-owned) state folder quarantined**, real owner check on a user-created dir, Registry apply and rollback (existing value restored, absent value deleted), no-op not recorded, allowlist refusal, **denied hard-rule values (NoAutoUpdate, SmartScreen, mitigations, VBS) refused even under allowed keys**, failure → immediate revert, **interrupted (pending) entry rolled back**, **tampered journal rejected**, byte-exact file backup and restore, created file removed on rollback, **corrupt backup detected by SHA-256**, path-traversal session id, unprivileged open does not create the journal folder |
| vdf | 87% | Valve KeyValues parse/marshal round trip, escapes, comments, BOM, conditionals, case-insensitive lookup, 5 syntax-error classes |
| steam | 82% | Steam root from registry, `libraryfolders.vdf` multi-library, CS2 in a second library, missing `cs2.exe`, Steam missing, SteamID64 → account id, managed-file allowlist (positive and negative) |
| cs2 | 42% | Launch-option tokeniser and classification (harmful/deprecated/redundant/unknown, duplicates), video analysis vs profile, **profile apply: preview writes nothing, apply plus byte-exact rollback**, refusal while CS2 is running, non-admin refusal, `launch set --clean` plus rollback, autoexec merge preserving user lines (idempotent), custom-profile injection rejected, config integrity (corrupt, Deadlock keys, read-only), GSI config, event tracker, HTTP handler (token, loopback-only, bad JSON) |
| bench | 78% | PresentMon CSV parsing (default and `--v2_metrics` columns, BOM/UTF-16 sniffing), R-8 quantile against hand-computed values, Avg/P1/P0.1/1% low avg, spikes, CPU/GPU-bound split, frame-cap detection, session compare with noise threshold, NaN-safe JSON |
| gpu | 63% | nvidia-smi query parsing and field probing (old and new names), throttle-reason decoding, driver lookup parsing, efficiency-profile maths from telemetry, laptop refusal, nvclock journal revert (`-rgc`, previous `-pl`), shader-cache root confinement |
| power | 72% | Plan listing by GUID (Turkish-locale fixture), Modern Standby gating, plan switch plus rollback (previous plan reactivated, duplicate deleted) |
| hw | 58% | CIM JSON parsing, DDR4/DDR5 type codes, channel heuristic, X3D detection incl. dual-CCD parts, Turkish `ToUpper` bug regression ("pci" → "PCİ") |
| display | 47% | Mode enumeration, max-refresh selection, DPI, ZOWIE/BenQ detection |
| netx | 50% | SDR config parsing (54 POPs / 220 relays fixture), RTT stats, two jitter definitions, loss, Waveform grade thresholds, **blocker safety (Steam CM IP refusal, ≥ 2 POPs kept, `CS2OPT-Block-` prefix, single public IPv4 only)**, DNS backup/restore via rollback (static and DHCP), NIC property revert, sparkline rendering, plan no-op |
| win | 63% | Tweak catalog validation (unique ids, allowlisted keys, Defender/VBS/WU paths rejected, class E only in advanced), drift test against `docs/research/tweaks.json`, COMPUTED tweaks (Flags bit cleared only from default/absent, DirectX settings token merge), DISM progress `"20,0%"`, CBS `[SR]` summary, cleanup never escapes its root (junction test), protected Appx/device lists |
| system | 50% | StartupApproved byte encoding, curated service/task lists, never-touch enforcement (FACEIT, Vanguard, EAC, BattlEye, WU, Defender, audio, Bluetooth, PPPoE deps), priority/affinity journal revert |
| app | 39% | **Whole command table:** no duplicate paths, every menu item reachable, every `optimize` step resolves to a mutating command, **every command answers `--help` without running anything**, **every mutating command, both bare and with its real state-changing flags (31 argv cases such as `gpu hags --enable`, `gpu shadercache --clear`, `windows cleanup --categories temp`, `system processes --priority cs2.exe --level high`, `network dns set`, `network blocker block`, `optimize`, `rollback --all`), run elevated without `--apply` with TEMP/LOCALAPPDATA sandboxed: no registry write, no journal session, no file deleted, and none of the write commands (powercfg -setactive, firewall, DNS, Appx, pnputil, restore point, NIC, scheduled task, service, nvidia-smi -pl/-lgc, sfc, dism, netsh, ipconfig)**. A code review confirmed that every direct syscall and file delete (SetPriorityClass, affinity, SystemParametersInfo, shader-cache and cleanup deletes) is only reachable after `c.Gate` returns a session. Note: with empty fakes some commands stop before planning, so plan-building is additionally covered by each module's fixture tests. Interactive menu flow (navigate, run, back, invalid input, exit) and non-interactive fallback |

### Real-system read-only checks (integration tag and manual runs)

These ran on the test machine without changing anything. Each item lists the check and what it observed.

- **Hardware:** CIM, DXGI adapters, Modern Standby (S0) and the PDH counters all ran. Full hardware detection took ≈ 1.8 s.
- **nvidia-smi:** telemetry and the field probe both worked.
- **NVIDIA driver lookup:** the live lookup ran. T1000 → psid 74 / pfid 909 returned 621.47, which is current.
- **Displays:** modes, DPI, WmiMonitorID names and a DDC/CI read all worked. The Dell monitor answered the DDC/CI read.
- **Power plans:** plans were listed and the S0 restriction was reported.
- **Network:** ICMP to the gateway, 1.1.1.1 and Valve SDR relays (fra 40 ms, ams 48 ms, 0% loss). Also ran: TTL-limited traceroute probe, GetBestRoute2, the WLAN API, a live GetSDRConfig fetch, both Steam CM lists, a raw DNS query, the WARP trace and a 1 MB Cloudflare download.
- **Windows:** services (0.2 s), scheduled tasks through COM (200 tasks in 1.2 s), startup entries with their Authenticode signer, and USB topology including a mouse behind a hub. Also: the security posture readout (TPM / Secure Boot / VBS / HVCI / IOMMU) and the placebo-tweak detection. That detection found `SystemResponsiveness=0` and `NetworkThrottlingIndex=FFFFFFFF` set by an earlier tool.
- **Whole-system commands:** `scan --quick` produced 17 findings across 8 modules. `hardware analyze`, `display analyze`, `gpu analyze`, `power show`, `network ping`, `windows analyze` and `system usb` all produced output.

### Bugs found by testing and fixed

1. Turkish locale turned `"pci".ToUpper()` into `PCİ`, so GPU matching failed. Fixed with `ToUpperInvariant`.
2. PowerShell 5.1 started from PowerShell 7 failed to load the Appx, ScheduledTasks and Security modules. Fixed by resetting `PSModulePath` in `core.PowerShell`.
3. PowerShell 5.1 serialises arrays in calculated properties as `{"value":[...]}`. Scripts now return joined strings.
4. Reading DeviceDesc of a sleeping Optimus dGPU woke it, adding 8–10 s per call. Display-class names are now skipped: enumeration went from 16 s to 0.5 s.
5. `Win32_VideoController` took 15 s. GPUs are now read through DXGI in ≈ 20 ms.
6. The Go flag package stopped parsing at the first positional argument, so `pro apply x --res …` lost its flags. The CLI now parses flags interleaved with arguments.
7. The launch-option JSON had duplicate `name` keys from embedded structs, which silently dropped fields. Fixed by flattening the struct.
8. The tweak catalog used "D" for privacy/UI tweaks, but the project's A–E definition uses D for "regression". The catalog was remapped to C/E.
9. `help benchmark` did not list subcommands. Fixed.
10. `pro apply` used the monitor's highest refresh rate in *any* mode, so it could write a rate the monitor cannot run at CS2's resolution (the test laptop offers 75 Hz only at other resolutions). Now it uses the highest rate *at the resolution CS2 will use* and leaves the value unchanged if that mode does not exist.
11. Journal folder hardening: a standard user could pre-create `%ProgramData%\CS2Optimizer` and keep ownership. The elevated open now checks the owner with the Win32 API, quarantines an untrusted folder, and sets owner plus ACL on the whole state root.
12. When elevated as a different admin account, only HKCU was redirected. Plans acting on the profile itself (debloat, %TEMP% cleanup, Startup folder) are now refused with an explanation.
13. `go.mod` required Go 1.27.5 while the docs said 1.22+. It now requires 1.26, the minimum of `golang.org/x/sys`.

## 2. Tests using simulated data

All of these use fakes or fixtures and are labelled as such.

| Area | Simulated input |
|---|---|
| Every apply/rollback path (registry, files, firewall, DNS, NIC, services, tasks, power plan, nvidia clocks, Appx, devices, priority) | Fake runner and fake registry. **No change was ever applied to the test machine.** |
| Benchmark statistics | Synthetic frame-time series, plus `testdata/SYNTHETIC-presentmon-*.csv` (file names say SYNTHETIC) |
| GeForce behaviour (RTX 3070 undervolt profiles, `-lgc`/`-pl` messages) | Fake nvidia-smi output: the test box has a Quadro |
| CS2 install, `cs2_video.txt`, `localconfig.vdf`, autoexec | Temp-dir Steam trees built by the tests |
| Turkish `powercfg` output | Synthetic fixture: this OS's display language is English with a Turkish locale |
| Windows Update pending-update search | Fixture (the COM search is slow and requires network) |

## 3. Tests that need real hardware

These have not been run and need the reference or another real gaming PC.

- [ ] PresentMon capture (needs admin): `cs2opt tools fetch presentmon`, then `benchmark run` while CS2 is running. Check that the CSV columns match and that `benchmark stop` (`--terminate_existing_session`) flushes the CSV.
- [ ] GeForce RTX efficiency profile: `gpu undervolt --recommend`, then `--profile balanced --apply`, then `--test --duration 600`, then `rollback --last --apply`. Confirm the clocks reset.
- [ ] AMD Ryzen X3D detection on a real 5700X3D, and on a dual-CCD 7950X3D (Game Bar / Game Mode advice).
- [ ] XMP/EXPO heuristic on DDR4 and DDR5 desktop boards. The CPU max-memory table is unverified per SKU.
- [ ] `power set --plan high` on a desktop without Modern Standby, then rollback.
- [ ] `system mousetest` with a 1000/4000/8000 Hz mouse. Must run with the test window in the foreground.
- [ ] `network nic tune` on Intel and Realtek desktop NICs, then rollback; plus Wi-Fi analysis on a Wi-Fi-only PC.
- [ ] `windows restorepoint create`, `windows repair --sfc`, `windows debloat` and `windows devices --remove`, each in an elevated session on a disposable VM first.
- [ ] Running elevated as a different admin account: confirm HKCU is redirected to the desktop user.

## 4. Tests that need an actual CS2 match

- [ ] `cs2 gsi install`, then `cs2 gsi monitor` during a match. Check map, round, bomb and player events.
- [ ] `pro apply low-latency`, then check in-game: settings stick (Steam Cloud), PresentMode is `Hardware: Legacy/Independent Flip`.
- [ ] Before/after matrix from [BENCHMARK_METHODOLOGY.md](BENCHMARK_METHODOLOGY.md) §5: baseline, Windows, GPU, network, combined. 3 runs each, compare medians.
- [ ] `network blocker block --pop <far POPs> --apply`, then queue Premier. Check matchmaking still works and `net_print_sdr_ping_times` shows the expected route; then `network blocker unblock --all --apply`.
- [ ] `network warp --compare --pop <pop>`, checked against the in-game ping in `net_print_sdr_ping_times`.
- [ ] Input-latency measurement: needs NVIDIA LDAT or a high-speed camera. PresentMon click-to-photon covers the software part only.

## How to reproduce

```powershell
.\build.ps1                 # vet + unit tests + build
.\build.ps1 -Integration    # + read-only integration tests on this PC
go test -cover ./...
```
