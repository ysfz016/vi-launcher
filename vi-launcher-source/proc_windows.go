//go:build windows

package main

import (
	"os/exec"
	"strconv"
	"syscall"
)

// prepareCmd keeps child consoles from opening their own windows; their output comes to the page.
func prepareCmd(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// killTree ends a command and everything it started (the game under PowerShell, for one).
func killTree(c *exec.Cmd) {
	k := exec.Command("taskkill", "/PID", strconv.Itoa(c.Process.Pid), "/T", "/F")
	prepareCmd(k)
	_ = k.Run()
}
