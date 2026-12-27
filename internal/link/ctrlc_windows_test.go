package link

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/sys/windows"
)

// ownTerminal gives a console of its own without a window, so the Ctrl-C reaches nobody else.
func ownTerminal() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// hearCtrlC first turns Ctrl-C on: who runs the tests may have turned it off, and programs inherit that.
func hearCtrlC() <-chan os.Signal {
	windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler").Call(0, 0)
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	return c
}

// sendCtrlC does what the console does: 0 is every program in it.
func sendCtrlC() error { return windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0) }
