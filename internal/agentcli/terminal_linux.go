package agentcli

import (
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const onLinux = true

// outlive lets the program go on when the session that has started it ends: that session may come through the agent which is changed.
func outlive() { signal.Ignore(syscall.SIGHUP, syscall.SIGPIPE) }

// drop throws away what waits in a terminal or a pipe. more: something was there, or has come within quiet. ended: nothing more can come.
func drop(f *os.File, quiet time.Duration) (more, ended bool, err error) {
	fd := int(f.Fd())
	if isTerminal(f) {
		if err := unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH); err != nil {
			return false, false, err
		}
		if more, err = readable(fd, quiet); more || err != nil {
			return more, false, err
		}
		return false, false, unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH) // a line without its end has not shown itself
	}
	if more, err = readable(fd, quiet); !more || err != nil {
		return false, false, err
	}
	n, err := unix.Read(fd, make([]byte, 64<<10))
	if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
		return true, false, nil
	}
	return true, err == nil && n == 0, err
}

// readable waits until there is something to read, or its end, but not for longer than most.
func readable(fd int, most time.Duration) (bool, error) {
	n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, int(most/time.Millisecond))
	if errors.Is(err, unix.EINTR) {
		return true, nil // nobody knows, so it is looked at again
	}
	return n > 0, err
}
