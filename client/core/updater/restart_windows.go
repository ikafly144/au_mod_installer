//go:build windows

package updater

import (
	"os"
	"os/exec"
	"syscall"
)

// RestartSelf restarts the current executable without showing a console window.
func RestartSelf() error {
	execCmd := exec.Command(os.Args[0], os.Args[1:]...)
	execCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return execCmd.Start()
}
