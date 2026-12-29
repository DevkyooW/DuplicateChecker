//go:build windows

package platform

import (
	"bytes"
	"fmt"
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
