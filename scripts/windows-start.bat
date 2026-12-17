@echo off
setlocal EnableExtensions

rem Tongtou Matrix - Windows daily launcher (background mode).
rem Starts tongtou.exe hidden (no lingering console window), waits for
rem 127.0.0.1:17788 to accept connections, and opens the default browser with
rem the persisted token from %USERPROFILE%\.tongtou\web.token.
rem Pass --foreground (or custom flags like --addr) to run in the foreground.
rem Use scripts\windows-stop.bat to stop the background server.

set "FROM_SETUP=0"
if /i "%~1"=="--from-setup" (
    set "FROM_SETUP=1"
    shift
)

set "SCRIPT_DIR=%~dp0"
for %%I in ("%SCRIPT_DIR%..") do set "ROOT_DIR=%%~fI"

set "EXE="
if exist "%SCRIPT_DIR%tongtou.exe" set "EXE=%SCRIPT_DIR%tongtou.exe"
if not defined EXE if exist "%ROOT_DIR%\tongtou.exe" set "EXE=%ROOT_DIR%\tongtou.exe"
if not defined EXE if exist "%USERPROFILE%\.tongtou\bin\tongtou.exe" set "EXE=%USERPROFILE%\.tongtou\bin\tongtou.exe"

if not defined EXE (
    if "%FROM_SETUP%"=="0" if exist "%SCRIPT_DIR%windows-setup.bat" (
        call "%SCRIPT_DIR%windows-setup.bat"
        exit /b %ERRORLEVEL%
    )
    echo [Tongtou] tongtou.exe not found. Run scripts\windows-setup.bat first.
    pause
    exit /b 1
)

if /i "%~1"=="--help" goto :show_help
if /i "%~1"=="-h" goto :show_help
if /i "%~1"=="--foreground" goto :run_foreground
if not "%~1"=="" goto :run_custom

rem Background mode: if already running on 127.0.0.1:17788, open existing URL;
rem otherwise start tongtou.exe hidden, record PID, wait until ready, and open.
set "TONGTOU_EXE=%EXE%"
powershell -NoProfile -ExecutionPolicy Bypass -Command ^
    "$ErrorActionPreference = 'Stop';" ^
    "$stDir = Join-Path $env:USERPROFILE '.tongtou';" ^
    "$tokFile = Join-Path $stDir 'web.token';" ^
    "$pidFile = Join-Path $stDir 'web.pid';" ^
    "$errLog = Join-Path $stDir 'web.err.log';" ^
    "function Test-Port { try { $c = New-Object System.Net.Sockets.TcpClient; $ar = $c.BeginConnect('127.0.0.1', 17788, $null, $null); $ok = $ar.AsyncWaitHandle.WaitOne(200, $false); $res = ($ok -and $c.Connected); if ($res) { $c.EndConnect($ar) }; $c.Close(); return $res } catch { return $false } };" ^
    "function Open-Workbench { $url = 'http://127.0.0.1:17788/'; if (Test-Path $tokFile) { $t = (Get-Content $tokFile -Raw -ErrorAction SilentlyContinue); if ($t) { $t = $t.Trim() }; if ($t -match '^[0-9a-fA-F]{64}$') { $url = $url + '#token=' + $t } }; Start-Process $url };" ^
    "if (Test-Port) {" ^
    "  if (Get-Process -Name 'tongtou' -ErrorAction SilentlyContinue) {" ^
    "    Open-Workbench;" ^
    "    Write-Host '[Tongtou] Already running on 127.0.0.1:17788. Opened in default browser.';" ^
    "    exit 0" ^
    "  }" ^
    "  Write-Host '[Tongtou] Port 17788 is in use by another process. Run with --addr 127.0.0.1:17789.';" ^
    "  exit 1" ^
    "}" ^
    "if (-not (Test-Path $stDir)) { New-Item -ItemType Directory -Force -Path $stDir | Out-Null };" ^
    "$proc = Start-Process -FilePath $env:TONGTOU_EXE -ArgumentList @('web','--addr','127.0.0.1:17788') -WindowStyle Hidden -RedirectStandardOutput 'NUL' -RedirectStandardError $errLog -PassThru;" ^
    "Set-Content -Path $pidFile -Value $proc.Id -Encoding Ascii;" ^
    "$ready = $false;" ^
    "for ($i = 0; $i -lt 50; $i++) {" ^
    "  Start-Sleep -Milliseconds 150;" ^
    "  if ($proc.HasExited) { break };" ^
    "  if (Test-Port) { $ready = $true; break }" ^
    "}" ^
    "if (-not $ready) {" ^
    "  Remove-Item -Force -ErrorAction SilentlyContinue $pidFile;" ^
    "  if (-not $proc.HasExited) { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue };" ^
    "  Write-Host '[Tongtou] Failed to start workbench on 127.0.0.1:17788.';" ^
    "  if (Test-Path $errLog) { Get-Content $errLog -Tail 20 };" ^
    "  exit 1" ^
    "}" ^
    "Open-Workbench;" ^
    "Write-Host ('[Tongtou] Started in background (PID ' + $proc.Id + '). Opened in default browser.');" ^
    "exit 0"
if errorlevel 1 (
    echo.
    pause
    exit /b 1
)
exit /b 0

:show_help
"%EXE%" web --help
exit /b %ERRORLEVEL%

:run_foreground
echo [Tongtou] Starting workbench in foreground... (Press Ctrl+C to stop)
"%EXE%" web --open
goto :check_rc

:run_custom
echo [Tongtou] Starting workbench... (Press Ctrl+C to stop)
"%EXE%" web --open %*

:check_rc
set "RC=%ERRORLEVEL%"
if not "%RC%"=="0" (
    echo.
    echo [Tongtou] Exited with code %RC%.
    pause
)
exit /b %RC%
