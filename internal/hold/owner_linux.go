package hold

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// mine says no when a folder belongs to another user: root could open it, and what root writes there that user could not change any more.
func mine(dir string) error {
	i, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if s, ok := i.Sys().(*syscall.Stat_t); ok && int(s.Uid) != os.Getuid() {
		return errors.New(dir + " belongs to another user. Type this as the one whose agent works here")
	}
	return nil
}
