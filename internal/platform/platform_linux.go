//go:build linux

package platform

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// PickFolder opens the native Linux folder selection dialog via zenity, kdialog, or yad.
func PickFolder(prompt string) (string, error) {
	if prompt == "" {
		prompt = "选择要扫描的文件夹"
	}

	if _, err := exec.LookPath("zenity"); err == nil {
		cmd := exec.Command("zenity", "--file-selection", "--directory", "--title="+prompt)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		if err := cmd.Run(); err != nil {
			return "", ErrCancelled
		}
		p := strings.TrimSpace(stdout.String())
		if p == "" {
			return "", ErrCancelled
		}
		return filepath.Clean(p), nil
	}

	if _, err := exec.LookPath("kdialog"); err == nil {
		cmd := exec.Command("kdialog", "--getexistingdirectory", ".", "--title", prompt)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		if err := cmd.Run(); err != nil {
			return "", ErrCancelled
		}
		p := strings.TrimSpace(stdout.String())
		if p == "" {
			return "", ErrCancelled
		}
		return filepath.Clean(p), nil
	}

	if _, err := exec.LookPath("yad"); err == nil {
		cmd := exec.Command("yad", "--file-selection", "--directory", "--title="+prompt)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		if err := cmd.Run(); err != nil {
			return "", ErrCancelled
		}
		p := strings.TrimSpace(stdout.String())
		if p == "" {
			return "", ErrCancelled
		}
		return filepath.Clean(p), nil
	}

	return "", fmt.Errorf("未检测到系统文件夹选择器（请安装 zenity 或 kdialog，或直接手动输入路径）")
}

// OpenFile opens the target file using xdg-open.
func OpenFile(path string) error {
	return exec.Command("xdg-open", path).Start()
}

// RevealInFileManager highlights the file via D-Bus FileManager1, falling back to opening its parent directory.
func RevealInFileManager(path string) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	fileURI := (&url.URL{Scheme: "file", Path: absPath}).String()

	if _, err := exec.LookPath("dbus-send"); err == nil {
		cmd := exec.Command(
			"dbus-send",
			"--session",
			"--dest=org.freedesktop.FileManager1",
			"--type=method_call",
			"/org/freedesktop/FileManager1",
			"org.freedesktop.FileManager1.ShowItems",
			"array:string:"+fileURI,
			"string:",
		)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return exec.Command("xdg-open", filepath.Dir(absPath)).Start()
}

// OpenBrowser opens the URL using xdg-open.
func OpenBrowser(targetURL string) error {
	return exec.Command("xdg-open", targetURL).Start()
}

// FileManagerName returns the localized name of the OS file manager.
func FileManagerName() string {
	return "文件管理器"
}

// TrashSupported reports whether a desktop trash utility (gio / trash-put / kioclient5) is installed.
func TrashSupported() (bool, string) {
	for _, bin := range []string{"gio", "trash-put", "kioclient5"} {
		if _, err := exec.LookPath(bin); err == nil {
			return true, ""
		}
	}
	return false, "当前 Linux 环境未安装回收站工具（gio / trash-put / kioclient5），删除操作将会永久删除文件"
}

// MoveToTrash moves a file to the Linux freedesktop Trash via gio, trash-put, or kioclient5.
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

	if _, err := exec.LookPath("gio"); err == nil {
		var stderr bytes.Buffer
		cmd := exec.Command("gio", "trash", absPath)
		cmd.Stderr = &stderr
		if runErr := cmd.Run(); runErr != nil {
			return fmt.Errorf("gio trash 失败: %s", strings.TrimSpace(stderr.String()))
		}
		return nil
	}

	if _, err := exec.LookPath("trash-put"); err == nil {
		var stderr bytes.Buffer
		cmd := exec.Command("trash-put", absPath)
		cmd.Stderr = &stderr
		if runErr := cmd.Run(); runErr != nil {
			return fmt.Errorf("trash-put 失败: %s", strings.TrimSpace(stderr.String()))
		}
		return nil
	}

	if _, err := exec.LookPath("kioclient5"); err == nil {
		var stderr bytes.Buffer
		cmd := exec.Command("kioclient5", "move", absPath, "trash:/")
		cmd.Stderr = &stderr
		if runErr := cmd.Run(); runErr != nil {
			return fmt.Errorf("kioclient5 移入回收站失败: %s", strings.TrimSpace(stderr.String()))
		}
		return nil
	}

	return fmt.Errorf("当前系统不支持回收站")
}
