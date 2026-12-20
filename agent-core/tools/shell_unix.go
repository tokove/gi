//go:build unix

package tools

import (
	"os/exec"
	"syscall"
)

// Stop the pipeline as well as its shell when a deadline expires.
func configureCancellation(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
