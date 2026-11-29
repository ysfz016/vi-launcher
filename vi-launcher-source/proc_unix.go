//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// prepareCmd starts the command in its own process group, so Stop can end all of it.
func prepareCmd(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killTree(c *exec.Cmd) {
	_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
}
