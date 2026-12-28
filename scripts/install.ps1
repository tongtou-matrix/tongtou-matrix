# Tongtou Matrix — GitHub Releases installer with SHA-256 verification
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

$Base = "https://github.com/tongtou-matrix/tongtou-matrix/releases/latest/download"
if ($env:TONGTOU_BASE_URL) { $Base = $env:TONGTOU_BASE_URL.TrimEnd('/') }
if ($Base -notmatch '^https://[a-z0-9.-]+(:[0-9]+)?(/[^?#\\\s]*)?$') {
  throw "Expected an HTTPS download directory."
}

function Save-TongtouFile([string]$Name, [int]$TimeoutSec, [ref]$ReleaseBase) {
  $Uri = [Uri]"$($ReleaseBase.Value)/$Name"
  $Handler = [System.Net.Http.HttpClientHandler]::new()
  $Handler.AllowAutoRedirect = $false
  $Client = [System.Net.Http.HttpClient]::new($Handler)
  try {
    $Client.Timeout = [TimeSpan]::FromSeconds($TimeoutSec)
    for ($Hop = 0; $Hop -lt 6; $Hop++) {
      if (-not $Uri.IsAbsoluteUri -or $Uri.Scheme -ne 'https' -or $Uri.UserInfo -or
          $Uri.HostNameType -notin 'Dns','IPv4' -or $Uri.IdnHost.TrimEnd('.') -eq 'dl.tongtoumatrix.com') {
        throw "Unsupported or retired download address. Remove the obsolete mirror override."
      }
      $Response = $Client.GetAsync($Uri).GetAwaiter().GetResult()
      try {
        if ([int]$Response.StatusCode -eq 200) {
          $Bytes = $Response.Content.ReadAsByteArrayAsync().GetAwaiter().GetResult()
          [IO.File]::WriteAllBytes((Join-Path $TmpDir $Name), $Bytes)
          return
        }
        if ([int]$Response.StatusCode -notin 301,302,303,307,308 -or -not $Response.Headers.Location) {
          throw "Download failed for $Name (HTTP $([int]$Response.StatusCode))."
        }
        $Uri = [Uri]::new($Uri, $Response.Headers.Location)
        if ($Name -eq $Archive -and $Uri.Host -eq 'github.com' -and
            $Uri.AbsolutePath -like "*/releases/download/*/$Archive") {
          $ReleaseBase.Value = [Uri]::new($Uri, '.').AbsoluteUri.TrimEnd('/')
        }
      } finally { $Response.Dispose() }
    }
    throw "Too many download redirects."
  } finally { $Client.Dispose() }
}

Add-Type -AssemblyName System.Net.Http
$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("tongtou-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TmpDir | Out-Null
try {
  Save-TongtouFile $Archive 60 ([ref]$Base)
  Save-TongtouFile 'SHA256SUMS' 15 ([ref]$Base)
  $ArchivePath = Join-Path $TmpDir $Archive
  $Entries = @(foreach ($Line in Get-Content -LiteralPath (Join-Path $TmpDir 'SHA256SUMS')) {
    $Fields = $Line.Trim() -split '\s+'
    if ($Fields.Count -ge 2 -and ($Fields[1] -ceq $Archive -or $Fields[1] -ceq "*$Archive")) {
      if ($Fields.Count -ne 2 -or $Fields[0] -cnotmatch '^[0-9a-fA-F]{64}$') {
        throw "Malformed checksum for $Archive."
      }
      $Fields[0]
    }
  })
  if ($Entries.Count -ne 1) { throw "Expected exactly one SHA256SUMS entry for $Archive." }
  if ((Get-FileHash -Algorithm SHA256 -LiteralPath $ArchivePath).Hash -ne $Entries[0]) {
    throw "SHA-256 verification failed."
  }
  New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
  Expand-Archive -Force -LiteralPath $ArchivePath -DestinationPath $InstallDir
} finally { Remove-Item -Recurse -Force -LiteralPath $TmpDir }
Write-Host "Installed Tongtou Matrix to $InstallDir\tongtou.exe"
# Escape expandable characters for commands pasted into another PowerShell session.
$CommandDir = $InstallDir.Replace('`', '``').Replace('$', '`$')
Write-Host '1. 验证安装 (v1.1.1)'
Write-Host ('Set-Location -LiteralPath "{0}"; .\tongtou.exe --version; .\tongtou.exe --help' -f $CommandDir)
Write-Host '2. 请先切换到自己的代码项目目录。不要在安装目录或用户主目录根下运行 .\tongtou.exe web。'
Write-Host ('& "{0}\tongtou.exe" web --locale zh-CN' -f $CommandDir)
Write-Host '打开终端显示的网址，在 90 秒内输入配对码。过期后在终端输入 pair 获取新码。'
Write-Host '可选，仅为当前 PowerShell 会话添加 PATH'
Write-Host ('$env:Path = "{0};" + $env:Path' -f $CommandDir)
Write-Host '3. 若其他账户或沙箱组（如 CodexSandboxUsers）可修改用户主目录或删除其中的子项，请在该目录之外指定新的私有状态目录。例如'
Write-Host ('& "{0}\tongtou.exe" web --locale zh-CN --state-dir C:\TongtouState' -f $CommandDir)
Write-Host "Use WSL2 for managed worktrees, process-group cleanup and trio."
