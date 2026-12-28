package pin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyForThisUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dmc-agent", "key")
	k, err := OpenKey(path)
	must(t, err)
	for name, want := range map[string]os.FileMode{filepath.Dir(path): 0o700, path: 0o600} {
		i, err := os.Stat(name)
		must(t, err)
		if i.Mode().Perm() != want {
			t.Errorf("%s has the mode %o, want %o", name, i.Mode().Perm(), want)
		}
	}
	for _, m := range []os.FileMode{0o640, 0o604, 0o620, 0o610, 0o666} {
		must(t, os.Chmod(path, m))
		if _, err := OpenKey(path); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "chmod 600") {
			t.Errorf("mode %o: %v", m, err)
		}
	}
	must(t, os.Chmod(path, 0o400))
	if again, err := OpenKey(path); err != nil || again.Fingerprint() != k.Fingerprint() {
		t.Errorf("mode 400: %v", err)
	}
}

// Whoever owns the file can change its mode.
func TestAKeyOfAnotherUser(t *testing.T) {
	path := "/etc/passwd"
	if os.Getuid() == 0 {
		path = filepath.Join(t.TempDir(), "key")
		_, err := OpenKey(path)
		must(t, err)
		must(t, os.Chown(path, 12345, -1))
	}
	if _, err := OpenKey(path); err == nil || !strings.Contains(err.Error(), "another user") {
		t.Errorf("%v", err)
	}
}
