package conf

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The folder cannot be opened, so nobody can tell whether the new file is safe there.
func TestSaveThatMayNotLast(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may open everything")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.toml")
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if err := (&OwnAgent{Distro: "Debian"}).Save(path); !errors.Is(err, ErrWritten) || !errors.Is(err, os.ErrPermission) {
		t.Errorf("%v", err)
	}
	if a, err := LoadOwnAgent(path); err != nil || a.Distro != "Debian" {
		t.Errorf("%+v, %v", a, err)
	}
}
