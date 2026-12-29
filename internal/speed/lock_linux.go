package speed

import (
	"os"
	"syscall"
)

// lockFile opens a file that nobody else can open like this until it is closed, also when its program ends without a word.
func lockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if err == syscall.EWOULDBLOCK {
			err = errBusy
		}
		return nil, err
	}
	return f, nil
}
