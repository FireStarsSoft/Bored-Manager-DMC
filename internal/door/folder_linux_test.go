package door

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The folders that a test makes must be good for a door also where the group may write to new ones.
func TestMain(m *testing.M) {
	syscall.Umask(0o077)
	os.Exit(m.Run())
}

// Who can write to the folder can put another pins.json there, and with it let in whom he likes.
func TestTheFolderOfTheDoor(t *testing.T) {
	for mode, good := range map[os.FileMode]bool{0o700: true, 0o750: true, 0o755: true, 0o770: false, 0o775: false, 0o720: false, 0o702: false, 0o777: false} {
		dir := filepath.Join(t.TempDir(), fmt.Sprintf("%o", mode))
		must(t, os.Mkdir(dir, 0o700))
		must(t, os.Chmod(dir, mode))
		_, _, err := openFolder(dir)
		if good {
			if err != nil {
				t.Errorf("%04o: %v", mode, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "chmod 700") {
			t.Errorf("%04o: %v", mode, err)
		}
		if files, _ := os.ReadDir(dir); len(files) != 0 {
			t.Errorf("%04o: it has made %v", mode, files)
		}
		if i, _ := os.Stat(dir); i.Mode().Perm() != mode {
			t.Errorf("%04o became %04o", mode, i.Mode().Perm())
		}
	}

	dir := "/usr" // of root
	if os.Getuid() == 0 {
		dir = t.TempDir()
		must(t, os.Chown(dir, 12345, -1))
	}
	if _, _, err := openFolder(dir); err == nil || !strings.Contains(err.Error(), "another user") || !strings.Contains(err.Error(), dir) {
		t.Errorf("a folder of another user: %v", err)
	}
}

// Who can write into pins.json lets in whom he likes, also when the folder is closed to him. Reading it does no harm.
func TestPinsThatOthersCanWrite(t *testing.T) {
	dir := t.TempDir()
	_, p, err := openFolder(dir)
	must(t, err)
	must(t, p.set("win-2", newKey(t).Fingerprint(), "anna", time.Now()))
	path := filepath.Join(dir, pinsName)
	for mode, good := range map[os.FileMode]bool{0o600: true, 0o400: true, 0o644: true, 0o620: false, 0o602: false, 0o664: false, 0o666: false} {
		must(t, os.Chmod(path, mode))
		_, p, err := openFolder(dir)
		if good && (err != nil || len(p.list) != 1) {
			t.Errorf("%04o: %v", mode, err)
		}
		if !good && (err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "chmod 600") || !strings.Contains(err.Error(), fmt.Sprintf("%04o", mode))) {
			t.Errorf("%04o: %v", mode, err)
		}
		if i, _ := os.Stat(path); i.Mode().Perm() != mode {
			t.Errorf("%04o became %04o", mode, i.Mode().Perm())
		}
	}
	must(t, os.Remove(path))
	if os.Getuid() == 0 {
		write(t, path, `{"format":1,"pins":[]}`)
		must(t, os.Chown(path, 12345, -1))
	} else {
		must(t, os.Symlink("/etc/passwd", path)) // of root
	}
	if _, _, err := openFolder(dir); err == nil || !strings.Contains(err.Error(), "another user") || !strings.Contains(err.Error(), path) {
		t.Errorf("a file of another user: %v", err)
	}
}
