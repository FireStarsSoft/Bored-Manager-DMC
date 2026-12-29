package e2e

import (
	"os/exec"
	"syscall"
)

// inGroup makes a group of its own, as a shell does with what somebody types.
func inGroup(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// interrupt is a Ctrl-C at a terminal: it goes to all of the group.
func interrupt(c *exec.Cmd) error { return syscall.Kill(-c.Process.Pid, syscall.SIGINT) }
