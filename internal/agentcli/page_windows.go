package agentcli

import (
	"os/exec"
	"runtime"
	"syscall"

	"golang.org/x/sys/windows"
)

// browse opens an address with the browser that this user has chosen.
func browse(address string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED) == nil { // some browsers are started that way
		defer windows.CoUninitialize()
	}
	what, err := windows.UTF16PtrFromString(address)
	if err != nil {
		return err
	}
	open, _ := windows.UTF16PtrFromString("open")
	return windows.ShellExecute(0, open, what, nil, nil, windows.SW_SHOWNORMAL)
}

// apart keeps a command from opening a window.
func apart(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
