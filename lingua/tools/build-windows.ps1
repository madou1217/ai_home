param(
  [Parameter(Mandatory=$true)][string]$MsvcRoot,
  [Parameter(Mandatory=$true)][string]$SdkHeadersRoot,
  [Parameter(Mandatory=$true)][string]$SdkLibrariesRoot,
  [Parameter(Mandatory=$true)][string]$RustBin,
  [string]$SdkVersion = '10.0.28000.0',
  [switch]$Release
)
$ErrorActionPreference = 'Stop'
$MsvcRoot = (Resolve-Path $MsvcRoot).Path
$SdkHeadersRoot = (Resolve-Path $SdkHeadersRoot).Path
$SdkLibrariesRoot = (Resolve-Path $SdkLibrariesRoot).Path
$RustBin = (Resolve-Path $RustBin).Path
$paths = @(
  "$MsvcRoot\bin\HostX64\x64\link.exe",
  "$MsvcRoot\include",
  "$MsvcRoot\lib\x64",
  "$SdkHeadersRoot\bin\$SdkVersion\x64\rc.exe",
  "$SdkHeadersRoot\Include\$SdkVersion\um\Windows.h",
  "$SdkHeadersRoot\Include\$SdkVersion\ucrt\stdio.h",
  "$SdkLibrariesRoot\um\x64\kernel32.lib",
  "$SdkLibrariesRoot\ucrt\x64\ucrt.lib",
  "$RustBin\cargo.exe",
  "$RustBin\rustc.exe"
)
foreach ($path in $paths) { if (!(Test-Path $path)) { throw "Build prerequisite missing: $path" } }
$repo = Split-Path $PSScriptRoot -Parent
$env:Path = "$RustBin;$MsvcRoot\bin\HostX64\x64;$SdkHeadersRoot\bin\$SdkVersion\x64;$env:Path"
$env:LIB = "$MsvcRoot\lib\x64;$SdkLibrariesRoot\um\x64;$SdkLibrariesRoot\ucrt\x64"
$env:INCLUDE = "$MsvcRoot\include;$SdkHeadersRoot\Include\$SdkVersion\ucrt;$SdkHeadersRoot\Include\$SdkVersion\um;$SdkHeadersRoot\Include\$SdkVersion\shared;$SdkHeadersRoot\Include\$SdkVersion\winrt;$SdkHeadersRoot\Include\$SdkVersion\cppwinrt"
$env:WindowsSdkDir = "$SdkHeadersRoot\"
$env:WindowsSDKVersion = "$SdkVersion\"
$env:UniversalCRTSdkDir = "$SdkHeadersRoot\"
$env:UCRTVersion = $SdkVersion
$env:VCToolsInstallDir = "$MsvcRoot\"
$env:RUSTC = "$RustBin\rustc.exe"
Push-Location $repo
try {
  & node build.mjs
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  $args = @('build','--locked','--manifest-path','desktop/src-tauri/Cargo.toml')
  if ($Release) { $args += '--release' }
  & "$RustBin\cargo.exe" @args
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  $profile = if ($Release) {'release'} else {'debug'}
  Get-FileHash "desktop/src-tauri/target/$profile/lingua-desktop.exe" -Algorithm SHA256
} finally { Pop-Location }
