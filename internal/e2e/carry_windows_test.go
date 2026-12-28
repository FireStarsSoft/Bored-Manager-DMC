package e2e

import (
	"os/exec"
	"os/user"
	"strings"
	"testing"
	"unsafe"

	win "golang.org/x/sys/windows"
)

// account is the name with which ssh signs in here.
func account(t *testing.T) string {
	t.Helper()
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	return u.Username[strings.LastIndex(u.Username, `\`)+1:]
}

// onlyMine: sshd takes no key file that others could write, and ssh none that others could read.
func onlyMine(t *testing.T, path string) {
	t.Helper()
	if out, err := exec.Command("icacls", path, "/inheritance:r", "/grant:r", account(t)+":F", "*S-1-5-18:F").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v: %s", err, out)
	}
}

func processes(t *testing.T) map[int]one {
	t.Helper()
	h, err := win.CreateToolhelp32Snapshot(win.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer win.CloseHandle(h)
	list := map[int]one{}
	e := win.ProcessEntry32{Size: uint32(unsafe.Sizeof(win.ProcessEntry32{}))}
	for err = win.Process32First(h, &e); err == nil; err = win.Process32Next(h, &e) {
		list[int(e.ProcessID)] = one{int(e.ParentProcessID), win.UTF16ToString(e.ExeFile[:])}
	}
	return list
}
