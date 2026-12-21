# CS2 Competitive Optimizer: Windows systems and security research

Author: Subagent 3 (Windows Systems & Security). Date: 2026-12-16. Target: Windows 10 22H2 and Windows 11 23H2/24H2/25H2, x64.
Companion file: `tweaks.json` (32 registry tweaks, validated: unique ids, enums, HKCU/HKLM only, DWORD/SZ only, https sources).

**Corrections, 2026-12-21.** The text below is the original report. These points have changed since:

- `tweaks.json` now offers 29 tweaks (A 3, B 8, C 18). `power-throttling-off`, `mmcss-system-responsiveness-10` and `global-timer-resolution-requests` are marked `retired`: not offered, still restorable. Game DVR is B, windowed-game optimization C.
- §2: the two Compatibility Appraiser tasks are no longer switched off. Windows Update uses their result to offer the next Windows version.
- §5: the exact 125 Hz limit for background raw input comes from user reports; Microsoft gives no number.
- §15: FACEIT's own FAQ (updated 1 October 2026) says: Windows 10 needs 22H2 with Extended Security Updates from 14 October 2026, and Windows 11 is required from October 2027. It does not list Memory Integrity (HVCI) as a requirement. Keep it on anyway: it protects Windows.
- Windows switches to new Secure Boot certificates in 2026. cs2opt reads the state ([Microsoft](https://support.microsoft.com/en-us/servicing/os/secure-boot/2025/09/registry-key-updates-for-secure-boot-windows-devices-with-it-managed-updates)) and never changes it.

**Legend.** **MS** = Microsoft Learn/Support (primary). **COMM** = reputable community or third-party source. **LOCAL** = verified on the research machine (Win11 Enterprise 26300, tr-TR regional format, en-GB UI). **UNVERIFIED** = could not confirm from a primary source.

## 0. Tweak classes used in `tweaks.json`

| Class | Meaning | Default profile |
|---|---|---|
| A | Documented mechanism that removes a real interruption or overhead affecting CS2 | safe |
| B | Real but situational: depends on hardware or config, or only matters outside the game (desktop, background RAM) | safe/moderate |
| C | Placebo, unproven, or possibly harmful on some hardware. Shipped only so the tool can explain it honestly | advanced |
| D | No performance effect: privacy, telemetry, UI, quality of life. Labelled as such in the UI | safe/moderate/advanced |
| E | Rejected: breaks a hard rule or carries real risk. Listed only in §16; never present in JSON | n/a |

Summary of `tweaks.json`: A=4 (Game Mode, Game DVR off, Sticky/Filter Keys hotkeys), B=9, C=4 (transparency, PowerThrottling, SystemResponsiveness, GlobalTimerResolutionRequests), D=15.

**Surprising facts that drive the catalog:**
- **SystemResponsiveness.** MS documents: *"values below 10 and above 100 are clamped to 20"*. The popular value `0` therefore equals the default. The lowest value that does anything is 10. MS: https://learn.microsoft.com/en-us/windows/win32/procthread/multimedia-class-scheduler-service
- **MMCSS `GPU Priority`.** MS documents *"This priority is not yet used."* `SFIO Priority` is *"not used."* Both are excluded from the catalog.
- **AllowTelemetry=0** is honored only on Enterprise/Education/Server. On Home/Pro it *"is equivalent to setting the value of 1"*. The catalog uses 1. MS: https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-system
- **Recall.** `AllowRecallEnablement=0` removes the Recall component and deletes snapshots, so it is **not reversible** by restoring the value. The catalog uses `DisableAIDataAnalysis=1` instead. MS: https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-windowsai
- **Copilot.** `TurnOffWindowsCopilot` is deprecated and does not cover the new Copilot app. `RemoveMicrosoftCopilotApp` applies to Enterprise/Education only and uninstalls the app, so it is not used.
- **CloudContent policies.** `DisableWindowsConsumerFeatures` and `DisableSoftLanding` are Enterprise/Education only, per the Experience CSP edition table. The catalog uses the per-user ContentDeliveryManager values instead (medium confidence).
- **Four tweaks are COMPUTED, not literal writes.** Their `description` starts with `COMPUTED:`, and the engine must detect that prefix:
  - `sticky-keys-hotkey-off`, `filter-keys-hotkey-off` and `toggle-keys-hotkey-off` clear bit 0x4 of the current `Flags`. Apply only if the current value is absent or equals the Windows default (510/126/62); otherwise skip and report. A literal write would turn off Sticky Keys for a user who has it enabled (bit 0x1).
  - `windowed-game-optimizations-on`: `DirectXUserGlobalSettings` is one shared REG_SZ string. Merge the `SwapEffectUpgradeEnable=1;` token and keep `VRROptimizeEnable`/`AutoHDREnable` etc.
- **Confidence.** 9 entries are `low`, because their value names are community-documented and not on Microsoft Learn: CEIP, AIT, ContentDeliveryManager, ToastEnabled, DisableSearchBoxSuggestions, UseNexusForGameBarEnabled, PowerThrottlingOff, GlobalTimerResolutionRequests, TurnOffWindowsCopilot. Game DVR, Game Mode and transparency are `medium` for the same reason.
- **Advertising ID** uses the documented policy `HKLM\SOFTWARE\Policies\Microsoft\Windows\AdvertisingInfo DisabledByGroupPolicy=1`.
- **Mouse acceleration values** (`MouseSpeed`, `MouseThreshold1`, `MouseThreshold2`) and **accessibility `Flags`** are REG_SZ, not DWORD. Apply them live with `SystemParametersInfoW` (`SPI_SETMOUSE`, `SPI_SETSTICKYKEYS`, `SPI_SETFILTERKEYS`, `SPI_SETTOGGLEKEYS`, flags `SPIF_UPDATEINIFILE|SPIF_SENDCHANGE`). Otherwise the change only takes effect at next sign-in. MS: https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-systemparametersinfow

---

## 1. Startup apps

### 1.1 Locations

| # | Location | Hive/path | Approval value (Task Manager on/off) | Show/modify |
|---|---|---|---|---|
| 1 | User Run | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` | `HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run` | yes |
| 2 | Machine Run (64-bit) | `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Run` | `HKLM\...\Explorer\StartupApproved\Run` | yes (admin) |
| 3 | Machine Run (32-bit) | `HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Run` | `HKLM\...\Explorer\StartupApproved\Run32` | yes (admin) |
| 4 | RunOnce (HKCU, HKLM, WOW6432Node) | `...\CurrentVersion\RunOnce` | none: the entry runs once and is then deleted, often by an installer finishing a reboot | **read-only**; never disable |
| 5 | User Startup folder | `FOLDERID_Startup` = `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup` (`shell:startup`) | `HKCU\...\StartupApproved\StartupFolder`, value name = file name, e.g. `Discord.lnk` | yes |
| 6 | Common Startup folder | `FOLDERID_CommonStartup` = `%ProgramData%\Microsoft\Windows\Start Menu\Programs\StartUp` (`shell:common startup`) | `HKLM\...\StartupApproved\StartupFolder` | yes (admin) |
| 7 | Packaged-app startup tasks (`windows.startupTask` in AppxManifest: new Teams, Spotify Store, WhatsApp) | State: `HKCU\Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\SystemAppData\<PFN>\<TaskId>`, DWORD `State` (0 Disabled, 1 DisabledByUser, 2 Enabled, 3 DisabledByPolicy, 4 EnabledByPolicy). Path is COMM/UNVERIFIED; the enum is WinRT `StartupTaskState` | write 1 to disable, restore the old DWORD | moderate |
| 8 | Policy Run | `HK{CU,LM}\Software\Microsoft\Windows\CurrentVersion\Policies\Explorer\Run` | not shown by Task Manager | read-only report |
| 9 | Scheduled tasks with logon triggers (GoogleUpdater, EdgeUpdate, OEM tools) | Task Scheduler | see §2 | via the task module |
| 10 | Services (Auto) | SCM | see §3 | via the service module |
| — | Winlogon `Shell`/`Userinit`, AppInit_DLLs, IFEO Debugger | — | — | **never touch** (these are hijack vectors; anti-cheat and AV inspect them) |

### 1.2 StartupApproved binary format (COMM: forensic research; no MS specification exists)

- **Layout.** REG_BINARY, 12 bytes. Bytes 0–3 are a little-endian DWORD of flags. Bytes 4–11 are a FILETIME (UTC) recording when the entry was disabled.
- **Enabled.** `02 00 00 00` followed by 8 zero bytes; `06 00 00 00` is also seen. **Disabled:** `03 00 00 00` followed by the FILETIME.
- **Parser rule.** Treat the entry as disabled when `(flags & 0x1) == 1`; treat even values as enabled. **A missing value means enabled.**
- **LOCAL observation.** Disabled entries can have an **all-zero FILETIME**. Here, `MicrosoftEdgeAutoLaunch_*`, `Docker Desktop` and `Gemini` were `03 00…00`, written by the installers themselves. The parser must not require a non-zero timestamp.
- **To disable:** set the value (same name as the Run value, or the file name for folder entries) to `03 00 00 00` + the FILETIME of now. Do not touch the Run value itself. The change is reversible, it is what Task Manager does, and it takes effect at next sign-in. Optionally offer to close the running process.
- **To restore:** write back the original raw bytes, or delete the value if it did not exist before.
- Sources: COMM https://windowsir.blogspot.com/2022/07/startupapprovedrun-pt-ii.html and https://www.hexacorn.com/blog/?p=5992

### 1.3 Resolving the target and its publisher

1. **Parse the command line.** Use `CommandLineToArgvW`, then `ExpandEnvironmentStringsW`. Handle unquoted paths that contain spaces by probing for the longest existing prefix. For `rundll32.exe x.dll,Entry`, `cmd /c`, `powershell -File` and `wscript`, resolve the real payload.
2. **Signature check.** Call `WinVerifyTrust` with `WINTRUST_ACTION_GENERIC_VERIFY_V2`, `WTD_REVOKE_NONE` and `WTD_CACHE_ONLY_URL_RETRIEVAL` (offline, fast). MS: https://learn.microsoft.com/en-us/windows/win32/api/wintrust/nf-wintrust-winverifytrust
   - Many Windows binaries are **catalog-signed**. For those, call `CryptCATAdminCalcHashFromFileHandle2`, then `CryptCATAdminEnumCatalogFromHash`, then verify against the catalog.
   - To get the signer name, use `CryptQueryObject` and then `CertGetNameStringW(CERT_NAME_SIMPLE_DISPLAY_TYPE)`.
   - Simpler fallback: `Get-AuthenticodeSignature -FilePath X | Select Status, @{n='Signer';e={$_.SignerCertificate.Subject}}`. This handles catalogs too.
3. **Version info.** Call `GetFileVersionInfoSizeW`/`GetFileVersionInfoW`, read `\VarFileInfo\Translation`, then `\StringFileInfo\<lang><cp>\CompanyName` and `FileDescription`. This is **unauthenticated**, so show it only alongside the signature status.
4. **UI labels.** "Microsoft-signed", "Signed by X", "Unsigned", "File missing". A missing file means a broken entry; offer to disable it, never to delete.

---

## 2. Scheduled tasks

### 2.1 Enumeration

- **Do not parse `schtasks /query /fo csv /v`.** Its column headers and values (status, logon mode, "N/A") are **localized according to the Windows display language**.
  - LOCAL: with a tr-TR regional format and en-GB display language, the headers were English (`"HostName","TaskName","Next Run Time","Status",...`). A Turkish-UI install produces Turkish headers.
  - The `/v` CSV output also repeats the header row for each folder.
- **Preferred: COM `Schedule.Service` from Go** (`github.com/go-ole/go-ole` + `oleutil`):
  `CreateObject("Schedule.Service")` → `Connect()` → `GetFolder("\\")` → recurse with `GetFolders(0)`, and read tasks with `GetTasks(1 /*TASK_ENUM_HIDDEN*/)`.
  - Properties on `IRegisteredTask`: `Path`, `Name`, `Enabled` (read/write), `State` (0 Unknown, 1 Disabled, 2 Queued, 3 Ready, 4 Running), `LastRunTime`, `NextRunTime`, `LastTaskResult`, `Definition.RegistrationInfo.Author/Description`, `Definition.Actions`.
  - MS: https://learn.microsoft.com/en-us/windows/win32/taskschd/task-scheduler-start-page
- **Fallback via PowerShell:**
  `Get-ScheduledTask | Select-Object TaskPath,TaskName,@{n='State';e={[string]$_.State}},Author,Description | ConvertTo-Json -Depth 3 -Compress`
  `State` serializes as an integer unless cast to `[string]`. MS: https://learn.microsoft.com/en-us/powershell/module/scheduledtasks/get-scheduledtask

### 2.2 Disable and restore

| Method | Disable | Restore |
|---|---|---|
| COM (preferred) | `PutProperty(task,"Enabled",false)` | `Enabled=true` |
| PowerShell | `Disable-ScheduledTask -TaskPath '\Microsoft\Windows\Customer Experience Improvement Program\' -TaskName 'Consolidator'` (TaskPath must end with `\`) | `Enable-ScheduledTask` (same arguments) |
| schtasks (rely on the exit code only) | `schtasks /change /tn "\Microsoft\Windows\...\Consolidator" /disable` | `/enable` |

- System tasks need admin.
- Some tasks are ACL-protected even from admins (UpdateOrchestrator, WaaSMedic) and return `0x80070005`. Treat that as **must-not-touch**, not as an error to work around.
- Feature updates can re-enable tasks. Re-scan after updates and report the drift.
- MS: https://learn.microsoft.com/en-us/powershell/module/scheduledtasks/disable-scheduledtask

### 2.3 Curated lists (paths under `\Microsoft\Windows\`)

**Safe to disable** (privacy or telemetry; honest effect is background noise only, **no FPS**):

| Task | Note |
|---|---|
| `Customer Experience Improvement Program\Consolidator`, `\UsbCeip` | CEIP/SQM |
| `Application Experience\Microsoft Compatibility Appraiser`, `\Microsoft Compatibility Appraiser Exp`, `\ProgramDataUpdater`, `\PcaPatchDbTask`, `\MareBackup` | Telemetry and compatibility inventory. The Appraiser can burn CPU for minutes. Some names exist only on certain builds: skip names that are absent |
| `Application Experience\StartupAppTask` | **Moderate.** Task Manager's "Startup impact" then shows "Not measured" |
| `DiskDiagnostic\Microsoft-Windows-DiskDiagnosticDataCollector` | Telemetry. Keep `DiskDiagnosticResolver` |
| `Feedback\Siuf\DmClient`, `\DmClientOnScenarioDownload` | Feedback |
| `Maps\MapsToastTask`, `\MapsUpdateTask` | Maps |
| `Autochk\Proxy` | SQM data upload |
| `Power Efficiency Diagnostics\AnalyzeSystem` | Diagnostic |
| `RetailDemo\CleanupOfflineContent` | Retail demo |
| `Device Information\Device`, `\Device User` | **Moderate**, telemetry inventory |
| `Windows Error Reporting\QueueReporting` | **Advanced** (loses crash reporting) |

**Must not touch:**

| Task path | Reason |
|---|---|
| `UpdateOrchestrator\*`, `WindowsUpdate\*`, `WaaSMedic\*`, `InstallService\*` | Windows Update and Store installs (FACEIT needs a current OS) |
| `Windows Defender\*`, `ExploitGuard\*` | Security (hard rule) |
| `TPM\*`, `BitLocker\*` | Hard rule |
| `Time Synchronization\*` | Time sync. Clock skew breaks TLS and matchmaking |
| `SoftwareProtectionPlatform\SvcRestartTask*` | Licensing and activation |
| `Defrag\ScheduledDefrag` | **Also performs SSD ReTrim**; disabling it degrades SSD write performance over time |
| `Clip\License Validation`, `Subscription\*` | Store app licenses |
| `WindowsColorSystem\Calibration Loader` | Monitor ICC profiles (matters for gamers) |
| `Registry\RegIdleBackup`, `Chkdsk\*`, `Data Integrity Scan\*`, `Servicing\StartComponentCleanup`, `Plug and Play\*`, `TaskScheduler\*`, `AppxDeploymentClient\*` | Integrity and servicing |
| `XblGameSave\XblGameSaveTask` | Xbox/Game Pass cloud saves |
| Any non-Microsoft task under `\` | Shown with signer; user decides. Default: do not touch anti-cheat, GPU-vendor or OEM-driver tasks |

---

## 3. Services

### 3.1 Go API (`golang.org/x/sys/windows/svc/mgr`, MS/pkg: https://pkg.go.dev/golang.org/x/sys/windows/svc/mgr)

```go
m, _ := mgr.Connect()                 // needs admin for writes; reads work unelevated for most services
names, _ := m.ListServices()
s, _ := m.OpenService(name)           // ERROR_ACCESS_DENIED on protected services -> mark untouchable
cfg, _ := s.Config()                  // StartType: 0 boot,1 system,2 mgr.StartAutomatic,3 mgr.StartManual,4 mgr.StartDisabled
                                      // cfg.DelayedAutoStart, cfg.Dependencies, cfg.ServiceType, cfg.BinaryPathName
deps, _ := s.ListDependentServices(svc.AnyActivity) // reverse dependencies (EnumDependentServicesW)
cfg.StartType = mgr.StartManual; cfg.DelayedAutoStart = false
_ = s.UpdateConfig(cfg)               // ChangeServiceConfigW + ChangeServiceConfig2W (delayed auto-start etc.)
```

- **Start-type display strings.**
  - "Automatic (Delayed Start)" = `StartAutomatic` + `DelayedAutoStart=true` (registry `DelayedAutostart=1`). MS: https://learn.microsoft.com/en-us/windows/win32/api/winsvc/ns-winsvc-service_delayed_auto_start_info
  - "(Trigger Start)" means trigger info is present. It is not exposed by `mgr`. Detect it with `QueryServiceConfig2W(SERVICE_CONFIG_TRIGGER_INFO=8)` or the existence of `HKLM\SYSTEM\CurrentControlSet\Services\<svc>\TriggerInfo`.
  - Changing the start type keeps triggers intact, but **Disabled blocks trigger starts**.
- **Backup per service:** `StartType`, `DelayedAutoStart`, whether it was running, and (for templates) the registry `Start` and `UserServiceFlags`.
- **Restore** the configuration, and start the service only if it was running before.
- **Before disabling** any service, check its reverse dependencies.
  - LOCAL: `RasMan` depends on `SstpSvc`, `WANARP` and `DnsCache`. **PPPoE dial-up breaks if `SstpSvc` is disabled.**

### 3.2 Per-user services

- **Templates.** `ServiceType` 0x50 (`SERVICE_USER_OWN_PROCESS`) or 0x60 (`USER_SHARE_PROCESS`). LOCAL examples: `AarSvc`, `BcastDVRUserService`, `BluetoothUserService`, `CaptureService`, `cbdhsvc`, `CDPUserSvc`.
- **Instances** are `<name>_<LUID hex>` (LOCAL: `CDPUserSvc_1ad548`) with type |0x80. They are recreated from the template at each logon.
- **Change the template, never the instance.** Write registry `HKLM\SYSTEM\CurrentControlSet\Services\<template>\Start` (4 = disabled), and optionally `UserServiceFlags=0` to prevent instance creation. Reboot or sign-out is required.
- MS: https://learn.microsoft.com/en-us/windows/application-management/per-user-services-in-windows
- **Recommendation:** do not disable any per-user service in this tool. `BluetoothUserService` (headsets), `cbdhsvc` (clipboard), `CaptureService` (screenshots/OBS WGC) and `BcastDVRUserService` (Game Bar capture) are user-visible and give no FPS.

### 3.3 Curated service list (honest)

Most candidate services are already Manual or Trigger-start and idle. The expected FPS gain from service tweaks is ~0. Their value is privacy and less background noise.
MS guidance on what is safe to disable: https://learn.microsoft.com/en-us/windows-server/security/windows-services/security-guidelines-for-disabling-system-services-in-windows-server

| Service | Default (typical) | Proposed | Class/profile | Notes |
|---|---|---|---|---|
| `DiagTrack` (Connected User Experiences and Telemetry) | Auto | Disabled | D / moderate | Privacy only. Breaks Insider and optional diagnostics |
| `dmwappushservice` | Manual (delayed, trigger) | Disabled | D / moderate | **Skip if the PC is MDM/Intune-enrolled** (work PCs) |
| `MapsBroker` | Auto (delayed) | Disabled | D / safe | LOCAL: already Disabled on Enterprise |
| `RetailDemo` | Manual | Disabled | D / safe | |
| `Fax` | Manual | Disabled | D / opt-in (printing/fax group) | |
| `Spooler` | Auto | Disabled | D / opt-in only when the user confirms no printers | Security plus (PrintNightmare class); breaks printing and PDF printers |
| `TrkWks` | Auto | Manual | D / advanced | Tiny |
| `SysMain` | Auto | **leave** (advanced: Manual) | C | Benefit debated. On HDD it helps app launch; on SSD the effect is negligible either way |
| `WSearch` | Auto (delayed) | **leave** (advanced: Manual) | C | Breaks file search in Start and Outlook. The indexer already backs off during user activity |
| `WerSvc` | Manual | leave | — | Demand-start only |
| `XblAuthManager`, `XblGameSave`, `XboxNetApiSvc` | Manual (trigger) | **leave** | E if disabled | Idle unless used; required for Game Pass/Xbox titles |

**Never touch** (enforce with a hard-coded denylist; also deny anything that returns ACCESS_DENIED):

| Group | Services |
|---|---|
| Security (hard rule) | `WinDefend`, `WdNisSvc`, `Sense`, `SecurityHealthService`, `wscsvc`, `SgrmBroker`, `webthreatdefsvc`, `MpsSvc`, `BFE`, `KeyIso`, `VaultSvc`, `EFS`, `CryptSvc`, `Appinfo` (UAC elevation!) |
| VBS / virtualization | `HvHost`, `vmcompute`, `vmms` and Hyper-V services. FACEIT requires VBS on many accounts (§15) |
| Windows Update / Store | `wuauserv`, `UsoSvc`, `BITS`, `WaaSMedicSvc`, `TrustedInstaller`, `msiserver`, `InstallService`, `AppXSvc`, `ClipSVC`, `StateRepository`, `TokenBroker`, `wlidsvc`, `DoSvc` |
| Networking | `Dhcp`, `Dnscache`, `NlaSvc`, `nsi`, `netprofm`, `Netman`, `Wcmsvc`, `WlanSvc`, `dot3svc`, `iphlpsvc`, `WinHttpAutoProxySvc`, `LanmanWorkstation`, `LanmanServer`, `lmhosts`, `PolicyAgent`, `SharedAccess`; **PPPoE/VPN:** `RasMan`, `RasAuto`, `SstpSvc`, `TapiSrv` |
| Core OS | `RpcSs`, `RpcEptMapper`, `DcomLaunch`, `BrokerInfrastructure`, `CoreMessagingRegistrar`, `Power`, `PlugPlay`, `LSM`, `SamSs`, `gpsvc`, `UserManager`, `ProfSvc`, `EventLog`, `EventSystem`, `SENS`, `SystemEventsBroker`, `TimeBrokerSvc`, `Schedule`, `Winmgmt`, `Themes`, `FontCache`, `W32Time`, `DispBrokerDesktopSvc`, `DisplayEnhancementService`, `TextInputManagementService` (typing breaks), `hidserv` (media keys), `DeviceInstall`, `DsmSvc` |
| Audio / Bluetooth | `Audiosrv`, `AudioEndpointBuilder`, `bthserv`, `BTAGService` (headset microphone), `BthAvctpSvc`, `DeviceAssociationService` |
| Gaming / anti-cheat | `XboxGipSvc`, `GamingServices`, `GamingServicesNet`, `GameInputSvc`, `BcastDVRUserService`, FACEIT AC services, `vgc`/`vgk` (Vanguard), `EasyAntiCheat*`, `BEService`, `Steam Client Service` |
| Vendor | GPU (`NVDisplay.ContainerLocalSystem`, AMD External Events Utility, AMD Crash Defender, Intel graphics), audio (Realtek/Dolby/Waves), chipset (AMD 3D V-Cache Optimizer, Intel MEI/DPTF) |

Pattern guard: match `ImagePath`/`DisplayName` case-insensitively against `faceit|vanguard|vgc|vgk|easyanticheat|battleye|beservice|eaanticheat|steam|nvidia|amd|radeon|intel|realtek`. If any matches, the service is untouchable.

**FACEIT AC requirements** (details in §15):
- Kernel-mode anti-cheat whose driver and service must be able to load.
- TPM 2.0 and Secure Boot are required.
- VBS/IOMMU are rolling out as requirements.
- The OS must be current.
The optimizer therefore must never touch security, virtualization, Windows Update or TPM-related services or tasks.

---

## 4. Process manager in Go

### 4.1 APIs

| Metric | API | Notes |
|---|---|---|
| List | `CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS)` + `Process32FirstW/NextW` (in `x/sys/windows`) | PID, parent PID, exe name, thread count. MS: https://learn.microsoft.com/en-us/windows/win32/api/tlhelp32/nf-tlhelp32-createtoolhelp32snapshot |
| Handle | `OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION)` | Works for most processes, including elevated ones. Protected (PPL) processes may refuse: skip them gracefully |
| Path | `QueryFullProcessImageNameW` | Then the signature check from §1.3 |
| CPU % | `GetProcessTimes` twice, Δt ≈ 1 s: `cpu% = (Δkernel+Δuser) / (Δwall × logicalCPUs) × 100` (all values in 100-ns units). System total from `GetSystemTimes` | MS: https://learn.microsoft.com/en-us/windows/win32/api/processthreadsapi/nf-processthreadsapi-getprocesstimes |
| Memory | `GetProcessMemoryInfo` with `PROCESS_MEMORY_COUNTERS_EX`: `WorkingSetSize`, `PrivateUsage` | |
| I/O | `GetProcessIoCounters`, Δ per second | **Includes network and device I/O**, not only disk. Label it "I/O", not "Disk". MS: https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-getprocessiocounters |
| Priority | `GetPriorityClass` / `SetPriorityClass` (needs `PROCESS_SET_INFORMATION`) | IDLE 0x40, BELOW_NORMAL 0x4000, NORMAL 0x20, ABOVE_NORMAL 0x8000, HIGH 0x80. **Never REALTIME (0x100)** |
| Affinity | `GetProcessAffinityMask` / `SetProcessAffinityMask` | Breaks with more than 64 logical CPUs (processor groups). **Recommend no affinity changes** (class C, often harmful). On dual-CCD X3D parts the AMD driver handles placement (§12) |

**Anti-cheat rule for `cs2.exe`.**
- Request at most `PROCESS_QUERY_LIMITED_INFORMATION | PROCESS_SET_INFORMATION`.
- **Never** request `PROCESS_VM_READ/WRITE`, `PROCESS_ALL_ACCESS` or `CreateRemoteThread`.
- Do not enumerate modules (`EnumProcessModules` requires `VM_READ`).
- Do not hook, inject or overlay.
- FACEIT/VAC monitor handles opened to the game. Kernel anti-cheats may strip rights, so `SetPriorityClass` on a protected game can fail. Treat that as expected (UNVERIFIED for FACEIT specifically).

### 4.2 Per-process GPU usage (PDH)

- **Counter:** `\GPU Engine(*)\Utilization Percentage`. Optional: `\GPU Process Memory(*)\Dedicated Usage`.
- **LOCAL instance format:** `pid_1240_luid_0x00000000_0x0001A800_phys_0_eng_0_engtype_3D`. Other engine types: `Copy`, `VideoDecode`, `VideoEncode`, `VideoProcessing`, `Compute_*`, `GDI Render`.
- **Aggregation, mimicking Task Manager:** sum per (pid, engtype), then take the maximum over engtypes per pid. Use `\d+` after `pid_`.
- **Localization.**
  - `PdhAddEnglishCounterW` accepts English paths on any UI language.
  - With **wildcards**, MS documents a 5-step procedure: add with `PdhAddEnglishCounter` → `PdhGetCounterInfo` (gives the localized `szFullPath`) → `PdhExpandWildCardPathW` → `PdhAddCounter` for each expanded path.
  - In practice, `PdhAddEnglishCounter` with a wildcard plus `PdhGetFormattedCounterArrayW` also works (used by Telegraf; COMM).
  - Instances appear and disappear as processes start, so re-expand or re-query every ~5 s. The counter is a rate: collect twice, ≥1 s apart, and discard the first sample.
  - MS: https://learn.microsoft.com/en-us/windows/win32/api/pdh/nf-pdh-pdhaddenglishcounterw and https://learn.microsoft.com/en-us/windows/win32/api/pdh/nf-pdh-pdhexpandwildcardpathw

### 4.3 Per-process network: limitations

- **`GetExtendedTcpTable` / `GetExtendedUdpTable`** with `*_OWNER_PID` give endpoints per PID, but no byte counts. MS: https://learn.microsoft.com/en-us/windows/win32/api/iphlpapi/nf-iphlpapi-getextendedtcptable
- **`GetPerTcpConnectionEStats`** gives bytes per TCP connection, but needs admin plus per-connection enablement, and covers **TCP only**. CS2 game traffic is UDP, so this is useless for it.
- **Real per-PID bytes** require an ETW real-time session on `Microsoft-Windows-Kernel-Network` (admin, more complex). This is a v2 feature.
- **v1:** list CS2's UDP endpoints and show "network-heavy background apps" from the I/O counters, labelled honestly.

### 4.4 Persisting CS2 priority via IFEO

- **Key:** `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Image File Execution Options\cs2.exe\PerfOptions`
- **Values:**
  - `CpuPriorityClass` (DWORD): 1 Idle, 2 Normal, 3 High, 5 BelowNormal, 6 AboveNormal.
  - Optional `IoPriority` (0 VeryLow, 1 Low, 2 Normal).
  - The kernel applies these at process creation.
- **Status.** This is undocumented by Microsoft (COMM; UNVERIFIED official). No public statement from Valve or FACEIT allows or forbids it, and no known bans have been reported. It does not modify the game's files or memory.
- **Safety rules.**
  - Write **only** the `PerfOptions` subkey.
  - **Never** write `Debugger`, `GlobalFlag`, `VerifierDlls` or `MitigationOptions` under IFEO. These are injection/persistence vectors that anti-cheat and AV flag.
  - Restore by deleting `PerfOptions`, plus the `cs2.exe` key if the tool created it.
- **Honest class: C / advanced.** Windows already gives the foreground window a priority boost, and High can starve Discord, audio and mouse software. Offer AboveNormal (6) as the maximum default; High (3) is opt-in.

---

## 5. USB and input

### 5.1 Topology

- **From Go, use SetupAPI/CfgMgr32 directly.** LOCAL: `Get-PnpDevice` without `-PresentOnly` took **more than 120 s**.
  1. `SetupDiGetClassDevsW(nil,nil,0,DIGCF_ALLCLASSES|DIGCF_PRESENT)` → `SetupDiEnumDeviceInfo` → device instance ID and `DEVPKEY_Device_Class`.
  2. Walk upward with `CM_Get_Parent` (cfgmgr32.dll). It is not wrapped in `x/sys/windows`; use `windows.NewLazySystemDLL("cfgmgr32.dll").NewProc("CM_Get_Parent")`.
  - MS: https://learn.microsoft.com/en-us/windows/win32/api/setupapi/nf-setupapi-setupdigetclassdevsw and https://learn.microsoft.com/en-us/windows/win32/api/cfgmgr32/nf-cfgmgr32-cm_get_parent
- **PowerShell equivalent:** `Get-PnpDevice -Class Mouse -PresentOnly`, then `(Get-PnpDeviceProperty -InstanceId $id -KeyName DEVPKEY_Device_Parent).Data`, repeated. Alternative: WMI `Win32_USBControllerDevice` (Antecedent controller → Dependent device).
- **LOCAL chain for a USB mouse:**
  `HID\VID_17EF&PID_60AB\7&...` (class Mouse) → `USB\VID_17EF&PID_60AB\6&...&2` (USB device) → `USB\VID_1A40&PID_0101\...` (**external hub**, Terminus) → `USB\ROOT_HUB30\...` → `PCI\VEN_8086&DEV_06ED...` (Intel xHCI).
- **Composite devices.** Multi-function devices add an `...&MI_xx` interface node between the HID and USB levels.
- **Filtering.** `Class=Mouse` also returns non-USB devices. LOCAL: the first "mouse" found was `ACPI\LEN040F` with an `SWD\DRIVERENUM\SynHidMini` child (Synaptics touchpad). Bluetooth mice appear as `BTHENUM`/`BTHLE`. **Keep only devices that have a `USB\VID_` ancestor.**
- **Controller vendor** from the PCI `VEN_` of the root hub's parent: 8086 Intel, 1022 AMD, 1B21 ASMedia, 1912 Renesas, 1106 VIA, 1B73 Fresco Logic.
- **Hub detection:** any `USB\VID_*` node between the device and `ROOT_HUB*` whose service is `USBHUB3`/`usbhub`.
- **Port path:** `DEVPKEY_Device_LocationPaths`, e.g. `PCIROOT(0)#PCI(1400)#USBROOT(0)#USB(2)`.
- **Front vs rear ports cannot be determined.** Front-panel headers are usually wired to the same chipset controller.

