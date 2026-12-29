package cli

import (
	"os/exec"
	"syscall"
)

// throughShell starts a command as sshd on Windows does: all of it is one text for cmd, between two quotes.
func throughShell(command string) *exec.Cmd {
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /c "` + command + `"`}
	return cmd
}
