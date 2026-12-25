//go:build !windows

package updater

import (
	"os"
	"os/exec"
)

// RestartSelf restarts the current executable.
func RestartSelf() error {
	execCmd := exec.Command(os.Args[0], os.Args[1:]...)
	return execCmd.Start()
}
