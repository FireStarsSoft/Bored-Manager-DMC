package page

import (
	"os/exec"
	"runtime"
	"syscall"
)

// startTied starts a program that Linux ends when this one ends: also when somebody ends the test in the middle.
func startTied(x *exec.Cmd) error {
	x.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	started := make(chan error)
	go func() {
		runtime.LockOSThread() // the signal comes when the thread ends that has started it. So this one stays
		started <- x.Start()
		select {}
	}()
	return <-started
}
