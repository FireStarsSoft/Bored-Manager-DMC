package door

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// private refuses a folder in which others can put a file, as they could let in whom they like. That they can look into it does no harm: the
// key is closed on its own. It does not change the folder: somebody may have wanted it so.
func private(dir string, i fs.FileInfo) error {
	if s, ok := i.Sys().(*syscall.Stat_t); !ok || int(s.Uid) != os.Getuid() {
		return fmt.Errorf("the folder %s belongs to another user. Name another one for the door", dir)
	}
	if m := i.Mode().Perm(); m&0o022 != 0 {
		return fmt.Errorf("others can write to the folder %s (mode %04o). Look whether what is in it is yours, and close it with chmod 700", dir, m)
	}
	return nil
}
