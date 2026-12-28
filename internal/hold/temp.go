package hold

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// The temporary files of a command have a folder in that of its record, so it is of this command alone and on the same drive. It goes when
// the command has ended. Nothing else ever goes with it:
//
//   - only a folder is removed. A link or a junction in its place stays, and one inside it goes without what it leads to;
//   - the record beside it has to be the one of the command, for the drive can be another one by then;
//   - with something mounted in it, it stays as it is.

var mounted = mountedIn // only replaced by tests

func makeTemp(dir, key string) (string, error) {
	path := filepath.Join(dir, folderTemp)
	clearTemp(dir, key) // of a holder that has died before it could start anything
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("%s is there already", path)
	}
	return path, private(path)
}

func hasTemp(dir string) bool {
	i, err := os.Lstat(filepath.Join(dir, folderTemp))
	return err == nil && i.IsDir()
}

// clearTemp is called with the lock of the record, when no process of the command is left.
func clearTemp(dir, key string) error {
	if i, err := os.Lstat(dir); err != nil || !i.IsDir() || !hasTemp(dir) {
		return nil
	}
	if r, err := readRecord(dir); err != nil || r.Key != key {
		return errors.New("the record is not the one of the command")
	}
	path := filepath.Join(dir, folderTemp)
	if at, err := mounted(path); err != nil {
		return err
	} else if at != "" {
		return fmt.Errorf("something is mounted at %s", at)
	}
	err := again(func() error { return os.RemoveAll(path) })
	if err == nil {
		return nil
	}
	// Some tools close their folders to themselves, such as Go those of its modules.
	filepath.WalkDir(path, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}

// clearLeft does it for a command whose holder could not.
func clearLeft(dir, key string) {
	if !hasTemp(dir) {
		return
	}
	if free, err := lock(dir); err == nil { // else its holder lives
		clearTemp(dir, key)
		free()
	}
}
