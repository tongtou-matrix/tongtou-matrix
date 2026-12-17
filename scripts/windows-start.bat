@echo off
setlocal EnableExtensions

rem Tongtou Matrix - Windows daily launcher.
rem If already running on 127.0.0.1:17788, opens the existing session in the
rem default browser instead of starting a second instance.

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
goto :check_running

:show_help
"%EXE%" web --help
exit /b %ERRORLEVEL%

:check_running
rem If no arguments were supplied and default port 17788 is already listening,
rem open the existing workbench URL in the default browser and exit cleanly.
if "%~1"=="" (
    powershell -NoProfile -ExecutionPolicy Bypass -Command ^
        "try {" ^
        "  $c = New-Object System.Net.Sockets.TcpClient;" ^
        "  $ar = $c.BeginConnect('127.0.0.1', 17788, $null, $null);" ^
        "  $ok = $ar.AsyncWaitHandle.WaitOne(250, $false);" ^
        "  if ($ok -and $c.Connected) {" ^
        "    $c.EndConnect($ar); $c.Close();" ^
        "    $tf = Join-Path $env:USERPROFILE '.tongtou\web.token';" ^
        "    $url = 'http://127.0.0.1:17788/';" ^
        "    if (Test-Path $tf) {" ^
        "      $tok = (Get-Content $tf -Raw).Trim();" ^
        "      if ($tok -match '^[0-9a-fA-F]{64}$') { $url = $url + '#token=' + $tok }" ^
        "    }" ^
        "    Start-Process $url;" ^
        "    Write-Host '[Tongtou] Already running on 127.0.0.1:17788. Opened in default browser.';" ^
        "    exit 10" ^
        "  }" ^
        "  $c.Close()" ^
        "} catch {}"
    if errorlevel 10 exit /b 0
)

echo [Tongtou] Starting workbench... (Press Ctrl+C to stop)
if "%FROM_SETUP%"=="1" (
    "%EXE%" web --open
) else (
    "%EXE%" web --open %*
)
set "RC=%ERRORLEVEL%"
if not "%RC%"=="0" (
    echo.
    echo [Tongtou] Exited with code %RC%.
    pause
)
exit /b %RC%
