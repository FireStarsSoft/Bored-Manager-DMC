package store

import (
	"os"

	"golang.org/x/sys/unix"
)

// lock belongs to the open file. Go opens files so that a program that is started does not get them, so only this process has it.
func lock(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err == unix.EWOULDBLOCK {
		return ErrBusy
	}
	return err
}
