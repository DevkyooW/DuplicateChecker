//go:build darwin

package platform

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// PickFolder opens the native macOS folder selection dialog via AppleScript.
func PickFolder(prompt string) (string, error) {
	if prompt == "" {
		prompt = "选择要扫描的文件夹"
	}
	escaped := strings.ReplaceAll(prompt, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	script := fmt.Sprintf(`POSIX path of (choose folder with prompt "%s")`, escaped)

	cmd := exec.Command("osascript", "-e", script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errMsg := stderr.String()
		if strings.Contains(errMsg, "User canceled") || strings.Contains(errMsg, "-128") {
			return "", ErrCancelled
		}
		return "", fmt.Errorf("打开系统文件夹选择器失败: %s", strings.TrimSpace(errMsg))
	}
	path := strings.TrimSpace(stdout.String())
	if path == "" {
		return "", ErrCancelled
	}
	return filepath.Clean(path), nil
}

// OpenFile opens the target file using the default macOS application.
func OpenFile(path string) error {
	return exec.Command("open", path).Start()
}

// RevealInFileManager highlights the target file in macOS Finder.
func RevealInFileManager(path string) error {
	return exec.Command("open", "-R", path).Start()
}

// OpenBrowser opens the URL in the default macOS web browser.
func OpenBrowser(url string) error {
	return exec.Command("open", url).Start()
}

// FileManagerName returns the localized name of the OS file manager.
func FileManagerName() string {
	return "访达"
}

// TrashSupported reports whether moving files to macOS Trash is available.
func TrashSupported() (bool, string) {
	if _, err := exec.LookPath("osascript"); err == nil {
		return true, ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if info, err := os.Stat(filepath.Join(home, ".Trash")); err == nil && info.IsDir() {
			return true, ""
		}
	}
	return false, "当前 macOS 环境未检测到可用废纸篓接口，将永久删除文件"
}

// MoveToTrash moves a file to macOS Trash via Finder (supports Put Back),
// falling back to ~/.Trash on headless sessions.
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

	if _, err := exec.LookPath("osascript"); err == nil {
		escaped := strings.ReplaceAll(absPath, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		script := fmt.Sprintf(`tell application "Finder" to delete POSIX file "%s"`, escaped)
		var stderr bytes.Buffer
		cmd := exec.Command("osascript", "-e", script)
		cmd.Stderr = &stderr
		if runErr := cmd.Run(); runErr == nil {
			return nil
		}
	}

	// Fallback: move directly into ~/.Trash with collision-safe name.
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return fmt.Errorf("无法定位废纸篓目录")
	}
	trashDir := filepath.Join(home, ".Trash")
	if err := os.MkdirAll(trashDir, 0o700); err != nil {
		return fmt.Errorf("无法访问废纸篓目录: %w", err)
	}
	base := filepath.Base(absPath)
	dst := filepath.Join(trashDir, base)
	if _, err := os.Lstat(dst); err == nil {
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		dst = filepath.Join(trashDir, fmt.Sprintf("%s_%d%s", stem, time.Now().UnixNano(), ext))
	}
	if err := os.Rename(absPath, dst); err != nil {
		return fmt.Errorf("移入废纸篓失败: %w", err)
	}
	return nil
}
