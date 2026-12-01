@echo off
rem Updates this dreambridge folder to the newest release (see update.ps1).
rem All on one line: the update replaces this file, and cmd reads a batch file as it runs.
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0update.ps1" %* & pause & exit /b
