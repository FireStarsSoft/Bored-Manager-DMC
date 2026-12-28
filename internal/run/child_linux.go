package run

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// Pass leaves out what the terminal has sent to the whole group already: a second Ctrl-C makes many programs give up their
// cleaning up. For SIGTERM and SIGHUP nothing tells whether the group got them too, as from timeout or kill -- -group: then the work
// gets them twice, which is better than not at all.
func (c *child) Pass(sig os.Signal) {
	if (sig == os.Interrupt || sig == syscall.SIGQUIT) && inFront() {
		return
	}
	c.cmd.Process.Signal(sig) // it fails when the command has just ended
}

// inFront tells whether the group of dmc is the one that hears the keys of the terminal.
func inFront() bool {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return false // there is no terminal
	}
	defer tty.Close()
	group, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)
	return err == nil && group == unix.Getpgrp()
}

// background lets dmc run --there & read the terminal without being stopped by it: it reads stdin before anybody knows whether the command
// wants it, and then has the end of a file.
func background() { signal.Ignore(unix.SIGTTIN) }
