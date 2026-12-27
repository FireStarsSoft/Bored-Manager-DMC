package link

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFolderOfOthers(t *testing.T) {
	dir := folder(t)
	for _, mode := range []os.FileMode{0o710, 0o701, 0o755, 0o770} {
		open := filepath.Join(dir, fmt.Sprintf("%o", mode))
		if err := os.Mkdir(open, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(open, mode); err != nil {
			t.Fatal(err)
		}
		_, err := Listen(filepath.Join(open, "control.sock"))
		contains(t, err, "chmod 700")
		if f, _ := os.Stat(open); f.Mode().Perm() != mode {
			t.Errorf("%04o became %04o", mode, f.Mode().Perm())
		}
	}

	link := filepath.Join(dir, "link")
	if err := os.Mkdir(filepath.Join(dir, "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "real"), link); err != nil {
		t.Fatal(err)
	}
	_, err := Listen(filepath.Join(link, "control.sock"))
	contains(t, err, "not a link")

	// One of another user: every system has /proc/1 of root, and as root there is none to try with.
	if os.Getuid() != 0 {
		f, err := os.Lstat("/proc/1")
		if err != nil {
			t.Skip(err)
		}
		contains(t, private("/proc/1", f), "another user")
	}
}

func TestSocketPathWithoutTheVariable(t *testing.T) {
	for _, value := range []string{"", "run"} { // not set, and one that is no whole path
		t.Setenv("XDG_RUNTIME_DIR", value)
		if got, err := SocketPath(); err != nil || got != fmt.Sprintf("/run/user/%d/dmc/control.sock", os.Getuid()) {
			t.Errorf("%q: %s, %v", value, got, err)
		}
	}
}

// A name with @ is a socket without a file and without a mode. Here it is an ordinary name.
func TestNoSocketWithoutAFile(t *testing.T) {
	t.Chdir(folder(t))
	if err := os.Chmod(".", 0o700); err != nil {
		t.Fatal(err)
	}
	listen(t, "@control")
	if f, err := os.Lstat("@control"); err != nil || f.Mode() != 0o600|os.ModeSocket {
		t.Errorf("%v, %v", f, err)
	}
}
