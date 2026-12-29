//go:build darwin

package platform

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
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
