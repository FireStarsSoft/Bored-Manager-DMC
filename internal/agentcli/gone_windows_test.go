package agentcli

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

var endsOfASession = []string{"the window"}

// ownWindow gives a program a console of its own that nobody sees.
func ownWindow() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_CONSOLE}
}

// endSession closes the window of this program, as its X does.
func endSession(string) error {
	const wmClose = 0x10
	window, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	if window == 0 {
		return errors.New("there is no window")
	}
	if ok, _, err := windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW").Call(window, wmClose, 0, 0); ok == 0 {
		return err
	}
	return nil
}