**Recommendations (honest):**
- Plug the mouse directly into the motherboard: no hubs, monitor hubs or docks. Hubs add a transaction-translator hop and power-saving behavior. Evidence for measurable latency is weak but the advice is harmless.
- Prefer chipset or CPU xHCI over third-party controllers when both are available. This is COMM advice with low evidence.
- No credible evidence was found that separating the mouse and keyboard onto different controllers helps. **Do not claim it.**

### 5.2 USB selective suspend (power plan; **opt-in only**, because the user may forbid power-plan changes)

- **GUIDs:** subgroup `2a737441-1930-4402-8d77-b2bebba308a3`, setting `48e6b7a6-50f5-4782-a5d4-53bb8f07e226` (0 = Disabled, 1 = Enabled). LOCAL: AC=1, DC=1 on Balanced.
- **Use the API**, not `powercfg /q`, whose output is localized: `PowerGetActiveScheme`, `PowerReadACValueIndex`/`PowerReadDCValueIndex` to back up, `PowerWriteACValueIndex`/`PowerWriteDCValueIndex` and `PowerSetActiveScheme` to apply (powrprof.dll).
- **CLI equivalent:** `powercfg /setacvalueindex SCHEME_CURRENT 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226 0`, then `powercfg /setactive SCHEME_CURRENT`. Change AC only by default, to keep laptop battery life.
- **Honest class: C/B.** MS states that HID-over-USB selective suspend is off by default unless the device or INF opts in, so wired gaming mice are usually unaffected. It can help wireless receivers that drop the first input after idle.
- MS: https://learn.microsoft.com/en-us/windows-hardware/drivers/hid/selective-suspend-for-hid-over-usb-devices

