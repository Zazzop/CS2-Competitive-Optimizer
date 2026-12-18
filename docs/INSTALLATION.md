# Installation

## Requirements

| | |
|---|---|
| OS | Windows 10 21H2+ or Windows 11 (x64) |
| Runtime | None. `cs2opt.exe` is a single standalone executable (no Python, Node or .NET) |
| Rights | Analysis: normal user. Applying changes: **Run as administrator** |
| Optional | [PresentMon](https://github.com/GameTechDev/PresentMon) 2.6.1 for FPS benchmarks (`cs2opt tools fetch presentmon`); NVIDIA driver (includes `nvidia-smi`) for GPU telemetry |

Works in Windows Terminal, PowerShell 5.1/7 and the classic CMD console. Colours are enabled automatically and disabled when output is redirected or `NO_COLOR` is set.

## Option A: prebuilt executable

1. Download `cs2opt.exe` from the [latest release](https://github.com/Zazzop/CS2-Competitive-Optimizer/releases/latest) and copy it to a folder of your choice, for example `C:\Tools\cs2opt\`.
2. Check its hash against `SHA256SUMS.txt` from the same release:
   ```powershell
   Get-FileHash C:\Tools\cs2opt\cs2opt.exe -Algorithm SHA256
   ```
3. Optionally, add the folder to `PATH`: *Settings › System › About › Advanced system settings › Environment Variables*.
4. Open **Terminal (Admin)** and run `cs2opt` for the menu, or `cs2opt scan`.

The executable is not code-signed, so SmartScreen may warn on first run. Verify the hash first.

## Option B: build from source

```powershell
winget install GoLang.Go          # Go 1.26 or newer
git clone https://github.com/Zazzop/CS2-Competitive-Optimizer.git
cd CS2-Competitive-Optimizer
.\build.ps1                       # vet + unit tests + build → bin\cs2opt.exe
.\build.ps1 -Integration          # additionally run read-only integration tests on this PC
```

Manual equivalent:

```powershell
go test ./...
go build -trimpath -ldflags "-s -w" -o bin\cs2opt.exe .\cmd\cs2opt
```

## First run

```powershell
cs2opt scan                       # read-only analysis, no admin needed
cs2opt tools fetch presentmon     # explicit, hash-verified download for benchmarks
cs2opt benchmark run --runs 3 --label baseline   # CS2 must be running (admin terminal)
cs2opt recommend                  # what to change, ranked by evidence
```

## Files it creates

| Path | Purpose |
|---|---|
| `%LOCALAPPDATA%\CS2Optimizer\` | config, logs, benchmarks, reports, tools |
| `%ProgramData%\CS2Optimizer\journal\` | rollback journal (admin-only ACL) |

## Uninstall

1. Undo the changes cs2opt made: `cs2opt rollback --all --apply` in an admin terminal.
2. Delete `cs2opt.exe`, `%LOCALAPPDATA%\CS2Optimizer` and `%ProgramData%\CS2Optimizer`.
3. If you installed the GSI config, delete `game\csgo\cfg\gamestate_integration_cs2opt.cfg`. A rollback of that session also removes it.
