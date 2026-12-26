//go:build !unix && !windows

package tools

import "os/exec"

// CommandContext cancels the direct child on these platforms.
func configureCancellation(cmd *exec.Cmd) {}
