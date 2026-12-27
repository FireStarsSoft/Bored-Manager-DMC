package link

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

const refused = syscall.ECONNREFUSED

// socketDir is the folder that the system makes for a user who is logged in or may linger. A command that ssh starts does not always
// have the variable.
func socketDir() (string, error) {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(dir) {
		return dir, nil
	}
	return filepath.Join("/run/user", strconv.Itoa(os.Getuid())), nil
}

// private refuses a folder that others can enter. It does not change one: somebody may have wanted it so.
func private(dir string, f fs.FileInfo) error {
	if s, ok := f.Sys().(*syscall.Stat_t); !ok || int(s.Uid) != os.Getuid() {
		return fmt.Errorf("the folder %s belongs to another user. Name another path for the socket", dir)
	}
	if m := f.Mode().Perm(); m&0o077 != 0 {
		return fmt.Errorf("others can enter the folder %s (mode %04o). Close it with chmod 700, or name another path for the socket", dir, m)
	}
	return nil
}
