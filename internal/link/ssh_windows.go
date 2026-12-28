package link

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// sshProgram is another ssh for the tests: they build a dmc with it, because the one of Windows has a fixed place.
var sshProgram string

// sshPath takes the ssh of Windows and not the first one in PATH: that of Git Bash reads another configuration.
func sshPath() (string, error) {
	if sshProgram != "" {
		return sshProgram, nil
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	path := filepath.Join(system, "OpenSSH", "ssh.exe")
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("%w. Add the optional feature OpenSSH Client to Windows", err)
	}
	return path, nil
}

// apart starts a program with a console of its own that has no window: Windows sends a Ctrl-C to every program of a console.
func apart() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
