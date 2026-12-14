//go:build !linux

package scrcpy

import "os/exec"

func setProcAttr(cmd *exec.Cmd) {}
