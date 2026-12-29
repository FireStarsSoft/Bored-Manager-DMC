package e2e

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

// launch starts a program as a service: it does not end with the one that has started it.
func launch(program string, args []string, log string) (pid int, err error) {
	f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	c := exec.Command(program, args...)
	c.Stdout, c.Stderr = f, f
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return 0, err
	}
	return c.Process.Pid, nil
}

// fall ends what start has started.
func (y standSystem) fall(_ *testing.T, name string) { y.kill(name) }
