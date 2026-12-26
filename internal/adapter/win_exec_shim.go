package adapter

import "strings"

// Treat npm shims as data. Match complete templates, not substrings. Unknown
// branches, extra commands, alternate paths and appended options fail closed.
func shimText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	for _, r := range raw {
		if r != '\t' && r != '\n' && (r < 32 || r > 126) {
			return ""
		}
	}
	var lines []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.Trim(line, " \t")
		if line == "" {
			continue
		}
		lines = append(lines, strings.Join(strings.Fields(line), " "))
	}
	return strings.Join(lines, "\n")
}

func knownNodeShim(raw, ext, rel string) bool {
	text := shimText(raw)
	if strings.EqualFold(ext, ".cmd") {
		target := strings.ReplaceAll(rel, "/", "\\")
		if text == shimText(strings.ReplaceAll(npmCMD, "<entry>", target)) {
			return true
		}
		line := strings.TrimPrefix(text, "@ECHO off\n")
		line = strings.TrimPrefix(line, "@")
		return line == `"%~dp0\node.exe" "%~dp0\`+target+`" %*` ||
			line == `"%~dp0node.exe" "%~dp0`+target+`" %*` ||
			line == `node "%~dp0\`+target+`" %*`
	}
	return text == shimText(strings.ReplaceAll(npmPS, "<entry>", rel)) ||
		text == `& "$PSScriptRoot/node.exe" "$PSScriptRoot/`+rel+`" $args`
}

func knownPythonShim(raw string, cmd bool) bool {
	text := shimText(raw)
	if cmd {
		line := strings.TrimPrefix(strings.TrimPrefix(text, "@ECHO off\n"), "@")
		return line == `"%~dp0\python.exe" -m kimi_cli %*` || line == `"%~dp0python.exe" -m kimi_cli %*`
	}
	return text == `& "$PSScriptRoot/python.exe" -m kimi_cli $args`
}

const npmCMDHead = `@ECHO off
GOTO start
:find_dp0
SET dp0=%~dp0
EXIT /b
:start
SETLOCAL
CALL :find_dp0
`

const npmCMD = npmCMDHead + `IF EXIST "%dp0%\node.exe" (
 SET "_prog=%dp0%\node.exe"
) ELSE (
 SET "_prog=node"
 SET PATHEXT=%PATHEXT:;.JS;=;%
)
endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & "%_prog%" "%dp0%\<entry>" %*`

const npmPSHead = `#!/usr/bin/env pwsh
$basedir=Split-Path $MyInvocation.MyCommand.Definition -Parent
$exe=""
if ($PSVersionTable.PSVersion -lt "6.0" -or $IsWindows) {
 # Fix case when both the Windows and Linux builds of Node
 # are installed in the same directory
 $exe=".exe"
}
`

const npmPS = npmPSHead + `$ret=0
if (Test-Path "$basedir/node$exe") {
 # Support pipeline input
 if ($MyInvocation.ExpectingInput) {
  $input | & "$basedir/node$exe" "$basedir/<entry>" $args
 } else {
  & "$basedir/node$exe" "$basedir/<entry>" $args
 }
 $ret=$LASTEXITCODE
} else {
 # Support pipeline input
 if ($MyInvocation.ExpectingInput) {
  $input | & "node$exe" "$basedir/<entry>" $args
 } else {
  & "node$exe" "$basedir/<entry>" $args
 }
 $ret=$LASTEXITCODE
}
exit $ret`

// Some current npm packages publish a PE as their bin, without Node.
func knownNativeShim(raw, ext, rel string) bool {
	if strings.EqualFold(ext, ".cmd") {
		return shimText(raw) == shimText(npmCMDHead+`"%dp0%\`+strings.ReplaceAll(rel, "/", "\\")+`" %*`)
	}
	const nativePS = npmPSHead + `# Support pipeline input
if ($MyInvocation.ExpectingInput) {
 $input | & "$basedir/<entry>" $args
} else {
 & "$basedir/<entry>" $args
}
exit $LASTEXITCODE`
	return shimText(raw) == shimText(strings.ReplaceAll(nativePS, "<entry>", rel))
}
