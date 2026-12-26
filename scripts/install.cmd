@echo off
rem 703070 agent installer shim for cmd.exe - runs the PowerShell installer.
powershell -NoProfile -ExecutionPolicy Bypass -c "irm https://api.703070.xyz/agent/install.ps1 | iex"
