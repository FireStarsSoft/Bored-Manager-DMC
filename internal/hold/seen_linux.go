package hold

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// heldFile tells whether somebody has a lock. It lets other lookers in while it looks, and never makes the file.
func heldFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer unlock(f)
	if err = unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

// lives asks for the control group of a command, below that of the unit of its holder. systemd removes the unit when the holder dies. It is on
// no drive. Where the control groups stand in another place than usual, nobody knows.
func lives(unit string) (works, known bool) {
	return livesIn(fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/user@%[1]d.service", os.Getuid()), unit+".service")
}

func livesIn(top, unit string) (works, known bool) {
	if _, err := os.Stat(filepath.Join(top, "cgroup.events")); err != nil {
		return false, false
	}
	at := ""
	err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		switch {
		case isGone(err) && path != top: // it has ended meanwhile
			return nil
		case err != nil:
			return err
		case !d.IsDir() || path == top:
			return nil
		case d.Name() == unit:
			at = path
			return fs.SkipAll
		case !strings.HasSuffix(d.Name(), ".slice"): // only these have others in them
			return fs.SkipDir
		}
		return nil
	})
	if err != nil || at == "" {
		return false, err == nil
	}
	b, err := os.ReadFile(filepath.Join(at, "job", "cgroup.events"))
	return strings.Contains(string(b), "populated 1"), err == nil || isGone(err)
}
