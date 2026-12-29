package e2e

import (
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"unsafe"

	win "golang.org/x/sys/windows"
)

// ownGroup lets ctrlC reach this program and no other one of the console.
func ownGroup(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: win.CREATE_NEW_PROCESS_GROUP}
}

// ctrlC is a Ctrl-Break: Windows sends the other one only to a whole console, and Go makes the same signal of both.
func ctrlC(c *exec.Cmd) error {
	return win.GenerateConsoleCtrlEvent(win.CTRL_BREAK_EVENT, uint32(c.Process.Pid))
}

// leashed does what the sshd of Windows does: all that this process starts ends with it.
func leashed() error {
	job, err := win.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	var limits win.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = win.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := win.SetInformationJobObject(job, win.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return err
	}
	return win.AssignProcessToJobObject(job, win.CurrentProcess()) // the handle stays open until the end
}

// killAll ends a process with all that it has started, as the end of a session does.
func killAll(t *testing.T, pid int) {
	t.Helper()
	if out, err := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid)).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// block keeps everybody else from a file, as a virus scanner can.
func block(t *testing.T, path string) (release func()) {
	t.Helper()
	name, _ := win.UTF16PtrFromString(path)
	h, err := win.CreateFile(name, win.GENERIC_READ, 0, nil, win.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { win.CloseHandle(h) }
}
