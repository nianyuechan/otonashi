@echo off
setlocal
set "ROOT=%~dp0.."
rem start-otonashi.ps1 stays UTF-8 without BOM on purpose. Windows PowerShell 5.1
rem reads it in the ANSI code page, mangles the Chinese comments and fails to
rem parse the script, so prefer PowerShell 7 and fall back only when absent.
set "SHELL=powershell.exe"
where pwsh.exe >nul 2>nul && set "SHELL=pwsh.exe"
"%SHELL%" -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%ROOT%\scripts\start-otonashi.ps1" %*
set "EXITCODE=%ERRORLEVEL%"
if not "%EXITCODE%"=="0" pause
exit /b %EXITCODE%