### 5.3 Per-device "Allow the computer to turn off this device to save power"

- **Mechanism (preferred, LOCAL verified):** WMI `root\wmi:MSPower_DeviceEnable`. `InstanceName` = **PnP instance ID + `_0`** (e.g. `USB\VID_17EF&PID_60AB\6&140249c8&0&2_0`), and `Enable` is a bool.
  ```powershell
  Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable |
    Where-Object { $_.InstanceName -like 'USB\VID_17EF&PID_60AB\6&140249C8&0&2*' } |
    Set-CimInstance -Property @{Enable=$false}
  ```
  Apply it to the **USB device node** (and any hub in the chain), not to the HID child. Back up `Enable`.
- **Registry (fallback, driver-specific, UNVERIFIED semantics).** Values under `HKLM\SYSTEM\CurrentControlSet\Enum\<USB instance>\Device Parameters`. LOCAL:
  - `SelectiveSuspendEnabled` is **REG_BINARY** `{00}`.
  - `EnhancedPowerManagementEnabled` and `AllowIdleIrpInD3` are DWORD.
  - Changes need a device restart or replug.
  - Because these are not DWORD/SZ, they are deliberately **not in `tweaks.json`**. A separate journal entry type is needed.

### 5.4 Polling rate

- **The OS cannot change it.** The rate comes from the device's endpoint `bInterval` and firmware, and is changed only by vendor software or a device switch.
- **Measurement via Raw Input:**
  1. `RegisterRawInputDevices` with usage page 0x01, usage 0x02 (mouse), `hwndTarget` = your window.
  2. Count `WM_INPUT` per `hDevice` where `lLastX` or `lLastY` ≠ 0, per 1-s window, while the user moves the mouse in fast circles for 5 s.
  3. Report the median and maximum after discarding the first second. For 4–8 kHz devices, drain with `GetRawInputBuffer`.
