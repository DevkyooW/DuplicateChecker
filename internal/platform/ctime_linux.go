//go:build linux

package platform

import (
	"io/fs"
	"syscall"
)

// FileCreateTime returns file status/creation time in Unix milliseconds on Linux.
func FileCreateTime(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		sec := int64(st.Ctim.Sec)
		nsec := int64(st.Ctim.Nsec)
		if sec > 0 {
			return sec*1000 + nsec/1e6
		}
	}
	return fi.ModTime().UnixMilli()
}
