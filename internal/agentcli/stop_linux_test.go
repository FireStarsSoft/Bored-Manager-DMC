package agentcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The jobs of another user are not for this one, and then nobody knows whether one runs.
func TestStopOfAnotherUser(t *testing.T) {
	dir := t.TempDir()
	was, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(was) })
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	other := "/"
	if os.Getuid() == 0 {
		other = filepath.Join(dir, "theirs")
		if err := os.Mkdir(other, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(other, 65534, -1); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "dmc-jobs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "dmc-jobs", ".dmc")); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := a("stop", "j1"); code != 69 || !strings.Contains(errs, "belongs to another user") {
		t.Errorf("code %d\n%s%s", code, out, errs)
	}
}
