package link

import (
	"errors"
	"os/exec"
	"syscall"
)

func sshPath() (string, error) {
	path, err := exec.LookPath("ssh")
	if err != nil {
		return "", errors.New("there is no ssh here: install the OpenSSH client")
	}
	return path, nil
}

// Apart starts a program in a group of its own: the terminal sends a Ctrl-C to the whole group in front.
func Apart() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
