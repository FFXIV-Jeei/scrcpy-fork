@echo off
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scrcpy_ctl.ps1"
echo.
echo Finished. Exit code: %errorlevel%
pause
