@echo off
chcp 65001 >nul
cd /d "%~dp0"

if exist "DuplicateChecker.exe" (
    "DuplicateChecker.exe" -stop
) else (
    echo 未找到 DuplicateChecker.exe。
)
timeout /t 2 >nul
