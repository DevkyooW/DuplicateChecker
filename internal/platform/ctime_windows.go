//go:build windows

package platform

import (
	"io/fs"
	"syscall"
)

// FileCreateTime returns the file creation time in Unix milliseconds on Windows.
func FileCreateTime(fi fs.FileInfo) int64 {
	if attr, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		ns := attr.CreationTime.Nanoseconds()
		if ns > 0 {
			return ns / 1e6
		}
	}
	return fi.ModTime().UnixMilli()
}
