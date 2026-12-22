# Tongtou Matrix — Windows PowerShell Installer (Global & China Mirror Auto-Fallback + SHA-256 Verify)
$ErrorActionPreference = "Stop"

$Arch = if ([Environment]::Is64BitOperatingSystem) {
  if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
} else {
  throw "64-bit Windows is required."
}

$Archive = "tongtou_windows_${Arch}.zip"
$InstallDir = Join-Path $HOME ".tongtou\bin"
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("tongtou-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $TmpDir | Out-Null

$Sources = @(
  "https://dl.tongtoumatrix.com/releases/latest",
  "https://github.com/tongtou-matrix/tongtou-matrix/releases/latest/download"
)

$Downloaded = $false
foreach ($Base in $Sources) {
  try {
    Invoke-WebRequest -UseBasicParsing -TimeoutSec 15 -Uri "$Base/$Archive" -OutFile "$TmpDir\$Archive"
    Invoke-WebRequest -UseBasicParsing -TimeoutSec 10 -Uri "$Base/SHA256SUMS" -OutFile "$TmpDir\SHA256SUMS"
    $Downloaded = $true
    break
  } catch {}
}
if (-not $Downloaded) { throw "Failed to download Tongtou Matrix from all mirrors." }

$Expected = (Get-Content "$TmpDir\SHA256SUMS" | Where-Object { $_ -match $Archive } | Select-Object -First 1).Split(" ", [System.StringSplitOptions]::RemoveEmptyEntries)[0]
$Actual = (Get-FileHash -Algorithm SHA256 "$TmpDir\$Archive").Hash.ToLower()
if (-not $Expected -or ($Actual -ne $Expected.ToLower())) {
  throw "SHA-256 verification failed (expected $Expected, got $Actual)."
}

Expand-Archive -Force -Path "$TmpDir\$Archive" -DestinationPath $InstallDir
Remove-Item -Recurse -Force $TmpDir
Write-Host "Installed Tongtou Matrix to $InstallDir\tongtou.exe"
Write-Host "In $InstallDir run .\tongtou.exe --version and .\tongtou.exe --help"
Write-Host "v1.0.0: run .\tongtou.exe web and open the printed URL. Enter the 90-second code. Type pair for a replacement."
Write-Host "Use WSL2 for managed worktrees, process-group cleanup and trio."
