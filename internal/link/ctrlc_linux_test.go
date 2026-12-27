package link

import (
	"os"
	"os/signal"
	"syscall"
)

// ownTerminal gives a session of its own, so the signal reaches nobody else.
func ownTerminal() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

func hearCtrlC() <-chan os.Signal {
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	return c
}

// sendCtrlC does what the terminal does: the signal goes to the whole group.
func sendCtrlC() error { return syscall.Kill(0, syscall.SIGINT) }