- **Important (COMM; MS fix KB5028185, July 2023): Windows 11 throttles *background* raw-input listeners to ~125 Hz**, coalescing events.
  - A message-only window, or `RIDEV_INPUTSINK` while unfocused, therefore **under-reads**.
  - The meter must be a **visible foreground window owned by the tool**. The console window belongs to conhost/Terminal, not to our process.
  - Use a plain message-only or hidden window only for a coarse estimate.
  - Sources: https://www.techpowerup.com/311178/windows-11-update-fixes-stuttering-problems-for-high-polling-rate-gaming-mice and https://godotengine.org/article/fixing-high-polling-rate-mice-on-windows/
  - MS: https://learn.microsoft.com/en-us/windows/win32/inputdev/about-raw-input and https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-registerrawinputdevices

---

## 6. Ghost (non-present) devices

**Enumerate:**
- Use `SetupDiGetClassDevsW(nil,nil,0,DIGCF_ALLCLASSES)` **without** `DIGCF_PRESENT`.
- A device is non-present when `CM_Get_DevNode_Status` returns `CR_NO_SUCH_DEVINST`, or when `DEVPKEY_Device_IsPresent` is false.
- Read `DEVPKEY_Device_LastArrivalDate` and `DEVPKEY_Device_LastRemovalDate` (Win10+; {83da6326-97a6-4088-9453-a1923f573b29} pid 102/103; UNVERIFIED pids) to apply an age rule.
- LOCAL: 22 ghost devices: HIDClass 7, Monitor 4, AudioEndpoint 3, Mouse 2, USB 2, MEDIA/Net/SCSIAdapter/Volume 1 each.

