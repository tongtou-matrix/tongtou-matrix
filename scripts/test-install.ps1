# Run with pwsh -NoProfile -File scripts/test-install.ps1. Never contact a live host.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Net.Http
Add-Type -ReferencedAssemblies System.Net.Http,System.Collections,System.Net.Primitives -TypeDefinition @'
using System;
using System.Net;
using System.Net.Http;
using System.Threading;
using System.Threading.Tasks;
using System.Collections.Generic;
public class FixtureHandler : HttpMessageHandler {
    public bool AllowAutoRedirect {get;set;} = true;
    public static List<string> Calls = new List<string>();
    public static byte[] Archive;
    public static string Checksums;
    public static string Scenario;
    protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken token) {
        string url = request.RequestUri.AbsoluteUri;
        Calls.Add(url);
        if (AllowAutoRedirect) throw new Exception("automatic redirects enabled");
        var response = new HttpResponseMessage(HttpStatusCode.OK);
        if (Scenario == "offline") response.StatusCode = HttpStatusCode.ServiceUnavailable;
        else if (Scenario == "redirect" || (Scenario == "sums-redirect" && url.EndsWith("/SHA256SUMS"))) {
            response.StatusCode = HttpStatusCode.Redirect;
            response.Headers.Location = new Uri("https://dl.tongtoumatrix.com/bad");
        }
        else if (Scenario == "tagged" && request.RequestUri.Host == "github.com") {
            response.StatusCode = HttpStatusCode.Redirect;
            response.Headers.Location = new Uri(url.Contains("latest/download") ?
                url.Replace("latest/download","download/v1.1.1") :
                "https://cdn.example" + request.RequestUri.AbsolutePath + "?test=1&download=1");
        }
        else if (request.RequestUri.AbsolutePath.EndsWith("/SHA256SUMS")) response.Content = new StringContent(Checksums);
        else response.Content = new ByteArrayContent(Archive);
        return Task.FromResult(response);
    }
}
'@
$Path = Join-Path $PSScriptRoot 'install.ps1'
$Bytes = [IO.File]::ReadAllBytes($Path)
if ([BitConverter]::ToString($Bytes,0,3) -ne 'EF-BB-BF') { throw 'Missing UTF-8 BOM' }
$Source = [IO.File]::ReadAllText($Path)
$Factory = '[System.Net.Http.HttpClientHandler]::new()'
if (-not $Source.Contains($Factory)) { throw 'No transport seam' }
$Installer = [scriptblock]::Create($Source.Replace($Factory,'[FixtureHandler]::new()'))
$Root = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
$Official = 'https://github.com/tongtou-matrix/tongtou-matrix/releases/latest/download'
$Mirror = 'https://mirror.example:4430/files'
$OldPath = $env:PATH
$OldArch = $env:PROCESSOR_ARCHITECTURE
$OldLocal = $env:LOCALAPPDATA
$OldBase = $env:TONGTOU_BASE_URL
try {
  $Src = New-Item -ItemType Directory -Path (Join-Path $Root 'fixture')
  Set-Content -LiteralPath (Join-Path $Src 'tongtou.exe') -Value 'offline fixture'
  $Zip = Join-Path $Root 'fixture.zip'
  [IO.Compression.ZipFile]::CreateFromDirectory($Src.FullName, $Zip)
  [FixtureHandler]::Archive = [IO.File]::ReadAllBytes($Zip)
  $Hash = (Get-FileHash -LiteralPath $Zip -Algorithm SHA256).Hash
  $env:PATH = $Root
  foreach ($Present in $false,$true) {
    if ($Present) {
      function npm { Set-Content -Path (Join-Path $Root 'npm-called') -Value 'unexpected'; throw 'npm called' }
    }
    if ([bool](Get-Command npm -ErrorAction SilentlyContinue) -ne $Present) { throw 'npm visibility mismatch' }
    foreach ($Cpu in 'amd64','arm64') {
      $env:PROCESSOR_ARCHITECTURE = $Cpu
      $File = "tongtou_windows_$Cpu.zip"
      $Line = "$Hash *$File"
      foreach ($Case in 'default','tagged','mirror','missing','duplicate','malformed','mismatch','extra','offline','redirect','sums-redirect','retired','http') {
        $env:LOCALAPPDATA = Join-Path $Root "$Present-$Cpu-$Case"
        $env:TONGTOU_BASE_URL = switch ($Case) {
          mirror { $Mirror }
          retired { 'https://DL.TongtouMatrix.com.:443/old' }
          http { 'http://mirror.example' }
          default { '' }
        }
        [FixtureHandler]::Calls.Clear()
        [FixtureHandler]::Scenario = $Case
        [FixtureHandler]::Checksums = switch ($Case) {
          missing { "$Line.sig" }
          duplicate { "$Line`r`n$Hash  $File" }
          malformed { "zz  $File" }
          mismatch { ('0' * 64) + "  $File" }
          extra { "$Line trailing" }
          default { $Line }
        }
        $Failure = $null
        try { & $Installer 6>$null } catch { $Failure = $_ }
        $Want = $Case -in 'default','tagged','mirror'
        $Installed = Test-Path (Join-Path $env:LOCALAPPDATA 'Programs/TongtouMatrix/bin/tongtou.exe')
        $BaseUrl = if ($Case -eq 'mirror') { $Mirror } else { $Official }
        $Tagged = $Official.Replace('latest/download','download/v1.1.1')
        $Expected = @("$BaseUrl/$File","$BaseUrl/SHA256SUMS")
        if ($Case -eq 'tagged') {
          $Cdn = $Tagged.Replace('github.com','cdn.example')
          $Expected = @("$Official/$File","$Tagged/$File","$Cdn/${File}?test=1&download=1",
                        "$Tagged/SHA256SUMS","$Cdn/SHA256SUMS?test=1&download=1")
        }
        if ($Case -in 'retired','http') { $Expected = @() }
        if ($Case -in 'offline','redirect') { $Expected = @("$Official/$File") }
        $Requests = [FixtureHandler]::Calls -join ' '
        if ($Want -ne ($null -eq $Failure) -or $Installed -ne $Want -or $Requests -cne ($Expected -join ' ')) {
          throw "$Cpu $Case failed. Requests = $Requests. Error = $Failure"
        }
        if (Test-Path (Join-Path $Root 'npm-called')) { throw 'unexpected npm call' }
        Write-Output "$Cpu npm_present=$Present $Case PASS $Requests"
      }
    }
  }
} finally {
  $env:PATH = $OldPath
  $env:PROCESSOR_ARCHITECTURE = $OldArch
  $env:LOCALAPPDATA = $OldLocal
  $env:TONGTOU_BASE_URL = $OldBase
  Remove-Item -Recurse -LiteralPath $Root -Force
}
