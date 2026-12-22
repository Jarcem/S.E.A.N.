@echo off
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0start-sean.ps1"
if errorlevel 1 pause
