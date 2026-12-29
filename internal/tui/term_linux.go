package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type tty struct {
	out         *os.File
	in          int
	old         unix.Termios
	wake, waker *os.File // a pipe: closing waker ends a read
	sizes       chan os.Signal
}

// open puts the terminal into raw mode: each key comes at once, unseen, and Ctrl-C is one of them.
func open(in, out *os.File) (terminal, error) {
	fd := int(in.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err == nil {
		_, err = unix.IoctlGetTermios(int(out.Fd()), unix.TCGETS)
	}
	if err != nil {
		return nil, errors.New("the screen needs a terminal; dmc queue and dmc machines write what is there now as text")
	}
	t := &tty{out: out, in: fd, old: *old, sizes: make(chan os.Signal, 1)}
	if t.wake, t.waker, err = os.Pipe(); err != nil {
		return nil, err
	}
	raw := *old
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag = raw.Cflag&^(unix.CSIZE|unix.PARENB) | unix.CS8
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
		t.wake.Close()
		t.waker.Close()
		return nil, fmt.Errorf("cannot set the terminal up: %w", err)
	}
	signal.Notify(t.sizes, syscall.SIGWINCH)
	return t, nil
}

func (t *tty) Write(p []byte) (int, error) { return t.out.Write(p) }

func (t *tty) size() (int, int) {
	s, err := unix.IoctlGetWinsize(int(t.out.Fd()), unix.TIOCGWINSZ)
	if err != nil || s.Col == 0 || s.Row == 0 {
		return 80, 24
	}
	return int(s.Col), int(s.Row)
}

func (t *tty) read(wait time.Duration) ([]byte, error) {
	ms := -1
	if wait > 0 {
		ms = int(wait / time.Millisecond)
	}
	for {
		fds := []unix.PollFd{{Fd: int32(t.in), Events: unix.POLLIN}, {Fd: int32(t.wake.Fd()), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, ms)
		switch {
		case err == unix.EINTR:
			continue
		case err != nil:
			return nil, err
		case fds[1].Revents != 0:
			return nil, errStopped
		case n == 0:
			return nil, nil
		}
		b := make([]byte, 256)
		switch n, err = unix.Read(t.in, b); {
		case err == unix.EINTR || err == unix.EAGAIN:
			continue
		case err != nil:
			return nil, err
		case n == 0:
			return nil, io.EOF
		}
		return b[:n], nil
	}
}

func (t *tty) stop() { t.waker.Close() }

func (t *tty) restore() {
	signal.Stop(t.sizes)
	unix.IoctlSetTermios(t.in, unix.TCSETS, &t.old)
}

func (t *tty) resized() <-chan os.Signal { return t.sizes }
