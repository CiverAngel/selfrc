//go:build linux

package scrcpy

import (
	"os/exec"
	"syscall"
)

// setProcAttr makes the server die with the daemon, so a crashed daemon never
// leaves a server holding the screen.
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
