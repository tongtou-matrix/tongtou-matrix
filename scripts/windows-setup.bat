@echo off
setlocal EnableExtensions

rem Tongtou Matrix - Windows first-time setup and launcher.
rem Builds tongtou.exe from source if missing, adds its directory to the user
rem PATH, creates a Desktop shortcut to windows-start.bat, then starts the
rem local web workbench and opens the default browser.

set "SCRIPT_DIR=%~dp0"
for %%I in ("%SCRIPT_DIR%..") do set "ROOT_DIR=%%~fI"

set "EXE="
if exist "%SCRIPT_DIR%tongtou.exe" set "EXE=%SCRIPT_DIR%tongtou.exe"
if not defined EXE if exist "%ROOT_DIR%\tongtou.exe" set "EXE=%ROOT_DIR%\tongtou.exe"
if not defined EXE if exist "%USERPROFILE%\.tongtou\bin\tongtou.exe" set "EXE=%USERPROFILE%\.tongtou\bin\tongtou.exe"

if not defined EXE (
    if exist "%ROOT_DIR%\go.mod" (
        echo [Tongtou] tongtou.exe not found. Building from source...
        call :build_exe
        if errorlevel 1 (
            echo.
            echo [Tongtou] Build failed. Install Go or download tongtou_windows_*.zip from:
            echo   https://github.com/tongtou-matrix/tongtou-matrix/releases/latest
            echo   or run: powershell -ExecutionPolicy Bypass -File "%SCRIPT_DIR%install.ps1"
            pause
            exit /b 1
        )
        set "EXE=%ROOT_DIR%\tongtou.exe"
    ) else (
        echo [Tongtou] tongtou.exe not found.
        echo Place tongtou.exe next to this folder or run:
        echo   powershell -ExecutionPolicy Bypass -File "%SCRIPT_DIR%install.ps1"
        pause
        exit /b 1
    )
)

for %%I in ("%EXE%") do set "BIN_DIR=%%~dpI"
if "%BIN_DIR:~-1%"=="\" set "BIN_DIR=%BIN_DIR:~0,-1%"

set "TONGTOU_SETUP_BIN=%BIN_DIR%"
set "TONGTOU_START_BAT=%SCRIPT_DIR%windows-start.bat"
powershell -NoProfile -ExecutionPolicy Bypass -Command ^
    "$dir = $env:TONGTOU_SETUP_BIN;" ^
    "$cur = [Environment]::GetEnvironmentVariable('Path','User');" ^
    "$parts = @(); if ($cur) { $parts = $cur -split ';' | Where-Object { $_ -ne '' } };" ^
    "if ($dir -and -not ($parts | Where-Object { $_.TrimEnd('\') -ieq $dir.TrimEnd('\') })) {" ^
    "  $next = if ($cur) { $cur.TrimEnd(';') + ';' + $dir } else { $dir };" ^
    "  [Environment]::SetEnvironmentVariable('Path', $next, 'User');" ^
    "  Write-Host ('[Tongtou] Added to user PATH: ' + $dir)" ^
    "}" ^
    "$desk = [Environment]::GetFolderPath('Desktop');" ^
    "$lnk = Join-Path $desk 'Tongtou Matrix.lnk';" ^
    "if ($desk -and -not (Test-Path $lnk) -and (Test-Path $env:TONGTOU_START_BAT)) {" ^
    "  $ws = New-Object -ComObject WScript.Shell;" ^
    "  $sc = $ws.CreateShortcut($lnk);" ^
    "  $sc.TargetPath = $env:TONGTOU_START_BAT;" ^
    "  $sc.WorkingDirectory = Split-Path -Parent $env:TONGTOU_START_BAT;" ^
    "  $sc.Description = 'Start Tongtou Matrix Workbench';" ^
    "  $sc.WindowStyle = 7;" ^
    "  $sc.Save();" ^
    "  Write-Host ('[Tongtou] Created Desktop shortcut: ' + $lnk)" ^
    "}"

echo [Tongtou] Setup complete. Launching workbench...
call "%SCRIPT_DIR%windows-start.bat" --from-setup
exit /b %ERRORLEVEL%

:build_exe
set "GOARCH_TARGET=amd64"
if /i "%PROCESSOR_ARCHITECTURE%"=="ARM64" set "GOARCH_TARGET=arm64"

where go >nul 2>&1
if not errorlevel 1 (
    pushd "%ROOT_DIR%"
    set "GOOS=windows"
    set "GOARCH=%GOARCH_TARGET%"
    set "CGO_ENABLED=0"
    go build -trimpath -o "%ROOT_DIR%\tongtou.exe" ./cmd/tongtou
    set "RC=%ERRORLEVEL%"
    popd
    exit /b %RC%
)

where wsl >nul 2>&1
if not errorlevel 1 (
    echo [Tongtou] Native Go not found; trying WSL Go toolchain...
    set "TONGTOU_ROOT=%ROOT_DIR%"
    set "TONGTOU_ARCH=%GOARCH_TARGET%"
    powershell -NoProfile -ExecutionPolicy Bypass -Command ^
        "$wp = (& wsl -- wslpath -a $env:TONGTOU_ROOT 2>$null); if ($LASTEXITCODE -ne 0 -or -not $wp) { exit 1 };" ^
        "$lines = @('export PATH=/usr/local/go/bin:$PATH', 'command -v go >/dev/null 2>&1 || exit 1', ('cd ' + [char]39 + $wp.Trim().Replace([char]39, '') + [char]39), ('GOOS=windows GOARCH=' + $env:TONGTOU_ARCH + ' CGO_ENABLED=0 go build -trimpath -o tongtou.exe ./cmd/tongtou'));" ^
        "($lines -join [char]10) | & wsl -- sh -se; exit $LASTEXITCODE"
    exit /b %ERRORLEVEL%
)

exit /b 1