**Remove:**
- `pnputil /remove-device "<InstanceId>"` (Windows 10 2004+, admin). The output is localized, so rely on the exit code.
- API alternative: `DiUninstallDevice` (newdev.dll).
- The driver package stays in the DriverStore.
- MS: https://learn.microsoft.com/en-us/windows-hardware/drivers/devtest/pnputil-command-syntax

| Allowed by default (non-present and not seen for 30 days or more) | Never (default deny) |
|---|---|
| `USB\*` devices; HIDClass, Mouse, Keyboard; Monitor (`DISPLAY\*`); DiskDrive/WPD (old USB sticks, phones); `Volume` entries of removed USB media; MEDIA (old webcams/headsets, USB only) | `ROOT\*`, `SWD\*` (software devices incl. MMDEVAPI audio endpoints), `ACPI\*`, `PCI\*` (opt-in only, e.g. a moved GPU), `BTHENUM\*`/`BTHLE*` (**paired Bluetooth devices that are switched off appear non-present; removing them unpairs headsets**), `STORAGE\VolumeSnapshot*` (shadow copies), Display adapters, SoftwareComponent, Printer/PrintQueue, `Net` class (opt-in: dock/USB NICs lose static IP/DNS/VPN binding), anything under a docking station |

**Reversibility:**
- Removal is **not** undoable by the tool.
- A removed ghost device re-enumerates and reinstalls automatically when the hardware reconnects, because the driver is still in the DriverStore.
- Per-device settings are lost: COM port numbers, NIC IP configuration, audio endpoint levels.
- The journal records the instance ID, class, friendly name and hardware IDs **for reporting only**. Say all of this in the UI.

---

## 7. Restore points

- **Create (PowerShell 5.1 only, admin):** `Checkpoint-Computer -Description "CS2 Optimizer <ts>" -RestorePointType MODIFY_SETTINGS`. MS: https://learn.microsoft.com/en-us/powershell/module/microsoft.powershell.management/checkpoint-computer
  - When a point already exists within the frequency window, the cmdlet only **warns** ("…already been created within the past 1440 minutes") and does not fail. **Always verify by listing afterward.**
- **Frequency limit:**
  - Value: `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\SystemRestore`, DWORD `SystemRestorePointCreationFrequency` (minutes). It is absent by default, which means 1440 (COMM). The value name is MS-documented: https://learn.microsoft.com/en-us/windows/win32/api/srrestoreptapi/nf-srrestoreptapi-srsetrestorepointw
  - Procedure: journal the old value or its absence, set it to 0, create the point, then restore the old value or delete it.
- **Native API (no PowerShell needed):** `SRSetRestorePointW` (srclient.dll).
  1. Call with `RESTOREPOINTINFOW{dwEventType=BEGIN_SYSTEM_CHANGE(100), dwRestorePtType=MODIFY_SETTINGS(12), llSequenceNumber=0, szDescription}`. It returns `STATEMGRSTATUS{nStatus, llSequenceNumber}`.
  2. After applying changes, call `END_SYSTEM_CHANGE(101)` with that sequence number.
  - MS sample: call `CoInitializeEx` and `CoInitializeSecurity` first.
  - `nStatus == ERROR_SERVICE_DISABLED (1058)` means System Protection is off.
- **WMI:** `root\default:SystemRestore`. `CreateRestorePoint(Description, 12, 100)` returns 0 on success. Enumerate with `SELECT * FROM SystemRestore` (SequenceNumber, Description, CreationTime, RestorePointType). `SystemRestoreConfig` exposes intervals only, not an "enabled" flag. MS: https://learn.microsoft.com/en-us/windows/win32/sr/systemrestore
- **List:** `Get-ComputerRestorePoint | Select SequenceNumber,Description,CreationTime | ConvertTo-Json`.
- **Protection disabled:** an empty list combined with a 1058 status or an error from the create call.
- **Enabling protection** (`Enable-ComputerRestore -Drive "C:\"`) is a change: make it opt-in and journaled (revert with `Disable-ComputerRestore`).
- **Windows 11 Home:** System Restore is available in all editions. It is often disabled by default on new installs (UNVERIFIED frequency).

---

## 8. SFC and DISM (admin)

| Step | Command | Duration |
|---|---|---|
| 1 | `DISM /Online /Cleanup-Image /CheckHealth` | Seconds (reads flags only) |
| 2 | `DISM /Online /Cleanup-Image /ScanHealth` | Minutes |
| 3 | `DISM /Online /Cleanup-Image /RestoreHealth` (optional `/Source:WIM:X:\sources\install.wim:1 /LimitAccess`) | Minutes; uses Windows Update as the repair source |
| 4 | `sfc /scannow` (or `sfc /verifyonly`) | 5–20 min |

MS: https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/repair-a-windows-image and https://support.microsoft.com/en-us/topic/use-the-system-file-checker-tool-to-repair-missing-or-corrupted-system-files-79aa86cb-ca52-166a-92a3-966e85d4094e

**DISM progress.**
- DISM writes lines like `[==========  20.0%   ]`, redrawn with `\r`. Split on `\r|\n` and match `(\d{1,3}(?:[.,]\d)?)%`.
- **The decimal separator is localized:** tr-TR prints `20,0%`.
- Messages are localized, so **use the exit codes:** 0 OK, 87 bad argument, 740 needs elevation, 3010 reboot required, `0x800F081F` source not found, `0x800F0906` cannot download source.
- Better option: the **DISM API** (`dismapi.dll`: `DismInitialize` → `DismOpenSession(DISM_ONLINE_IMAGE)` → `DismCheckImageHealth`/`DismRestoreImageHealth` with a progress callback) avoids text parsing (UNVERIFIED Go binding effort).

**SFC.**
- When stdout is redirected, SFC writes **UTF-16LE** (NUL bytes between characters). Decode with `unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM)`.
- Its exit code is not a reliable verdict, and the text is localized.
- **The authoritative result is `%windir%\Logs\CBS\CBS.log`**, which is English: filter lines containing `[SR]`. "Cannot repair member file" means unrepaired corruption; "Repaired file" means fixed. CBS.log rotates to `CbsPersist_*.log/.cab`.
- DISM log: `%windir%\Logs\DISM\dism.log`.
- SFC needs the `TrustedInstaller` service to be startable, which is one more reason never to disable it. Do not run SFC and DISM concurrently.

---

## 9. Disk cleanup

**General safety rules:**
- Delete only files older than 24 h.
- Skip `ERROR_SHARING_VIOLATION (32)` and `ERROR_ACCESS_DENIED (5)` silently.
- Check `FILE_ATTRIBUTE_REPARSE_POINT` on every entry (`FindFirstFileExW` or `GetFileAttributesExW`) and **never descend into junctions or symlinks**. Do not rely on Go's `filepath.WalkDir` semantics for junctions.
- Run each delete under the resolved real path, and confirm that path stays inside the allowed root.
- No Downloads and no Recycle Bin without explicit opt-in.
- Show sizes before deleting.

| Category | Path / method | Admin | Default | Notes |
|---|---|---|---|---|
| User temp | `GetTempPath2W` → `%LOCALAPPDATA%\Temp` | no | safe | Elevated process: use the **original user's** temp folder (§13) |
| Windows temp | `%SystemRoot%\Temp` | yes | safe | |
| WER reports | `%ProgramData%\Microsoft\Windows\WER\ReportArchive`, `\ReportQueue`, `\Temp`; `%LOCALAPPDATA%\Microsoft\Windows\WER\*` | yes | safe | |
| Delivery Optimization | `Delete-DeliveryOptimizationCache -Force` (cmdlet; do not delete the files directly) | yes | safe | MS: https://learn.microsoft.com/en-us/powershell/module/deliveryoptimization/delete-deliveryoptimizationcache |
| DirectX shader cache | `%LOCALAPPDATA%\D3DSCache`; vendor caches: `%LOCALAPPDATA%\NVIDIA\DXCache`, `\GLCache`, `%ProgramData%\NVIDIA Corporation\NV_Cache`, `%LOCALAPPDATA%\AMD\DxCache`, `\DxcCache`, `\VkCache`, `%LOCALAPPDATA%\Intel\ShaderCache`; Steam `steamapps\shadercache\730` | no | **opt-in** | **Not a performance tweak.** Causes shader-compile stutter on the next CS2 matches. Only useful after a GPU or driver change, or when the cache is corrupt |
| Thumbnail cache | `%LOCALAPPDATA%\Microsoft\Windows\Explorer\thumbcache_*.db` | no | via cleanmgr | Locked by Explorer; use the cleanmgr handler |
| Component store | `Dism /Online /Cleanup-Image /StartComponentCleanup` (**no `/ResetBase`**, which makes installed updates permanent) | yes | moderate | MS: https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/clean-up-the-winsxs-folder |
| cleanmgr handlers | see below | yes | per handler | |

**cleanmgr `/sageset`/`/sagerun` without UI configuration:**
- Handlers live under `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\VolumeCaches\<Handler>`.
- For each chosen handler, create DWORD `StateFlags0731` = 2 (selected) or 0. Journal these as created values.
- Run `cleanmgr.exe /sagerun:0731` and wait for exit.
- Delete the `StateFlags0731` values afterward.
- Before writing, verify that each handler key exists; names vary by build.
- MS: https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/cleanmgr and https://learn.microsoft.com/en-us/windows/win32/lwef/disk-cleanup

