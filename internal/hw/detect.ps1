# Read-only hardware inventory. Display adapters are enumerated natively in Go
# (SetupDi + driver class key) because Win32_VideoController / Win32_PnPEntity
# can take 15+ seconds on hybrid laptops.
$os = Get-CimInstance Win32_OperatingSystem
$cv = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion' -ErrorAction SilentlyContinue
$cs = Get-CimInstance Win32_ComputerSystem
$enc = @(Get-CimInstance Win32_SystemEnclosure -ErrorAction SilentlyContinue)
$bat = @(Get-CimInstance Win32_Battery -ErrorAction SilentlyContinue)
$cpu = @(Get-CimInstance Win32_Processor)
$mem = @(Get-CimInstance Win32_PhysicalMemory | ForEach-Object {
  [pscustomobject]@{Bank=$_.BankLabel; Locator=$_.DeviceLocator; Capacity=[uint64]$_.Capacity; Speed=[uint32]$_.Speed;
    Configured=[uint32]$_.ConfiguredClockSpeed; SMBIOSType=[uint32]$_.SMBIOSMemoryType; FormFactor=[uint32]$_.FormFactor;
    Manufacturer=$_.Manufacturer; Part=([string]$_.PartNumber).Trim(); ConfiguredVoltage=[uint32]$_.ConfiguredVoltage}
})
$bb = Get-CimInstance Win32_BaseBoard -ErrorAction SilentlyContinue
$bios = Get-CimInstance Win32_BIOS -ErrorAction SilentlyContinue
[pscustomobject]@{
  OS=[pscustomobject]@{Caption=$os.Caption; Version=$os.Version; Build=$os.BuildNumber; UBR=$cv.UBR; DisplayVersion=$cv.DisplayVersion;
    EditionID=$cv.EditionID; Arch=$os.OSArchitecture; Locale=$os.Locale; TotalVisibleKB=[uint64]$os.TotalVisibleMemorySize; FreeKB=[uint64]$os.FreePhysicalMemory}
  System=[pscustomobject]@{Manufacturer=$cs.Manufacturer; Model=$cs.Model; PCSystemType=[uint32]$cs.PCSystemType;
    Chassis=@($enc | ForEach-Object { $_.ChassisTypes } | ForEach-Object { [uint32]$_ }); Batteries=$bat.Count}
  CPUs=@($cpu | ForEach-Object { [pscustomobject]@{Name=$_.Name.Trim(); Manufacturer=$_.Manufacturer; Cores=[uint32]$_.NumberOfCores;
    Threads=[uint32]$_.NumberOfLogicalProcessors; MaxMHz=[uint32]$_.MaxClockSpeed; L2KB=[uint32]$_.L2CacheSize; L3KB=[uint32]$_.L3CacheSize; Socket=$_.SocketDesignation} })
  Memory=$mem
  Board=[pscustomobject]@{Manufacturer=$bb.Manufacturer; Product=$bb.Product}
  BIOS=[pscustomobject]@{Vendor=$bios.Manufacturer; Version=$bios.SMBIOSBIOSVersion; Date=$(if ($bios.ReleaseDate) { $bios.ReleaseDate.ToString('yyyy-MM-dd') } else { '' })}
}
