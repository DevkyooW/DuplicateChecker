@echo off
chcp 65001 >nul
cd /d "%~dp0"

if not exist "DuplicateChecker.exe" (
    echo 未找到 DuplicateChecker.exe，请先编译或下载 Windows 版本放于本目录。
    pause
    exit /b 1
)

echo 正在启动 DuplicateChecker（关闭窗口或双击 stop-windows.bat / 网页点击关闭服务均可停止）...
"DuplicateChecker.exe" %*
