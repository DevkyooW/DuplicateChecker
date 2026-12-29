//go:build darwin

package platform

import (
	"io/fs"
	"syscall"
)

// FileCreateTime returns the file birth/creation time in Unix milliseconds on macOS.
func FileCreateTime(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		sec := st.Birthtimespec.Sec
		nsec := st.Birthtimespec.Nsec
		if sec > 0 {
			return sec*1000 + nsec/1e6
		}
	}
	return fi.ModTime().UnixMilli()
}
