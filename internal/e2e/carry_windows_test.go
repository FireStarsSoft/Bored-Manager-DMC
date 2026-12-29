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
		pid := int(e.ProcessID)
		list[pid] = one{int(e.ParentProcessID), win.UTF16ToString(e.ExeFile[:]), born(pid)}
	}
	return list
}

// born is when a process was started; 0: there is none, or it is none of this user.
func born(pid int) uint64 {
	h, err := win.OpenProcess(win.PROCESS_QUERY_LIMITED_INFORMATION|win.SYNCHRONIZE, false, uint32(pid)) // the second is for the wait in bornOf
	if err != nil {
		return 0
	}
	defer win.CloseHandle(h)
	return bornOf(h)
}

func bornOf(h win.Handle) uint64 {
	var began, ended, kernel, user win.Filetime
	if e, _ := win.WaitForSingleObject(h, 0); e != uint32(win.WAIT_TIMEOUT) && e != win.WAIT_FAILED {
		return 0 // it has ended, and somebody has a handle still
	}
	if win.GetProcessTimes(h, &began, &ended, &kernel, &user) != nil {
		return 0
	}
	return uint64(began.HighDateTime)<<32 | uint64(began.LowDateTime)
}

// endOne ends the process with this number that was started then.
func endOne(pid int, born uint64) bool {
	h, err := win.OpenProcess(win.PROCESS_QUERY_LIMITED_INFORMATION|win.PROCESS_TERMINATE|win.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer win.CloseHandle(h) // until then the number stays that of this one
	return bornOf(h) == born && win.TerminateProcess(h, 1) == nil
}
