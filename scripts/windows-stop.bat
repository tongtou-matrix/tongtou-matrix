@echo off
setlocal EnableExtensions

rem Tongtou Matrix - Stop the background Windows workbench process.

powershell -NoProfile -ExecutionPolicy Bypass -Command ^
    "$pidFile = Join-Path $env:USERPROFILE '.tongtou\web.pid';" ^
    "$stopped = @();" ^
    "if (Test-Path $pidFile) {" ^
    "  $raw = (Get-Content $pidFile -Raw -ErrorAction SilentlyContinue);" ^
    "  if ($raw) { $raw = $raw.Trim() };" ^
    "  if ($raw -match '^\d+$') {" ^
    "    $p = Get-Process -Id ([int]$raw) -ErrorAction SilentlyContinue;" ^
    "    if ($p -and $p.ProcessName -ieq 'tongtou') {" ^
    "      Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue;" ^
    "      $stopped += $p.Id" ^
    "    }" ^
    "  }" ^
    "  Remove-Item -Force -ErrorAction SilentlyContinue $pidFile" ^
    "}" ^
    "if ($stopped.Count -eq 0) {" ^
    "  $procs = Get-Process -Name 'tongtou' -ErrorAction SilentlyContinue;" ^
    "  foreach ($p in $procs) {" ^
    "    Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue;" ^
    "    $stopped += $p.Id" ^
    "  }" ^
    "}" ^
    "if ($stopped.Count -gt 0) {" ^
    "  Write-Host ('[Tongtou] Stopped background server (PID ' + ($stopped -join ', ') + ').')" ^
    "} else {" ^
    "  Write-Host '[Tongtou] No running tongtou process found.'" ^
    "}"
exit /b 0
