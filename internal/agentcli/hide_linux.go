package agentcli

import (
	"os"

	"golang.org/x/sys/unix"
)

// hide lets a terminal show nothing of what is typed, until show is called. Anything else than a terminal stays as it is.
func hide(f *os.File) (show func()) {
	fd := int(f.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return func() {}
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO
	if unix.IoctlSetTermios(fd, unix.TCSETS, &quiet) != nil {
		return func() {}
	}
	return func() { unix.IoctlSetTermios(fd, unix.TCSETS, old) }
}