**Handler groups:**
- **Safe:** `Temporary Files`, `Temporary Setup Files`, `Thumbnail Cache`, `Windows Error Reporting Files`, `Delivery Optimization Files`, `Windows Upgrade Log Files`, `Setup Log Files`, `Old ChkDsk Files`, `Downloaded Program Files`, `Internet Cache Files`, `Feedback Hub Archive log files`, `Diagnostic Data Viewer database files`, `RetailDemo Offline Content`, `System error minidump files`.
- **Moderate:** `Update Cleanup`, `Device Driver Packages` (removes old driver versions, so driver rollback is lost), `System error memory dump files`, `Language Pack`.
- **Opt-in only:** `D3D Shader Cache`, `Recycle Bin`, `DownloadsFolder`, `Previous Installations` (Windows.old: the OS rollback is lost), `User file versions` (File History: never by default).

---

## 10. Windows Update

| Topic | Mechanism | Recommendation |
|---|---|---|
| Pending updates | COM `Microsoft.Update.Session` → `CreateUpdateSearcher()` → `Search("IsInstalled=0 and IsHidden=0")`. Read per update: `Title`, `KBArticleIDs`, `MsrcSeverity`, `IsDownloaded`, `RebootRequired`, `Type` (1 software, 2 driver). Takes 10 s to minutes and uses the network. Set `searcher.Online=false` for cached metadata. Run in the background with a timeout. MS: https://learn.microsoft.com/en-us/windows/win32/wua_sdk/searching--downloading--and-installing-updates | read-only |
| Reboot pending | `Microsoft.Update.SystemInfo.RebootRequired`; registry: key `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired`, key `...\Component Based Servicing\RebootPending`, value `HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\PendingFileRenameOperations` | warn before a match |
| Driver exclusion | Policy `HKLM\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate` `ExcludeWUDriversInQualityUpdate=1` (catalog id `wu-exclude-drivers`). WU stays on. MS: https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-update | moderate opt-in |
| Active hours | User: `HKLM\SOFTWARE\Microsoft\WindowsUpdate\UX\Settings` `ActiveHoursStart`/`ActiveHoursEnd` (DWORD hour; written by Settings; COMM). Policy: `...\Policies\Microsoft\Windows\WindowsUpdate` `SetActiveHours=1`, `ActiveHoursStart`, `ActiveHoursEnd` (max range 18 h). MS: https://learn.microsoft.com/en-us/windows/deployment/update/waas-restart | Suggest evening gaming hours. Reversible |
| Pause | Settings UI allows up to 35 days. `PauseUpdatesExpiryTime` (UX\Settings) is **undocumented**: do **not** automate it. Open `ms-settings:windowsupdate` with `ShellExecute` and let the user click | link only |
| Delivery Optimization | `DODownloadMode=0` (HTTP only, no peering). 99 = also no DO cloud service; 100 (bypass) is deprecated in Win11. Catalog id `delivery-optimization-no-peering`. MS: https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-deliveryoptimization | moderate |
| Never | Disabling `wuauserv`/`UsoSvc`/WaaSMedic, `NoAutoUpdate`, blocking WU hosts, deferring indefinitely | class E |

FACEIT requires TPM, Secure Boot and a supported, current Windows build (§15). Show "last update installed" from the WU history (`IUpdateSearcher.QueryHistory`) or `Win32_QuickFixEngineering.InstalledOn`, and warn when it is older than 60 days.

---

## 11. Debloat (Appx)

**Commands** (PowerShell 5.1; the Appx module is not always available in PS7):
- **List the current user's packages:**
  `Get-AppxPackage | Select Name,PackageFullName,PackageFamilyName,Version,IsFramework,NonRemovable,SignatureKind | ConvertTo-Json -Compress`
  `-AllUsers` needs admin.
- **Remove for the current user only (recommended):** `Remove-AppxPackage -Package <PackageFullName>`. `NonRemovable=True` packages fail by design. MS: https://learn.microsoft.com/en-us/powershell/module/appx/remove-appxpackage
- **Provisioned packages (not default):** `Get-AppxProvisionedPackage -Online`, `Remove-AppxProvisionedPackage -Online -PackageName <name>`. This affects only new profiles, feature updates may re-provision, and it is hard to reverse. **Do not offer it in v1.** MS: https://learn.microsoft.com/en-us/powershell/module/dism/remove-appxprovisionedpackage
- **Reinstall:**
  1. If the package is still staged (provisioned, or installed for another user): `Add-AppxPackage -RegisterByFamilyName -MainPackage <PFN>`, or `Add-AppxPackage -Register "$env:ProgramFiles\WindowsApps\<PackageFullName>\AppxManifest.xml" -DisableDevelopmentMode`.
  2. Otherwise: `winget install --id <StoreId> --source msstore --accept-package-agreements --accept-source-agreements`. This needs the Store and App Installer, which is why those are protected.
  - MS: https://learn.microsoft.com/en-us/powershell/module/appx/add-appxpackage and https://learn.microsoft.com/en-us/windows/package-manager/winget/install
- **Journal per package:** `Name`, `PackageFullName`, `PackageFamilyName`, `Version`, `StoreId`, `wasProvisioned`.
- **Store IDs** below are LOCAL, verified with `winget show --id <id> --source msstore` on 2026-12-16 (TR region). ✗ means not resolvable.

**Safe:**

| Package name | Store ID |
|---|---|
| Microsoft.BingNews | 9WZDNCRFHVFW ✓ |
| Microsoft.BingWeather | 9WZDNCRFJ3Q2 ✓ |
| Microsoft.BingSearch | 9NZBF4GT040C ✓ |
| Microsoft.GetHelp | 9PKDZBMV1H3T ✓ |
| Microsoft.WindowsFeedbackHub | 9NBLGGH4R32N ✓ |
| Microsoft.ZuneVideo (Movies & TV) | 9WZDNCRFJ3P2 ✓ |
| Clipchamp.Clipchamp | 9P1J8S7CCWWT ✓ |

Retired apps with no reinstall path (removal is harmless because the apps no longer function): Microsoft.549981C3F5F10 (Cortana), Microsoft.People, Microsoft.WindowsMaps, Microsoft.MixedReality.Portal, MicrosoftTeams (old Teams personal/chat), Microsoft.SkypeApp, Microsoft.Windows.DevHome, Microsoft.WindowsCommunicationsApps (Mail & Calendar). Mark them "not reinstallable" in the UI.

**Moderate** (apps people may use):

| Package name | Store ID |
|---|---|
| Microsoft.MicrosoftOfficeHub (= "Microsoft 365 Copilot" app) | 9WZDNCRD29V9 ✓ |
| Microsoft.Copilot (consumer Copilot) | 9NHT9RB2F4HD ✓ |
| Microsoft.Todos | 9NBLGGH5R558 ✓ |
| Microsoft.PowerAutomateDesktop | 9NFTCH6J7FHV ✓ |
| MSTeams (new Teams) | XP8BT8DW290MPQ ✓ |
| Microsoft.OutlookForWindows | 9NRX63209R7B ✓ |
| Microsoft.YourPhone (Phone Link) | 9NMPJ99VJBWV ✓ |
| Microsoft.ZuneMusic (Media Player) | 9WZDNCRFJ3PT ✓ |
| Microsoft.WindowsSoundRecorder | 9WZDNCRFHWKN ✓ |
| Microsoft.WindowsAlarms (Clock) | 9WZDNCRFJ3PR ✓ |
| MicrosoftCorporationII.QuickAssist | 9P7BP5VNWKX5 ✓ |
| Microsoft.MicrosoftStickyNotes | 9NBLGGH4QGHW ✓ |
| MicrosoftWindows.Client.WebExperience (Widgets) | prefer the policy `widgets-news-off` |

**Advanced** (unverified reinstall ID, or likely in use):

| Package name | Store ID |
|---|---|
| Microsoft.MicrosoftSolitaireCollection | 9WZDNCRFHWD2 ✗ UNVERIFIED (region?) |
| Microsoft.Getstarted (Tips) | ✗ none found |
| Microsoft.WindowsCamera | 9WZDNCRFJBBG ✓ (webcam users) |
| Microsoft.XboxSpeechToTextOverlay | ✗ (Game Bar accessibility) |
| Microsoft.MSPaint / Microsoft.Paint, Microsoft.Windows.Photos, Microsoft.ScreenSketch (Snipping Tool, PrtScn key), Microsoft.WindowsCalculator | keep by default |

**Protected** (never remove; hard-coded):

