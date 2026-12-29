package agentcli

import "syscall"

var endsOfASession = []string{"SIGHUP", "SIGTERM"}

func ownWindow() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func endSession(how string) error {
	return syscall.Kill(syscall.Getpid(), map[string]syscall.Signal{"SIGHUP": syscall.SIGHUP, "SIGTERM": syscall.SIGTERM}[how])
}
