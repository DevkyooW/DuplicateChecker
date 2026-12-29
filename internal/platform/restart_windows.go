//go:build windows

package platform

import (
	"os"
	"os/exec"
)

// RestartSelf spawns a new instance of exe with args before the current process exits.
func RestartSelf(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Start()
}