| Group | Packages |
|---|---|
| Store and winget | Microsoft.WindowsStore, Microsoft.StorePurchaseApp, **Microsoft.DesktopAppInstaller** (winget), Microsoft.Services.Store.Engagement |
| Frameworks | Microsoft.VCLibs.*, Microsoft.UI.Xaml.*, Microsoft.NET.Native.Framework.*/Runtime.*, Microsoft.WindowsAppRuntime.* |
| Xbox / gaming | Microsoft.XboxIdentityProvider, Microsoft.GamingServices, Microsoft.GamingApp (Xbox app, 9MV0B5HZVK9Z; remove only if the user confirms no Game Pass), **Microsoft.XboxGamingOverlay** (Game Bar, 9NZKPSTSNW4P; **required by the AMD dual-CCD X3D core-parking driver, §12**), Microsoft.Xbox.TCUI |
| Shell / system | Microsoft.WindowsTerminal, Microsoft.SecHealthUI, Microsoft.Windows.ShellExperienceHost, Microsoft.Windows.StartMenuExperienceHost, MicrosoftWindows.Client.*, Microsoft.AAD.BrokerPlugin, Microsoft.AccountsControl, Microsoft.Windows.CloudExperienceHost, Microsoft.LockApp, Microsoft.Windows.ContentDeliveryManager, Microsoft.Win32WebViewHost, Microsoft.WindowsNotepad, Microsoft.ApplicationCompatibilityEnhancements, Microsoft.OneDriveSync, Microsoft.MicrosoftEdge*/WebView2 |
| Codecs | Microsoft.HEIFImageExtension, Microsoft.HEVCVideoExtension, Microsoft.VP9VideoExtensions, Microsoft.WebMediaExtensions, Microsoft.WebpImageExtension, Microsoft.AV1VideoExtension, Microsoft.RawImageExtension, Microsoft.MPEG2VideoExtension, Microsoft.DolbyAudioExtensions |
| Hardware support apps | NVIDIACorp.NVIDIAControlPanel, AdvancedMicroDevicesInc-2.AMDRadeonSoftware, AppUp.IntelGraphicsExperience, RealtekSemiconductorCorp.RealtekAudioControl, DolbyLaboratories.*, WavesAudio.*, OEM control centers |

---

## 12. Chipset and motherboard detection

| Data | Source |
|---|---|
| Board | `Win32_BaseBoard.Manufacturer`, `.Product`, `.Version`. MS: https://learn.microsoft.com/en-us/windows/win32/cimwin32prov/win32-baseboard |
| BIOS | `Win32_BIOS.SMBIOSBIOSVersion`, `.ReleaseDate` |
| CPU | `Win32_Processor.Name`, `.Manufacturer` (`GenuineIntel`/`AuthenticAMD`), `.NumberOfCores`, `.NumberOfLogicalProcessors`. MS: https://learn.microsoft.com/en-us/windows/win32/cimwin32prov/win32-processor |
| Laptop vs desktop | `Win32_SystemEnclosure.ChassisTypes` (8, 9, 10, 14, 30, 31, 32 = portable), `Win32_ComputerSystem.PCSystemType=2`, presence of `Win32_Battery` |
| Drivers | `Win32_PnPSignedDriver` (`DeviceName`, `DriverVersion`, `DriverDate`, `Manufacturer`, `InfName`, `HardWareID`). Takes a few seconds. Faster: SetupAPI `DEVPKEY_Device_DriverVersion`/`DriverDate` |
| Missing drivers | `Win32_PnPEntity.ConfigManagerErrorCode = 28`, or generic names ("SM Bus Controller", "PCI Device", "Base System Device"). MS: https://learn.microsoft.com/en-us/windows/win32/cimwin32prov/win32-pnpentity |

**AMD:**
- Uninstall entry `DisplayName` "AMD Chipset Software". Search both `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*` and `WOW6432Node`.
- Expected devices: "AMD PSP 10.0/11.0 Device", "AMD GPIO Controller", "AMD SMBus", "AMD I2C Controller", "AMD PPM Provisioning File Driver", and on X3D parts "AMD 3D V-Cache Performance Optimizer".
- **Dual-CCD X3D (7900X3D, 7950X3D, 9900X3D, 9950X3D)** park the non-V-Cache CCD only when all four are present: chipset driver, BIOS, Game Mode on, and Xbox Game Bar installed and updated. Game Bar's game list tells the driver a game is running (COMM: https://www.pcworld.com/article/1524857/how-to-use-amds-ryzen-7000-v-cache-on-windows.html).
- **Consequences for this tool:** protect Game Bar and Game Mode, and do not set affinity or core parking on these CPUs.
- Download: https://www.amd.com/en/support/download/drivers.html (Chipsets → socket → chipset).

**Intel:**
- The chipset INF package installs device names such as "Intel(R) SMBus - xxxx", "Intel(R) LPC/eSPI Controller", "Intel(R) PCI Express Root Port #n" and "Intel(R) Serial IO …", plus the "Intel(R) Management Engine Interface" (MEI) driver.
- An uninstall entry "Intel(R) Chipset Device Software" may or may not exist, because the package is INF-only.
- Download: Intel Driver & Support Assistant, https://www.intel.com/content/www/us/en/support/intel-driver-support-assistant.html

**Laptops:** recommend the OEM support page. OEM-customized drivers can matter for power and thermals. The tool reports only and never downloads or installs drivers.

---

## 13. Admin, elevation, console, locale

**Admin detection.** `windows.GetCurrentProcessToken().IsElevated()` (x/sys/windows).

**Elevated relaunch.**
- Call `windows.ShellExecute(0, "runas", exe, args, cwd, windows.SW_SHOWNORMAL)`.
- If the user cancels UAC, the error is `ERROR_CANCELLED (1223)`.
- To wait for the child, use `ShellExecuteExW` with `SEE_MASK_NOCLOSEPROCESS`, then `WaitForSingleObject`, via a manual syscall if it is not wrapped.
- The elevated child opens a **new console window**, so its output does not appear in the user's terminal.
- **Design:** run analysis unelevated; elevate only the "apply" step, or tell the user to start the terminal as admin.
- MS: https://learn.microsoft.com/en-us/windows/win32/api/shellapi/nf-shellapi-shellexecutew

**Pitfall: HKCU under elevation.**
- With over-the-shoulder UAC (a standard user typing admin credentials), the elevated process runs as **another account**. Its `HKCU`, `%LOCALAPPDATA%`, `%TEMP%` and `Get-AppxPackage` all point to the admin's profile, not the player's.
- **Fix:**
  1. The unelevated instance passes its user SID and profile paths to the child (signed or validated arguments).
  2. The child writes per-user tweaks to `HKEY_USERS\<SID>\...` after checking that the hive is loaded, and uses `Remove-AppxPackage -User <SID>`.
  - Alternative: apply HKCU tweaks from the unelevated instance.
- In the common split-token case (the user is an admin), the SIDs are equal. Compare the token user SIDs to decide.

**ANSI colors.**
- `GetConsoleMode(stdout)`, then `SetConsoleMode(m | ENABLE_VIRTUAL_TERMINAL_PROCESSING (0x4))`.
- If either call fails (stdout redirected, or a legacy console), print plain text. Honor `NO_COLOR`.
- MS: https://learn.microsoft.com/en-us/windows/console/setconsolemode

**UTF-8.**
- Go's `os.Stdout` already uses `WriteConsoleW` for console handles, so Go's own output renders correctly without changing the code page.
- The code page matters for **decoding child-process output**. Optionally call `SetConsoleOutputCP(65001)`/`SetConsoleCP(65001)`, and **restore the original CPs on exit**.
- MS: https://learn.microsoft.com/en-us/windows/console/setconsoleoutputcp

**Turkish-I and other locale issues.**
- Go's `strings.EqualFold`, `ToLower` and `ToUpper` are locale-independent; avoid `unicode.TurkishCase`. Registry and service names compare as ordinal case-insensitive (ASCII).
- In PowerShell, `.ToLower()`/`.ToUpper()` use the current culture (`'FILE'.ToLower()` → `fıle` on tr-TR). Use `.ToLowerInvariant()`, `-eq`/`-like`, or `[StringComparison]::OrdinalIgnoreCase`.
- Decimal separators are localized: `20,0%`.

**Localized outputs to avoid parsing:** `netsh`, `schtasks`, `sfc`, `powercfg /q`, `pnputil`, `vssadmin`, `systeminfo`, DISM messages, `bcdedit`. Use APIs, WMI/CIM, COM, or JSON from PowerShell instead.

**PowerShell from Go.**
- Path: `%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe` (full path, to avoid PATH hijack).
- Arguments: `-NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand <base64 UTF-16LE>` (avoids quoting bugs).
- Script prologue: `[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false); $ProgressPreference='SilentlyContinue'; $ErrorActionPreference='Stop';`
- Output: `ConvertTo-Json -InputObject @(<pipeline>) -Depth 4 -Compress` so that a single result is still an array.
- Convert enums with `[string]` and dates with `.ToString('o')`. PS 5.1 emits `\/Date(...)\/`.
- Each invocation costs ~0.3–1 s, so batch queries.
- `SysProcAttr{HideWindow:true}`.
- Constrained Language Mode, AppLocker or WDAC may block scripts. Detect this and degrade gracefully.

---

## 14. Backup and rollback design

**Journal protocol** (write-ahead, per operation):
1. Append `{"id":N,"op":"reg.set","target":{...},"before":{...},"after":{...},"state":"pending","ts":...}`.
2. Call `FlushFileBuffers`.
3. Apply the change.
4. Append `{"id":N,"state":"applied"}`, then flush.
5. When the batch completes, append `{"batch":B,"state":"committed"}`.

**Atomic whole-file writes** (snapshots or compaction): write a temp file in the same directory, call `FlushFileBuffers`, then `MoveFileExW(MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH)`. MS: https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-movefileexw and https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-flushfilebuffers

**Recovery on start.** For each `pending` entry without an `applied` record, read the live state:
- live = `after` → mark it applied.
- live = `before` → mark it aborted.
- anything else → conflict: ask the user.

Then roll back in **reverse order** on request.

**Registry semantics:**
- `before` = `{keyExisted, valueExisted, type, data}`. Store raw bytes as hex for non-DWORD/SZ values (REG_BINARY StartupApproved, SelectiveSuspendEnabled).
- Restore:
  - If the value was absent → `RegDeleteValue`.
  - If the tool created the key (record `createdKeys`) and it is now empty → delete the key.
  - Otherwise write back the original type and data.
