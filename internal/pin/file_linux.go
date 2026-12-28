package pin

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// createPrivate makes a file that only this user can open.
func createPrivate(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

// rename gives a file its name, unless there is one with that name. The new name then outlives a power cut.
func rename(from, to string) error {
	if err := os.Link(from, to); err != nil {
		return err
	}
	if err := os.Remove(from); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// private refuses a key that others can open. It does not close the file by itself: who had read the key would still have it.
func private(path string, _ *os.File, i fs.FileInfo) error {
	if s, ok := i.Sys().(*syscall.Stat_t); !ok || int(s.Uid) != os.Getuid() {
		return fmt.Errorf("the key %s belongs to another user", path)
	}
	if m := i.Mode().Perm(); m&0o077 != 0 {
		return fmt.Errorf("others can open the key %s (mode %04o). Close it with chmod 600", path, m)
	}
	return nil
}
