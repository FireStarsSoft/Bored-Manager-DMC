package agentcli

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// holds takes the lock of a record, as its holder does.
func holds(t *testing.T, dir string) {
	t.Helper()
	f, err := os.Create(filepath.Join(dir, "lock"))
	if err == nil {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
}
