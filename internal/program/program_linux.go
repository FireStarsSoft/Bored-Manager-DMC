package program

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// Command looks the program up in PATH.
func Command(args []string) (*exec.Cmd, error) {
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

// ExitCode is 128 and the signal when one has ended the program, as a shell says it.
func ExitCode(s *os.ProcessState) int64 {
	if w, ok := s.Sys().(syscall.WaitStatus); ok && w.Signaled() {
		return 128 + int64(w.Signal())
	}
	return int64(s.ExitCode())
}
