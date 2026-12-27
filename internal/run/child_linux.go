package run

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func command(args []string) (*exec.Cmd, error) {
	name := args[0]
	path, err := exec.LookPath(name)
	switch {
	case err == nil:
	case errors.Is(err, exec.ErrDot):
		return nil, here(name)
	case strings.Contains(name, "/"):
		f, gone := os.Stat(name)
		switch {
		case gone != nil && (errors.Is(gone, os.ErrNotExist) || errors.Is(gone, syscall.ENOTDIR)):
			return nil, notThere(name)
		case gone != nil:
			return nil, cannotRun(name, gone.Error())
		case f.IsDir():
			return nil, cannotRun(name, "it is a folder")
		}
		return nil, cannotRun(name, "it is not executable. Use chmod +x, or name the program that reads it, as in bash "+name)
	default:
		return nil, notThere(name)
	}
	return &exec.Cmd{Path: path, Args: args}, nil
}

// hint: a shell runs a script without a first line itself, the kernel does not.
func hint(err error) string {
	switch {
	case errors.Is(err, syscall.ENOEXEC):
		return ". If it is a script, its first line has to name its program, as in #!/bin/sh"
	case errors.Is(err, os.ErrNotExist):
		return ". The program that its first line names is not there"
	}
	return ""
}

func exitCode(s *os.ProcessState) int64 {
	if w, ok := s.Sys().(syscall.WaitStatus); ok && w.Signaled() {
		return 128 + int64(w.Signal())
	}
	return int64(s.ExitCode())
}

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
