//go:build windows

package platform

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// PickFolder opens the native Windows folder selection dialog via PowerShell.
func PickFolder(prompt string) (string, error) {
	if prompt == "" {
		prompt = "选择要扫描的文件夹"
	}
	escaped := strings.ReplaceAll(prompt, `'`, `''`)
	psScript := fmt.Sprintf(`
Add-Type -AssemblyName System.Windows.Forms
[System.Windows.Forms.Application]::EnableVisualStyles()
$f = New-Object System.Windows.Forms.Form
$f.TopMost = $true
$f.StartPosition = 'CenterScreen'
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = '%s'
$d.ShowNewFolderButton = $true
$res = $d.ShowDialog($f)
$f.Dispose()
if ($res -eq [System.Windows.Forms.DialogResult]::OK) {
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
    Write-Output $d.SelectedPath
}
`, escaped)

	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-STA", "-Command", psScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("打开系统文件夹选择器失败: %s", strings.TrimSpace(stderr.String()))
	}
	path := strings.TrimSpace(stdout.String())
	if path == "" {
		return "", ErrCancelled
	}
	return filepath.Clean(path), nil
}

// OpenFile opens the target file with the default Windows application.
func OpenFile(path string) error {
	cmd := exec.Command("cmd", "/c", "start", "", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

// RevealInFileManager opens Windows Explorer and selects the target file.
func RevealInFileManager(path string) error {
	clean := filepath.Clean(path)
	cmd := exec.Command("explorer", "/select,"+clean)
	return cmd.Start()
}

// OpenBrowser opens the URL in the default Windows web browser.
func OpenBrowser(url string) error {
	cmd := exec.Command("cmd", "/c", "start", "", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

// FileManagerName returns the localized name of the OS file manager.
func FileManagerName() string {
	return "资源管理器"
}

// TrashSupported reports whether Windows Recycle Bin is available.
func TrashSupported() (bool, string) {
	if _, err := exec.LookPath("powershell"); err == nil {
		return true, ""
	}
	return false, "当前 Windows 环境未检测到 PowerShell 回收站接口，将永久删除文件"
}

// MoveToTrash sends a file to the Windows Recycle Bin without confirmation popups.
func MoveToTrash(path string) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = filepath.Clean(path)
	}
	if _, err := os.Lstat(absPath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	escaped := strings.ReplaceAll(absPath, `'`, `''`)
	psScript := fmt.Sprintf(`
Add-Type -AssemblyName Microsoft.VisualBasic
[Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile('%s', [Microsoft.VisualBasic.FileIO.UIOption]::OnlyErrorDialogs, [Microsoft.VisualBasic.FileIO.RecycleOption]::SendToRecycleBin)
`, escaped)
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", psScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("移入回收站失败: %s", strings.TrimSpace(stderr.String()))
	}
	return nil
}
