# Tongtou Matrix — Windows PowerShell Installer (Global & China Mirror Auto-Fallback + SHA-256 Verify)
$ErrorActionPreference = "Stop"

$Arch = if ([Environment]::Is64BitOperatingSystem) {
  if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
} else {
  throw "64-bit Windows is required."
}

$Archive = "tongtou_windows_${Arch}.zip"
if ([string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
  $InstallDir = Join-Path $HOME "AppData\Local\Programs\TongtouMatrix\bin"
} else {
  $InstallDir = Join-Path $env:LOCALAPPDATA "Programs\TongtouMatrix\bin"
}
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
# Escape expandable characters for commands pasted into another PowerShell session.
$CommandDir = $InstallDir.Replace('`', '``').Replace('$', '`$')
Write-Host '1. 验证安装 (v1.0.0)'
Write-Host ('Set-Location -LiteralPath "{0}"; .\tongtou.exe --version; .\tongtou.exe --help' -f $CommandDir)
Write-Host '2. 请先切换到自己的代码项目目录。不要在安装目录或用户主目录根下运行 .\tongtou.exe web。'
Write-Host ('& "{0}\tongtou.exe" web --locale zh-CN' -f $CommandDir)
Write-Host '打开终端显示的网址，在 90 秒内输入配对码。过期后在终端输入 pair 获取新码。'
Write-Host '可选，仅为当前 PowerShell 会话添加 PATH'
Write-Host ('$env:Path = "{0};" + $env:Path' -f $CommandDir)
Write-Host '3. 若其他账户或沙箱组（如 CodexSandboxUsers）可修改用户主目录或删除其中的子项，请在该目录之外指定新的私有状态目录。例如'
Write-Host ('& "{0}\tongtou.exe" web --locale zh-CN --state-dir C:\TongtouState' -f $CommandDir)
Write-Host "Use WSL2 for managed worktrees, process-group cleanup and trio."
