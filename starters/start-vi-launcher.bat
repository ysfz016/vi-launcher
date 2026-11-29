@echo off
rem Starts vi-launcher (vi-launcher.exe in this folder).
rem It first clears Windows' "downloaded from the internet" mark on vi-launcher.exe, so the
rem "Windows protected your PC" warning doesn't come up each time.
setlocal
set "HERE=%~dp0"
if not exist "%HERE%vi-launcher.exe" (
  echo vi-launcher.exe is not next to this file: put both in the same folder.
  pause
  exit /b 1
)
powershell -NoProfile -ExecutionPolicy Bypass -Command "Get-ChildItem -LiteralPath $env:HERE -File | Unblock-File" >nul 2>&1
start "vi-launcher" "%HERE%vi-launcher.exe"
endlocal
