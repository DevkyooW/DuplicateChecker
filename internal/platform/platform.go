package platform

import (
	"errors"
	"net"
	"os"
)

// ErrCancelled is returned when the user cancels the native folder picker dialog.
var ErrCancelled = errors.New("cancelled")

// GetLocalIPs returns non-loopback IPv4 addresses for LAN access from phones/tablets.
func GetLocalIPs() []string {
	var ips []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ips
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP.IsLoopback() {
			continue
		}
		ip4 := ipNet.IP.To4()
		if ip4 == nil {
			continue
		}
		ips = append(ips, ip4.String())
	}
	return ips
}

// PathExists checks if a path exists on disk without following symlinks.
func PathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