- **Drift check:** if the live value is no longer our `after`, the user or Windows has changed it since. Skip and warn rather than clobber.
- MS: https://learn.microsoft.com/en-us/windows/win32/sysinfo/registry-value-types

**Per entity type:**

| Entity | What to record | Restore action |
|---|---|---|
| Service | `StartType`, `DelayedAutoStart`, template `Start`/`UserServiceFlags`, wasRunning | Restore the config; start only if it was running |
| Task | path, `Enabled` | Set `Enabled` back |
| StartupApproved | raw bytes or absence | Write back or delete |
| Appx | PFN, full name, StoreId | Reinstall (§11) |
| Power setting | scheme GUID, AC/DC index | Write back |
| MSPower_DeviceEnable | InstanceName, `Enable` | Write back |
| Ghost device removal | instance ID, class, friendly name, hardware IDs | **Not reversible** (report only) |
| Restore point | sequence number (informational) | — |

**Location and ACL:**
- Use `%ProgramData%\CS2Optimizer\` (`FOLDERID_ProgramData`). Create it with SDDL `D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)` (protected; SYSTEM and Administrators full; no Users) via `windows.SecurityDescriptorFromString` + `CreateDirectory` with `SECURITY_ATTRIBUTES`.
- On every start, verify that the directory's owner is BA or SY and that the DACL matches.
- If the directory already exists with a weaker ACL or a foreign owner (pre-creation squatting by a standard user), refuse or re-secure it before reading.
- Unelevated report-only output goes to `%LOCALAPPDATA%\CS2Optimizer\`.

**Restore allowlist (anti-tamper).** Each journal entry is accepted only if its target matches the compiled-in catalog:
- registry `(hive, path, name, type)` from `tweaks.json` or the fixed StartupApproved key patterns;
- service names from the curated list, which never includes the denylist;
- task paths from the curated list;
- the IFEO entry `cs2.exe\PerfOptions\{CpuPriorityClass,IoPriority}` only;
- the fixed power GUIDs.

Reject anything else, such as `IFEO\*\Debugger`, `Run` values or `Winlogon`. A tampered journal therefore cannot be used as a write-anything-as-admin primitive. Record the schema version and tool version in every file. Create a restore point before each batch (§7).

---

## 15. Anti-cheat compatibility

| Anti-cheat | Mode | Relevant requirements / flags | Sources |
|---|---|---|---|
| VAC (Valve) | User-mode, signature and heuristic based | Bans for cheats, meaning software that interacts with the game process. Avoid: injecting into or reading `cs2.exe` memory, D3D hooks/overlays, modifying game binaries, the `-insecure` launch option. Config files in `cfg\` are legitimate | https://help.steampowered.com/en/faqs/view/571A-97DA-70E9-FF74 |
| FACEIT AC | **Kernel driver** + client | **TPM 2.0 + Secure Boot mandatory for all players since Nov 2025.** **VBS + IOMMU (Kernel DMA Protection)** mandatory above 3000 Elo since Aug 2025 and rolling out in waves (COMM). FACEIT's FAQ says VBS is needed for reliable IOMMU support. A Windows 11-only requirement (reported for Oct 2026) is **UNVERIFIED**. Also blocks test-signing, kernel debugging, and vulnerable or unsigned drivers | https://support.faceit.com/hc/en-us/articles/23117181142556 (403 to bots; read through search), https://support.faceit.com/hc/en-us/articles/9394645990044-The-history-of-the-FACEIT-Anti-cheat, COMM https://refrag.gg/blog/cs2-secure-boot-tpm-guide |
| Vanguard (Riot), EAC, BattlEye | Kernel | Similar: Secure Boot/TPM (Vanguard on Win11), vulnerable-driver blocks. Their services must not be touched even though CS2 doesn't use them (multi-game users) | UNVERIFIED (general knowledge) |
| Microsoft Vulnerable Driver Blocklist | OS (CI policy) | **Enforced when HVCI/Memory Integrity is on** (also with Smart App Control or S mode). It blocks known-vulnerable drivers such as **WinRing0** (CVE-2020-14979; Defender flags it as `VulnerableDriver:WinNT/Winring0`), shipped by older fan, RGB and monitoring tools | https://learn.microsoft.com/en-us/windows/security/application-security/application-control/app-control-for-business/design/microsoft-recommended-driver-block-rules and https://support.microsoft.com/en-us/windows/security/threat-malware-protection/microsoft-defender-antivirus-alert-vulnerabledriver-winnt-winring0 |

**Rules for the optimizer:**
- **Ship no kernel driver.** No WinRing0, inpoutx64, PawnIO or similar. Collect no MSR, SMBus or EC sensor data.
- Do not open privileged handles to `cs2.exe` (§4.1). Do not inject, overlay or touch game files; at most an optional `autoexec.cfg` written by the user's choice.
- **Never modify** VBS, HVCI, Memory Integrity, TPM, Secure Boot, bcdedit, Defender, SmartScreen, the vulnerable-driver blocklist, or Spectre/Meltdown mitigations (`FeatureSettingsOverride`).
- Sign the release binary with Authenticode, and do not pack it with UPX, to avoid AV and SmartScreen false positives.

**Read-only health checks to show** (allowed, because reading is not "touching"):

| Check | How to read it |
|---|---|
| Secure Boot | `HKLM\SYSTEM\CurrentControlSet\Control\SecureBoot\State` `UEFISecureBootEnabled`, or `Confirm-SecureBootUEFI` (admin) |
| TPM | `Get-Tpm` (admin), or `root\cimv2\Security\MicrosoftTpm:Win32_Tpm` |
| VBS / HVCI | `root\Microsoft\Windows\DeviceGuard:Win32_DeviceGuard`: `VirtualizationBasedSecurityStatus` (2 = running); `SecurityServicesRunning` contains 2 = HVCI |
| Test signing / debug | `NtQuerySystemInformation(SystemCodeIntegrityInformation)`: `CodeIntegrityOptions & 0x2` = test signing, plus kernel-debugger information |
| Blocklist | `HKLM\SYSTEM\CurrentControlSet\Control\CI\Config` `VulnerableDriverBlocklistEnable` |
| WinRing0 present | A kernel-driver service whose `ImagePath` matches `WinRing0`. Suggest updating or uninstalling the owning fan/RGB tool |

Warn when a FACEIT requirement is not met, but never "fix" it automatically. Fixes are BIOS or user actions and fall under the hard rules.

---

## 16. Rejected and excluded tweaks (class E, or C left out of the JSON)

| Tweak | Why excluded |
|---|---|
| Turning off VBS, HVCI or Memory Integrity; `bcdedit` (`disabledynamictick`, `useplatformclock`, `tscsyncpolicy`, test signing) | Hard rule. Also breaks FACEIT. The `bcdedit` timer tweaks are placebo or harmful on modern systems |
| Defender, SmartScreen, Windows Update disable; Spectre/Meltdown mitigations off | Hard rule / security |
| MMCSS `Tasks\Games` `GPU Priority` / `Priority` / `Scheduling Category` / `SFIO Priority` | MS: GPU Priority "not yet used", SFIO "not used"; CS2 is not known to register with MMCSS → placebo |
| `NetworkThrottlingIndex=0xFFFFFFFF` | Only throttles non-multimedia packet processing while MMCSS multimedia playback is active. No evidence for CS2 → placebo |
| `TcpAckFrequency` / `TCPNoDelay` (Nagle) | CS2 game traffic is UDP → no effect |
| `Win32PrioritySeparation` = 0x26 | On client Windows the default 0x2 already means short, variable quanta with 3:1 foreground boost. Per MS blog comments, 0x26 is the same behavior (it is what the "Programs" option writes). Other values are unproven. MS: https://learn.microsoft.com/en-us/archive/blogs/embedded/master-your-quantum, https://technet.microsoft.com/library/Cc976120 |
| HAGS (`GraphicsDrivers\HwSchMode`) | Depends on GPU and driver, needs a reboot, and is default-on in Win11 where supported. Leave as is. MS: https://devblogs.microsoft.com/directx/hardware-accelerated-gpu-scheduling/ |
| Disable fullscreen optimizations (`GameDVR_FSEBehaviorMode`, per-exe compatibility flags) | Contested. Modern FSO with independent flip equals exclusive fullscreen in latency. MS: https://devblogs.microsoft.com/directx/demystifying-full-screen-optimizations/ |
| MSI-mode / IRQ-affinity edits under `Enum\...\Interrupt Management` | Device-specific; can cause no-boot or device failure. Not generic |
| `IRQ8Priority`, `LargeSystemCache`, `DisablePagingExecutive`, `ClearPageFileAtShutdown`, disabling the pagefile, `SvcHostSplitThresholdInKB` | Placebo, obsolete or harmful (crash dumps, out-of-memory risk) |
| Core parking, Ultimate Performance plan, processor min-state 100% | Power-plan changes are opt-in only, outside the registry catalog, and conflict with the AMD X3D driver |
| `Disable-MMAgent -MemoryCompression`, `EnablePrefetcher=0` | Debated; no evidence for CS2 (class C, not shipped) |
| `PauseUpdatesExpiryTime` | Undocumented; use the Settings link |
| `AllowRecallEnablement=0`, `RemoveMicrosoftCopilotApp` | Not reversible / Enterprise-only uninstall |
| `TaskbarDa` (Widgets button, HKCU) | Writes blocked on current Win11 (UCPD, COMM/UNVERIFIED). The policy is used instead |
| Win11 "Do not disturb when playing a game" | Stored in a CloudStore binary blob; not cleanly settable. Default is on. The UI should point the user to Settings > System > Notifications |
| USB power `Device Parameters` binary values | Not DWORD/SZ and driver-specific. Handled by the WMI mechanism in §5.3 |
