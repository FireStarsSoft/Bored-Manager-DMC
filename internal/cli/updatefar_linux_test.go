package cli

import "os/exec"

// throughShell starts a command as sshd does.
func throughShell(command string) *exec.Cmd { return exec.Command("/bin/sh", "-c", command) }
