//go:build !windows

package platform

import (
	"os"
	"strings"
	"syscall"
)

// RestartSelf replaces the current process image in-place with exe and args.
// Keeping the same PID preserves the controlling terminal session (e.g. macOS Terminal
// launched via start-mac.command) and prevents SIGHUP from terminating the restarted server.
func RestartSelf(exe string, args []string) error {
	exe = strings.TrimSuffix(exe, " (deleted)")
	argv := append([]string{exe}, args...)
	return syscall.Exec(exe, argv, os.Environ())
}
