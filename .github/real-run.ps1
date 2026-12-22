# Runs cs2opt for real on the throwaway GitHub machine: apply, check, roll
# back, check that everything is as before. Never run this on your own PC.
$ErrorActionPreference = 'Stop'
if ($env:GITHUB_ACTIONS -ne 'true') { throw 'this script changes Windows settings and only runs on GitHub' }
[Console]::OutputEncoding = [Text.Encoding]::UTF8

$exe = (Resolve-Path ./bin/cs2opt.exe).Path
$root = Join-Path $env:RUNNER_TEMP 'cs2opt-real'
$env:CS2OPT_HOME = "$root\home"

function Run {
    Write-Host "> cs2opt $args"
    & $exe @args
    if ($LASTEXITCODE) { throw "cs2opt $args ended with exit code $LASTEXITCODE" }
}
function Assert($ok, $text) {
    if (-not $ok) { throw "FAILED: $text" }
    Write-Host "ok: $text"
}

# A Steam folder with one player, so that the CS2 steps have something to do.
$steam = "$root\Steam"
$user = "$steam\userdata\39734274"
$launch = "$user\config\localconfig.vdf"
$video = "$user\730\local\cfg\cs2_video.txt"
$cs2 = "$steam\steamapps\common\Counter-Strike Global Offensive\game\bin\win64\cs2.exe"
$files = @{
    "$steam\steamapps\appmanifest_730.acf" = '"AppState" { "installdir" "Counter-Strike Global Offensive" }'
    $cs2 = 'not a program'
    $launch = '"UserLocalConfigStore" { "Software" { "Valve" { "Steam" { "apps" { "730" { "LaunchOptions" "-novid -noreflex -freq 240" } } } } } }'
    $video = "`"video.cfg`"`n{`n`t`"setting.mat_vsync`"`t`t`"1`"`n`t`"setting.msaa_samples`"`t`t`"8`"`n}`n"
}
foreach ($f in $files.GetEnumerator()) {
    New-Item -ItemType Directory -Force (Split-Path $f.Key) | Out-Null
    [IO.File]::WriteAllText($f.Key, $f.Value)
}
New-Item -ItemType Directory -Force "$root\home\data" | Out-Null
@{ steamPath = $steam } | ConvertTo-Json | Set-Content "$root\home\data\config.json" -Encoding ascii

function Game { (Get-FileHash $launch).Hash + (Get-FileHash $video).Hash }
function Plan { [string](powercfg /getactivescheme) }
function Tweaks { ((Run windows tweaks list --json) | Out-String | ConvertFrom-Json).tweaks | Select-Object id, state, entries | ConvertTo-Json -Depth 8 -Compress }

# --------------------------------------------------------- optimize, rollback
$game0 = Game; $plan0 = Plan; $tweaks0 = Tweaks
$steps = Run optimize --profile competitive --apply --yes --no-restore-point --json | Out-String | ConvertFrom-Json
Assert (@($steps | Where-Object status -ne 'ok').Count -eq 0) 'every step of optimize succeeded'
Assert ((Tweaks) -ne $tweaks0) 'optimize changed Windows settings'
Assert ((Game) -eq $game0) 'optimize left launch options and video settings alone'
Assert ((Plan) -eq $plan0) 'optimize left the power plan alone'

Run optimize --profile max-fps --cs2-settings --apply --yes --no-restore-point
Assert ((Game) -ne $game0) '--cs2-settings changed the CS2 files'
Assert ((Get-Content $launch -Raw).Contains('-noreflex')) '-noreflex was kept'

Run rollback --all --apply --yes
Assert ((Game) -eq $game0) 'rollback restored the CS2 files byte for byte'
Assert ((Tweaks) -eq $tweaks0) 'rollback restored every Windows setting'

# ------------------------------- backup of an older version, retired tweak
$key = 'SYSTEM\CurrentControlSet\Control\Power\PowerThrottling'
$had = (Get-ItemProperty "HKLM:\$key" -ErrorAction SilentlyContinue).PowerThrottlingOff
Assert ($null -eq $had) 'PowerThrottlingOff is not set on a fresh Windows'
if (-not (Test-Path "HKLM:\$key")) { New-Item "HKLM:\$key" | Out-Null }
Set-ItemProperty "HKLM:\$key" PowerThrottlingOff 1 -Type DWord
$side = { param($v) @{ hive = 'HKLM'; path = $key; name = 'PowerThrottlingOff'; value = $v } }
@{
    id = '20261216-100000-abcd'; command = 'windows tweaks apply'; created = '2026-12-16T10:00:00Z'; host = 'old'
    entries = @(@{ seq = 1; kind = 'registry'; target = $key; state = 'applied'; time = '2026-12-16T10:00:00Z'
            before = (& $side @{ exists = $false }); after = (& $side @{ exists = $true; type = 'DWORD'; num = 1 }) })
} | ConvertTo-Json -Depth 8 | Set-Content "$root\home\state\journal\20261216-100000-abcd.json" -Encoding ascii
Run rollback 20261216-100000-abcd --apply --yes
Assert ($null -eq (Get-ItemProperty "HKLM:\$key").PowerThrottlingOff) 'a retired tweak from an older version was rolled back'

# ------------------------------------------------------------ scheduled task
$task = foreach ($name in @(
        'Customer Experience Improvement Program\Consolidator', 'Application Experience\PcaPatchDbTask', 'Autochk\Proxy'
        'DiskDiagnostic\Microsoft-Windows-DiskDiagnosticDataCollector', 'Power Efficiency Diagnostics\AnalyzeSystem'
        'Application Experience\StartupAppTask', 'Device Information\Device', 'Windows Error Reporting\QueueReporting')) {
    $folder, $leaf = $name -split '\\'
    Get-ScheduledTask -TaskPath "\Microsoft\Windows\$folder\" -TaskName $leaf -ErrorAction SilentlyContinue | Where-Object State -ne 'Disabled'
}
$task = @($task)[0]
Assert ($null -ne $task) 'this Windows has a task from the list that is switched on'
$one = @{ TaskPath = $task.TaskPath; TaskName = $task.TaskName }
Run system tasks --disable "$($task.TaskPath)$($task.TaskName)" --apply --yes
Assert ((Get-ScheduledTask @one).State -eq 'Disabled') "the task $($task.TaskName) was disabled"
Run rollback --last --apply --yes
Assert ((Get-ScheduledTask @one).State -ne 'Disabled') 'rollback enabled the task again'

# ----------------------------------------------------------------- read-only
$scan = Run scan --quick --json | Out-String | ConvertFrom-Json
Assert ($scan.timings.Count -ge 8) 'scan recorded how long each check took'
$scan.timings | Sort-Object ms -Descending | Format-Table | Out-String | Write-Host
if ($scan.errors) { Write-Host 'checks that could not run here:'; $scan.errors | Format-List | Out-String | Write-Host }
Assert ($scan.errors.PSObject.Properties.Name -notcontains 'windows-boot-clock') 'the boot clock check can read bcdedit'
Run windows analyze

$net = Run network analyze --quick --json | Out-String | ConvertFrom-Json
Assert ($null -ne $net.adapter) 'the combined network query found the adapter'
$bad = @($net.errors | Where-Object { $_ -and $_ -notlike 'wlan*' })
Assert ($bad.Count -eq 0) "the combined network query has no failed part $bad"

# ---------------------------------------------------- benchmark, made-up data
foreach ($i in 1..3) {
    Run benchmark import docs/examples/SYNTHETIC-before.csv --label before | Out-Null
    Run benchmark import docs/examples/SYNTHETIC-after.csv --label after | Out-Null
}
$cmp = Run benchmark compare before after --json | Out-String | ConvertFrom-Json
Assert (($cmp.deltas | Where-Object metric -eq 'avg_fps').verdict -eq 'better') 'compare judges three runs per side'

Write-Host 'all real runs passed'
